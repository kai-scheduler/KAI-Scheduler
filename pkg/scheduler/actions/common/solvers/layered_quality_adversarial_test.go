// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/contractcheck"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func layeredRoot(t *testing.T, ssn *framework.Session) (*podgroup_info.PodGroupInfo, *pod_info.PodInfo) {
	t.Helper()
	root, tasks := createJobWithTasks(1, 99, "default", v1.PodPending, []v1.ResourceRequirements{requireOneGPU()})
	ssn.ClusterInfo.PodGroupInfos[root.UID] = root
	return root, tasks[0]
}

func layeredSnapshot(ssn *framework.Session) contractcheck.Snapshot {
	var snapshot contractcheck.Snapshot
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		for _, task := range job.GetAllPodsMap() {
			active := pod_status.IsActiveAllocatedStatus(task.Status)
			location := contractcheck.Location{Node: task.NodeName}
			for _, gpu := range task.FractionalGpuGroups {
				location.Devices = append(location.Devices, gpu.ID)
			}
			for _, zone := range task.NUMAPlacement.Zones {
				location.NUMA = append(location.NUMA, fmt.Sprint(zone.ZoneIndex))
			}
			snapshot.Tasks = append(snapshot.Tasks, contractcheck.TaskState{UID: string(task.UID), JobUID: string(job.UID),
				Status: task.Status.String(), Active: active, Running: active && task.Status != pod_status.Pipelined, Location: location})
		}
	}
	return snapshot
}

func layeredScore(score solutionQuality) contractcheck.Score {
	return contractcheck.Score{DirectRanks: score.DirectRanks, DisruptedJobs: score.DisruptedJobs,
		PodEvictions: score.PodEvictions, Relocations: score.Relocations, DescendingRanks: score.DescendingRanks}
}

func TestLayeredAdversarialInitialChainAndIndependentObserver(t *testing.T) {
	ssn, victims, job := qualityTestSession(3)
	root, pending := layeredRoot(t, ssn)
	// These locations must exist BEFORE capture. The final chain is root -> a -> b;
	// deciding direct membership from destination nodes would wrongly score all three.
	victims[0].NodeName, victims[1].NodeName, victims[2].NodeName = "root", "a", "b"
	var batches []utils.VictimBatch
	problem := contractcheck.ComparisonCase{Initial: layeredSnapshot(ssn), PendingJobUID: string(root.UID),
		Mode: contractcheck.Admission, RequiredTasks: []string{string(pending.UID)}, VictimOrder: []string{string(job.UID)}}
	for _, victim := range victims {
		batches = append(batches, utils.VictimBatch{JobUID: job.UID, TaskUIDs: []common_info.PodID{victim.UID}})
		problem.VictimBatches = append(problem.VictimBatches, contractcheck.VictimBatch{JobUID: string(job.UID), TaskUIDs: []string{string(victim.UID)}})
	}
	state := captureLayeredQualityState(ssn, root, map[common_info.PodGroupID]int{job.UID: 0}, batches)
	require.Equal(t, []common_info.PodID{pending.UID}, state.roots)
	reference, err := contractcheck.Freeze(problem)
	require.NoError(t, err)
	pending.NodeName = "root"
	require.NoError(t, root.UpdateTaskStatus(pending, pod_status.Allocated))
	for i, destination := range []string{"a", "b", "c"} {
		victims[i].NodeName = destination
	}
	out := contractcheck.Outcome{Solved: true, LiveStatement: true, PolicyAccepted: true, Final: layeredSnapshot(ssn)}
	for _, victim := range victims {
		out.Evicted = append(out.Evicted, string(victim.UID))
	}
	observed, err := reference.Validate(out)
	require.NoError(t, err)
	require.Equal(t, solutionQuality{DirectRanks: []int{0}, DisruptedJobs: 1, PodEvictions: 2,
		Relocations: 2, DescendingRanks: []int{0}}, state.Score())
	require.Equal(t, observed, layeredScore(state.Score()))
	// An arbitrarily expensive downstream chain cannot outweigh one later batch.
	later := solutionQuality{DirectRanks: []int{1}}
	require.Negative(t, state.Score().Compare(later))
	require.Equal(t, observed.Compare(layeredScore(later)), state.Score().Compare(later))
}

func TestLayeredAdversarialSameNodeAndCancelledEffects(t *testing.T) {
	for _, change := range []string{"gpu", "numa", "cancel"} {
		t.Run(change, func(t *testing.T) {
			ssn, victims, job := qualityTestSession(2)
			root, pending := layeredRoot(t, ssn)
			victims[0].NodeName, victims[1].NodeName = "root", "off-root"
			for _, task := range victims {
				task.FractionalGpuGroups = []schedulingv1alpha2.FractionalGpuGroup{{ID: "gpu0"}}
				task.NUMAPlacement.Zones = []pod_info.ZonePlacement{{ZoneIndex: 0}}
			}
			state := captureLayeredQualityState(ssn, root, map[common_info.PodGroupID]int{job.UID: 7},
				[]utils.VictimBatch{{JobUID: job.UID, TaskUIDs: []common_info.PodID{victims[0].UID, victims[1].UID}}})
			pending.NodeName = "root"
			require.NoError(t, root.UpdateTaskStatus(pending, pod_status.Allocated))
			for _, task := range victims {
				switch change {
				case "gpu":
					task.FractionalGpuGroups[0].ID = "gpu1"
				case "numa":
					task.NUMAPlacement.Zones[0].ZoneIndex = 1
				case "cancel":
					original := task.NodeName
					task.NodeName, task.Status = "speculation", pod_status.Releasing
					task.NodeName, task.Status = original, pod_status.Running
				}
			}
			if change == "cancel" {
				require.Equal(t, solutionQuality{}, state.Score())
			} else {
				require.Equal(t, solutionQuality{DirectRanks: []int{0}, DisruptedJobs: 1, PodEvictions: 1,
					Relocations: 1, DescendingRanks: []int{7}}, state.Score())
			}
		})
	}
}

func TestLayeredAdversarialResizeAndUnselectedAllocatedTarget(t *testing.T) {
	t.Run("resize stand-in selects original existing root", func(t *testing.T) {
		ssn, victims, job := qualityTestSession(1)
		root, pending := layeredRoot(t, ssn)
		pending.NodeName = "node"
		require.NoError(t, root.UpdateTaskStatus(pending, pod_status.Running))
		representative := root.CloneWithTasks([]*pod_info.PodInfo{pod_info.NewResizeStandIn(pending)})
		state := captureLayeredQualityState(ssn, representative, nil,
			[]utils.VictimBatch{{JobUID: job.UID, TaskUIDs: []common_info.PodID{victims[0].UID}}})
		require.Equal(t, []common_info.PodID{pending.UID}, state.roots)
		victims[0].NodeName = "elsewhere"
		require.Equal(t, solutionQuality{DirectRanks: []int{0}}, state.Score())
	})
	t.Run("unselected existing target node stays secondary", func(t *testing.T) {
		ssn, victims, job := qualityTestSession(1)
		root, tasks := createJobWithTasks(2, 99, "default", v1.PodPending, []v1.ResourceRequirements{requireOneGPU()})
		ssn.ClusterInfo.PodGroupInfos[root.UID] = root
		tasks[0].NodeName = "node"
		require.NoError(t, root.UpdateTaskStatus(tasks[0], pod_status.Running))
		representative := root.CloneWithTasks(tasks[1:])
		state := captureLayeredQualityState(ssn, representative, map[common_info.PodGroupID]int{job.UID: 3},
			[]utils.VictimBatch{{JobUID: job.UID, TaskUIDs: []common_info.PodID{victims[0].UID}}})
		require.Equal(t, []common_info.PodID{tasks[1].UID}, state.roots)
		tasks[1].NodeName = "selected-root"
		require.NoError(t, root.UpdateTaskStatus(tasks[1], pod_status.Allocated))
		victims[0].NodeName = "elsewhere"
		require.Equal(t, solutionQuality{DisruptedJobs: 1, PodEvictions: 1, Relocations: 1, DescendingRanks: []int{3}}, state.Score())
	})
}

func TestLayeredAdversarialRefinementImprovesDirectOnlyIncumbent(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	root := addGeneratorTestPendingJob(t, ssn, 1, 99, "team-pending")
	early, earlyTasks := addGeneratorTestJob(t, ssn, 1, 10, "team-victim", "node-1")
	late, lateTasks := addGeneratorTestJob(t, ssn, 1, 20, "team-victim", "node-2")
	queue := generatorTestVictimsQueue(ssn, early, late)
	frozen := queue.DrainVictimBatches()
	require.Len(t, frozen, 2)
	if frozen[0].JobUID != early.UID {
		early, late, earlyTasks, lateTasks = late, early, lateTasks, earlyTasks
	}
	selected := podgroup_info.GetTasksToAllocate(root, ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.SimulatedTaskAllocation)
	ssn.AddScenarioGenerator("layered-refine", func(ctx framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
		solve := ctx.(*SolveContext)
		pending := podgroup_info.GetTasksToAllocate(solve.PartialPendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.SimulatedTaskAllocation)
		return &portfolioTestGenerator{name: "layered-refine", scenarios: []api.ScenarioInfo{
			scenario.NewByNodeScenario(ssn, solve.PartialPendingJob, pending, lateTasks, nil),
			scenario.NewByNodeScenario(ssn, solve.PartialPendingJob, pending, earlyTasks, nil),
		}}
	})
	calls := 0
	solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), func(api.ScenarioInfo) bool { calls++; return true },
		generatorTestVictimsQueueFactory(ssn, early, late), framework.Reclaim, nil)
	solved, statement, _, search := solver.SolveWithResult(ssn, root)
	require.True(t, solved, "calls=%d attempts=%d reason=%s selected=%d", calls, solver.searchAttempts, search.Reason(), len(selected))
	require.NotNil(t, statement)
	defer statement.Discard()
	require.GreaterOrEqual(t, calls, 3, "direct-only incumbent must reach trial and replay rather than the zero-secondary-cost stop")
	require.Equal(t, pod_status.Releasing, earlyTasks[0].Status)
	require.Equal(t, pod_status.Running, lateTasks[0].Status)
	require.Equal(t, []int{0}, solver.quality.Score().DirectRanks)
}
