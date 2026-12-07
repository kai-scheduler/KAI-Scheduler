// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func addElasticUnitGenerator(ssn *framework.Session) {
	ssn.AddScenarioGenerator("elastic-unit", func(raw framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
		return NewVictimBundleGenerator(raw.(*SolveContext), "elastic-unit", true, nil)
	})
}

func TestElasticUnitFailedReplayRestoresSharedFeasibleNodes(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1, "node-3": 1, "node-4": 1, "witness": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	victim, _ := addGeneratorTestJob(t, ssn, 4, 20, "team-victim", "node-1", "node-2", "node-3", "node-4")
	setGeneratorTestMinAvailable(victim, 2)
	_, witnesses := addGeneratorTestJob(t, ssn, 1, 30, "team-witness", "witness")
	witness := witnesses[0]
	witness.NUMAPlacement.MemoryGroups = []pod_info.MemoryGroupPlacement{{Mask: 1}}
	pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
	first, _ := podgroup_info.GetTasksToEvict(victim, ssn.SubGroupOrderFn, ssn.TaskOrderFn)
	require.Len(t, first, 1)
	firstUID, firstNode := first[0].UID, first[0].NodeName
	allocations := 0
	ssn.AddEventHandler(&framework.EventHandler{
		AllocateFunc: func(event *framework.Event) {
			if event.Task.Job == pending.UID {
				allocations++
				if allocations == 1 {
					witness.NUMAPlacement.MemoryGroups[0].Mask = 3
				}
			}
		},
		DeallocateFunc: func(event *framework.Event) {
			if event.Task.Job == pending.UID {
				witness.NUMAPlacement.MemoryGroups[0].Mask = 1
			}
		},
	})
	var sharedNodes map[string]*node_info.NodeInfo
	ssn.AddScenarioGenerator("elastic-unit", func(raw framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
		ctx := raw.(*SolveContext)
		sharedNodes = ctx.FeasibleNodes
		return NewVictimBundleGenerator(ctx, "elastic-unit", true, nil)
	})
	firstVisits := 0
	solver := NewJobsSolver([]*node_info.NodeInfo{ssn.ClusterInfo.Nodes["witness"]}, func(raw api.ScenarioInfo) bool {
		for _, task := range raw.(*scenario.ByNodeScenario).PotentialVictimsTasks() {
			if task.UID == firstUID {
				firstVisits++
				if firstVisits > 1 {
					require.NotContains(t, sharedNodes, firstNode, "the original mutable context must be restored before replay and subsequent alternatives")
					return false
				}
			}
		}
		return true
	}, generatorTestVictimsQueueFactory(ssn, victim), framework.Reclaim, nil)
	solved, statement, _, _ := solver.SolveWithResult(ssn, pending)
	require.True(t, solved)
	require.NotNil(t, statement)
	defer statement.Discard()
	require.GreaterOrEqual(t, firstVisits, 2)
	require.Equal(t, pod_status.Running, victim.GetAllPodsMap()[firstUID].Status)
	require.True(t, victim.IsGangSatisfied())
}

func TestElasticUnitCertificatePreservesCoreAndFirstBatch(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1, "node-3": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	victim, tasks := addGeneratorTestJob(t, ssn, 3, 20, "team-victim", "node-1", "node-2", "node-3")
	setGeneratorTestMinAvailable(victim, 2)
	pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
	first, more := podgroup_info.GetTasksToEvict(victim, ssn.SubGroupOrderFn, ssn.TaskOrderFn)
	require.True(t, more)
	require.Len(t, first, 1)
	firstUID := first[0].UID
	addElasticUnitGenerator(ssn)
	solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), nil, generatorTestVictimsQueueFactory(ssn, victim), framework.Reclaim, nil)
	solved, statement, _, _ := solver.SolveWithResult(ssn, pending)
	require.True(t, solved)
	require.NotNil(t, statement)
	defer statement.Discard()
	require.Equal(t, 1, solver.searchAttempts)
	require.Zero(t, solver.replayAttempts)
	require.Equal(t, 1, solver.rankQueue.Len(), "a certified first elastic batch must leave the frozen rank stream undrained")
	require.Equal(t, 2, victim.GetActiveAllocatedTasksCount())
	require.True(t, victim.IsGangSatisfied())
	for _, task := range tasks {
		if task.UID == firstUID {
			require.Equal(t, pod_status.Releasing, task.Status)
		} else {
			require.Equal(t, pod_status.Running, task.Status)
		}
	}
	statement.Discard()
	require.Equal(t, 3, victim.GetActiveAllocatedTasksCount())
	require.Zero(t, pending.GetNumActiveUsedTasks())
	for _, task := range tasks {
		require.Equal(t, pod_status.Running, task.Status)
	}
}

func TestElasticUnitRejectedFirstSurplusResumesScoredSearch(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1, "node-3": 1, "node-4": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	victim, tasks := addGeneratorTestJob(t, ssn, 4, 20, "team-victim", "node-1", "node-2", "node-3", "node-4")
	setGeneratorTestMinAvailable(victim, 2)
	pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
	first, more := podgroup_info.GetTasksToEvict(victim, ssn.SubGroupOrderFn, ssn.TaskOrderFn)
	require.True(t, more)
	require.Len(t, first, 1)
	firstUID := first[0].UID
	addElasticUnitGenerator(ssn)
	rejections := 0
	solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), func(raw api.ScenarioInfo) bool {
		for _, task := range raw.(*scenario.ByNodeScenario).PotentialVictimsTasks() {
			if task.UID == firstUID {
				rejections++
				return false
			}
		}
		return true
	}, generatorTestVictimsQueueFactory(ssn, victim), framework.Reclaim, nil)
	solved, statement, _, _ := solver.SolveWithResult(ssn, pending)
	require.True(t, solved)
	require.NotNil(t, statement)
	defer statement.Discard()
	require.Positive(t, rejections)
	require.NotNil(t, solver.quality, "rejecting the first batch must resume ordinary frozen-rank scoring")
	require.True(t, solver.rankQueue.IsEmpty())
	require.Equal(t, pod_status.Running, victim.GetAllPodsMap()[firstUID].Status)
	require.True(t, victim.IsGangSatisfied())
	require.Equal(t, 3, victim.GetActiveAllocatedTasksCount())
	statement.Discard()
	require.Zero(t, pending.GetNumActiveUsedTasks())
	for _, task := range tasks {
		require.Equal(t, pod_status.Running, task.Status)
	}
}

func TestElasticUnitCertificateObservesUnreportedSameNodePlacementChanges(t *testing.T) {
	for _, change := range []string{"gpu-group", "numa-memory"} {
		t.Run(change, func(t *testing.T) {
			ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1, "node-3": 1, "witness": 1})
			require.NoError(t, ssn.InitNodeScoringPool())
			victim, _ := addGeneratorTestJob(t, ssn, 3, 20, "team-victim", "node-1", "node-2", "node-3")
			setGeneratorTestMinAvailable(victim, 2)
			_, witnesses := addGeneratorTestJob(t, ssn, 1, 30, "team-witness", "witness")
			witness := witnesses[0]
			witness.FractionalGpuGroups = []schedulingv1alpha2.FractionalGpuGroup{{ID: "original"}}
			witness.NUMAPlacement.MemoryGroups = []pod_info.MemoryGroupPlacement{{Mask: 1}}
			pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
			allocations, reversals := 0, 0
			// Model a plugin effect outside the candidate victim list. The matching
			// inverse callback makes rollback restore the original scoring baseline.
			ssn.AddEventHandler(&framework.EventHandler{
				AllocateFunc: func(event *framework.Event) {
					if event.Task.Job != pending.UID {
						return
					}
					allocations++
					if allocations != 1 {
						return
					}
					if change == "gpu-group" {
						witness.FractionalGpuGroups[0].ID = "changed"
					} else {
						witness.NUMAPlacement.MemoryGroups[0].Mask = 3
					}
				},
				DeallocateFunc: func(event *framework.Event) {
					if event.Task.Job == pending.UID {
						reversals++
						witness.FractionalGpuGroups[0].ID = "original"
						witness.NUMAPlacement.MemoryGroups[0].Mask = 1
					}
				},
			})
			addElasticUnitGenerator(ssn)
			solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), nil, generatorTestVictimsQueueFactory(ssn, victim), framework.Reclaim, nil)
			solved, statement, _, _ := solver.SolveWithResult(ssn, pending)
			require.True(t, solved)
			require.NotNil(t, statement)
			defer statement.Discard()
			require.GreaterOrEqual(t, allocations, 2, "unreported placement changes must prevent the first speculative statement from being returned")
			require.Positive(t, reversals)
			require.NotNil(t, solver.quality)
			require.True(t, solver.rankQueue.IsEmpty())
			require.Equal(t, "witness", witness.NodeName)
			require.Equal(t, "original", witness.FractionalGpuGroups[0].ID)
			require.Equal(t, pod_info.NUMAMask(1), witness.NUMAPlacement.MemoryGroups[0].Mask)
			require.True(t, victim.IsGangSatisfied())
		})
	}
}
