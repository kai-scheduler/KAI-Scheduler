// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func TestFallbackGPUCapacityCreditsIdleOutsideFeasibleNodes(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"occupied": 4, "inaccessible-idle": 3})
	pending := addGeneratorTestPendingJob(t, ssn, 4, 10, "pending")
	setGeneratorTestMinAvailable(pending, 4)
	_, victims := addGeneratorTestJob(t, ssn, 4, 20, "victim", "occupied")
	g := &VictimBundleGenerator{ctx: &SolveContext{
		Session: ssn, PartialPendingJob: pending,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn),
		FeasibleNodes:        map[string]*node_info.NodeInfo{"occupied": ssn.ClusterInfo.Nodes["occupied"]},
	}}
	g.initialize()
	require.InDelta(t, -1, g.baselineGPU, 1e-9)
	sn := scenario.NewByNodeScenario(ssn, pending, g.pending, victims[:1], nil)
	require.True(t, g.fallbackGPUCapacity(sn), "inaccessible idle capacity must remain an optimistic credit")
}

func TestFallbackGPUCapacityCreditsRecordedAndReleasingTasks(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node": 4})
	pending := addGeneratorTestPendingJob(t, ssn, 4, 10, "pending")
	setGeneratorTestMinAvailable(pending, 4)
	recorded, _ := addGeneratorTestJob(t, ssn, 1, 20, "recorded", "node")
	_, potential := addGeneratorTestJob(t, ssn, 2, 30, "potential", "node")
	_, releasing := addGeneratorTestJob(t, ssn, 1, 40, "releasing", "node")
	node := ssn.ClusterInfo.Nodes["node"]
	require.NoError(t, node.RemoveTask(releasing[0]))
	releasing[0].Status = pod_status.Releasing
	require.NoError(t, node.AddTask(releasing[0]))
	jobs := []*podgroup_info.PodGroupInfo{recorded}
	g := &VictimBundleGenerator{ctx: &SolveContext{
		Session: ssn, PartialPendingJob: pending, RecordedVictimsJobs: jobs,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn),
	}}
	g.initialize()
	require.InDelta(t, -2, g.baselineGPU, 1e-9)
	tooSmall := scenario.NewByNodeScenario(ssn, pending, g.pending, potential[:1], jobs)
	require.False(t, g.fallbackGPUCapacity(tooSmall), "one potential victim cannot cover the remaining two-GPU deficit")
	exact := scenario.NewByNodeScenario(ssn, pending, g.pending, potential, jobs)
	require.True(t, g.fallbackGPUCapacity(exact), "recorded and releasing capacity both contribute to an exact fit")
}

func TestFallbackGPUCapacitySpecializedModesKeepSimulation(t *testing.T) {
	requirements := map[string]func() resource_info.GpuResourceRequirement{
		"fraction": func() resource_info.GpuResourceRequirement {
			return *resource_info.NewGpuResourceRequirementWithGpus(.5, 0)
		},
		"memory": func() resource_info.GpuResourceRequirement {
			return *resource_info.NewGpuResourceRequirementWithGpus(0, 1024)
		},
		"MIG": func() resource_info.GpuResourceRequirement {
			return *resource_info.NewGpuResourceRequirementWithMig(map[v1.ResourceName]int64{"nvidia.com/mig-1g.5gb": 1})
		},
		"DRA": func() resource_info.GpuResourceRequirement {
			r := resource_info.NewGpuResourceRequirement()
			r.SetDraGpus(map[string]int64{"gpu.example": 1})
			return *r
		},
	}
	mutations := map[string]func(*pod_info.PodInfo){
		"device-group": func(task *pod_info.PodInfo) {
			task.FractionalGpuGroups = []schedulingv1alpha2.FractionalGpuGroup{{ID: "gpu"}}
		},
		"claim": func(task *pod_info.PodInfo) {
			task.ResourceClaimInfo = bindrequest_info.ResourceClaimInfo{"claim": {Name: "claim"}}
		},
		"extended-claim": func(task *pod_info.PodInfo) {
			task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{UID: "claim"}
		},
	}
	for name, constructor := range requirements {
		mutations["requested-"+name] = func(task *pod_info.PodInfo) { task.GpuRequirement = constructor() }
		mutations["accepted-"+name] = func(task *pod_info.PodInfo) { task.AcceptedGpuRequirement = constructor() }
	}
	for name, mutate := range mutations {
		for _, location := range []string{"recorded", "potential"} {
			t.Run(location+"/"+name, func(t *testing.T) {
				ssn := newGeneratorTestSession(t, map[string]int{"node": 1})
				pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "pending")
				victim, tasks := addGeneratorTestJob(t, ssn, 1, 20, "victim", "node")
				g := &VictimBundleGenerator{baselineGPU: -100}
				for _, task := range pending.GetAllPodsMap() {
					g.pending = append(g.pending, task)
				}
				sn := scenario.NewByNodeScenario(ssn, pending, g.pending, tasks, nil)
				if location == "recorded" {
					g.recordedTasks = tasks
					sn = scenario.NewByNodeScenario(ssn, pending, g.pending, nil, []*podgroup_info.PodGroupInfo{victim})
				}
				require.False(t, g.fallbackGPUCapacity(sn), "control ordinary plan is deliberately impossible")
				mutate(tasks[0])
				require.True(t, g.fallbackGPUCapacity(sn), "specialized modes must be left to retained simulation")
			})
		}
	}
	for name, constructor := range requirements {
		t.Run("pending/"+name, func(t *testing.T) {
			ssn := newGeneratorTestSession(t, map[string]int{"node": 1})
			pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "pending")
			g := &VictimBundleGenerator{baselineGPU: -100}
			for _, task := range pending.GetAllPodsMap() {
				g.pending = append(g.pending, task)
			}
			sn := scenario.NewByNodeScenario(ssn, pending, g.pending, nil, nil)
			require.False(t, g.fallbackGPUCapacity(sn))
			g.pending[0].GpuRequirement = constructor()
			require.True(t, g.fallbackGPUCapacity(sn))
		})
	}
	for _, name := range []string{"device-group", "claim", "extended-claim"} {
		t.Run("pending/"+name, func(t *testing.T) {
			ssn := newGeneratorTestSession(t, map[string]int{"node": 1})
			pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "pending")
			g := &VictimBundleGenerator{baselineGPU: -100}
			for _, task := range pending.GetAllPodsMap() {
				g.pending = append(g.pending, task)
			}
			sn := scenario.NewByNodeScenario(ssn, pending, g.pending, nil, nil)
			require.False(t, g.fallbackGPUCapacity(sn))
			mutations[name](g.pending[0])
			require.True(t, g.fallbackGPUCapacity(sn))
		})
	}
}
