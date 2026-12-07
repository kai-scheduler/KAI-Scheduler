// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
)

func TestPrefixGPUCapacityAdvancesWithoutSkippingExactFit(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"occupied": 4})
	pending := addGeneratorTestPendingJob(t, ssn, 4, 10, "pending")
	_, victims := addGeneratorTestJob(t, ssn, 4, 20, "victims", "occupied")
	var tasks []*pod_info.PodInfo
	for _, task := range pending.GetAllPodsMap() {
		tasks = append(tasks, task)
	}
	sn := scenario.NewByNodeScenario(ssn, pending, tasks, nil, nil)
	bound := newPrefixGPUCapacity(sn, ssn.ClusterInfo.Nodes)
	require.NotNil(t, bound)
	require.Equal(t, float64(4), bound.required)
	require.Equal(t, float64(0), bound.available)
	for i, task := range victims {
		require.True(t, bound.addVictims([]*pod_info.PodInfo{task}))
		require.Equal(t, i == len(victims)-1, bound.available >= bound.required)
	}
}

func TestPrefixGPUCapacityDuplicatesAndInaccessibleNodesAreOptimistic(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"occupied": 2, "inaccessible": 1})
	pending := addGeneratorTestPendingJob(t, ssn, 4, 10, "pending")
	recorded, _ := addGeneratorTestJob(t, ssn, 1, 20, "recorded", "occupied")
	_, potential := addGeneratorTestJob(t, ssn, 1, 30, "potential", "occupied")
	var tasks []*pod_info.PodInfo
	for _, task := range pending.GetAllPodsMap() {
		tasks = append(tasks, task)
	}
	sn := scenario.NewByNodeScenario(ssn, pending, tasks, potential, []*podgroup_info.PodGroupInfo{recorded})
	bound := newPrefixGPUCapacity(sn, ssn.ClusterInfo.Nodes)
	require.NotNil(t, bound)
	require.Equal(t, float64(3), bound.available, "all idle nodes and both victim categories contribute")
	require.Less(t, bound.available, bound.required)
	require.True(t, bound.addVictims(potential))
	require.GreaterOrEqual(t, bound.available, bound.required, "duplicate victims may loosen the bound but cannot cause false rejection")
}

func TestPrefixGPUCapacitySpecializedVictimsDisableBound(t *testing.T) {
	mutations := map[string]func(*pod_info.PodInfo){
		"fractional-request": func(task *pod_info.PodInfo) {
			task.GpuRequirement = *resource_info.NewGpuResourceRequirementWithGpus(.5, 0)
		},
		"fractional-accepted": func(task *pod_info.PodInfo) {
			task.AcceptedGpuRequirement = *resource_info.NewGpuResourceRequirementWithGpus(.5, 0)
		},
		"GPU-memory": func(task *pod_info.PodInfo) {
			task.AcceptedGpuRequirement = *resource_info.NewGpuResourceRequirementWithGpus(0, 1024)
		},
		"MIG": func(task *pod_info.PodInfo) {
			task.AcceptedGpuRequirement = *resource_info.NewGpuResourceRequirementWithMig(map[v1.ResourceName]int64{"nvidia.com/mig-1g.5gb": 1})
		},
		"claim": func(task *pod_info.PodInfo) {
			task.ResourceClaimInfo = bindrequest_info.ResourceClaimInfo{"claim": {Name: "claim"}}
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			ssn := newGeneratorTestSession(t, map[string]int{"node": 1})
			pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "pending")
			_, victims := addGeneratorTestJob(t, ssn, 1, 20, "victim", "node")
			var tasks []*pod_info.PodInfo
			for _, task := range pending.GetAllPodsMap() {
				tasks = append(tasks, task)
			}
			sn := scenario.NewByNodeScenario(ssn, pending, tasks, nil, nil)
			bound := newPrefixGPUCapacity(sn, ssn.ClusterInfo.Nodes)
			require.NotNil(t, bound)
			mutate(victims[0])
			require.False(t, bound.addVictims(victims), "caller must disable rather than trust a specialized scalar bound")
			sn.AddPotentialVictimsTasks(victims)
			require.Nil(t, newPrefixGPUCapacity(sn, ssn.ClusterInfo.Nodes))
		})
	}
}

func TestPrefixGPUCapacityClampsNegativeNodeCapacity(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"overcommitted": 1, "idle": 1})
	pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "pending")
	ssn.ClusterInfo.Nodes["overcommitted"].IdleVector.Set(resource_info.GPUIndex, -2)
	var tasks []*pod_info.PodInfo
	for _, task := range pending.GetAllPodsMap() {
		tasks = append(tasks, task)
	}
	bound := newPrefixGPUCapacity(scenario.NewByNodeScenario(ssn, pending, tasks, nil, nil), ssn.ClusterInfo.Nodes)
	require.NotNil(t, bound)
	require.Equal(t, float64(1), bound.available, "an overcommitted node cannot subtract another node's usable capacity")
	require.GreaterOrEqual(t, bound.available, bound.required)
}

func TestPrefixGPUCapacityFractionalBaselineKeepsRetainedTolerance(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node": 1})
	pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "pending")
	var tasks []*pod_info.PodInfo
	for _, task := range pending.GetAllPodsMap() {
		tasks = append(tasks, task)
	}
	sn := scenario.NewByNodeScenario(ssn, pending, tasks, nil, nil)
	for _, capacity := range []float64{.5, 1 - 1e-10, 1 + 1e-10} {
		ssn.ClusterInfo.Nodes["node"].IdleVector.Set(resource_info.GPUIndex, capacity)
		require.Nil(t, newPrefixGPUCapacity(sn, ssn.ClusterInfo.Nodes), "fractional baseline %g must leave per-task tolerance to the retained filter", capacity)
	}
}

func TestPrefixGPUCapacitySpecializedInitialTasksDisableBound(t *testing.T) {
	for _, location := range []string{"pending", "recorded"} {
		for _, mode := range []string{"fractional", "GPU-memory", "MIG"} {
			t.Run(location+"/"+mode, func(t *testing.T) {
				ssn := newGeneratorTestSession(t, map[string]int{"node": 1})
				pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "pending")
				recorded, victims := addGeneratorTestJob(t, ssn, 1, 20, "recorded", "node")
				var tasks []*pod_info.PodInfo
				for _, task := range pending.GetAllPodsMap() {
					tasks = append(tasks, task)
				}
				sn := scenario.NewByNodeScenario(ssn, pending, tasks, nil, []*podgroup_info.PodGroupInfo{recorded})
				require.NotNil(t, newPrefixGPUCapacity(sn, ssn.ClusterInfo.Nodes))
				target := tasks[0]
				if location == "recorded" {
					target = victims[0]
				}
				switch mode {
				case "fractional":
					target.GpuRequirement = *resource_info.NewGpuResourceRequirementWithGpus(.5, 0)
				case "GPU-memory":
					target.GpuRequirement = *resource_info.NewGpuResourceRequirementWithGpus(0, 1024)
				case "MIG":
					target.GpuRequirement = *resource_info.NewGpuResourceRequirementWithMig(map[v1.ResourceName]int64{"nvidia.com/mig-1g.5gb": 1})
				}
				require.Nil(t, newPrefixGPUCapacity(sn, ssn.ClusterInfo.Nodes))
			})
		}
	}
}

func TestPrefixGPUCapacityBuilderPermanentlyDisablesAfterSpecializedVictim(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node": 2})
	pending := addGeneratorTestPendingJob(t, ssn, 2, 10, "pending")
	specialized, victims := addGeneratorTestJob(t, ssn, 1, 20, "specialized", "node")
	ordinary, _ := addGeneratorTestJob(t, ssn, 1, 30, "ordinary", "node")
	queue := generatorTestVictimsQueue(ssn, specialized)
	builder := NewPodAccumulatedScenarioBuilder(ssn, pending, nil, queue, nil)
	require.NotNil(t, builder.gpuCapacity)
	victims[0].AcceptedGpuRequirement = *resource_info.NewGpuResourceRequirementWithGpus(.5, 0)
	require.True(t, builder.addNextPotentialVictims())
	require.Nil(t, builder.gpuCapacity)
	queue.PushJob(ordinary)
	require.True(t, builder.addNextPotentialVictims())
	require.Nil(t, builder.gpuCapacity, "subsequent ordinary batches cannot restore a bound with incomplete accounting")
	require.Len(t, builder.lastScenario.PotentialVictimsTasks(), 2, "disabling the optimization must preserve both victim batches")
}
