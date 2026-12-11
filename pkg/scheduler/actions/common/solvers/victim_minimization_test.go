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
)

// Control for the tests below: without minimization the scenario evicts both of its victims.
func TestSolveEvictsEveryScenarioVictimWithoutMinimization(t *testing.T) {
	ssn, sn, _ := newVictimMinimizationTestScenario(t, 1)
	solver := newByPodSolver(map[string]*node_info.NodeInfo{}, nil, false, framework.Reclaim)

	result := solver.solve(ssn, sn)

	require.True(t, result.solved)
	require.Len(t, result.victimsTasks, 2)
	result.statement.Discard()
}

func TestMinimizeVictimsSparesTheVictimThePendingJobDoesNotNeed(t *testing.T) {
	ssn, sn, victims := newVictimMinimizationTestScenario(t, 1)
	solver := newByPodSolver(map[string]*node_info.NodeInfo{}, nil, false, framework.Reclaim)
	solver.victimMinimization = &victimMinimization{}

	result := solver.solve(ssn, sn)

	require.True(t, result.solved)
	require.Len(t, result.victimsTasks, 1)
	evicted := result.victimsTasks[0]
	require.Equal(t, sn.PendingTasks()[0].NodeName, evicted.NodeName,
		"the evicted victim is the one whose node the pending task took")
	for _, victim := range victims {
		if victim != evicted {
			require.Equal(t, pod_status.Running, victim.Status)
		}
	}
	require.Len(t, result.victimJobs, 1)
	result.statement.Discard()
	for _, victim := range victims {
		require.Equal(t, pod_status.Running, victim.Status, "discarding the statement restores every victim")
	}
}

func TestMinimizeVictimsKeepsEveryVictimThePendingJobNeeds(t *testing.T) {
	ssn, sn, victims := newVictimMinimizationTestScenario(t, 2)
	solver := newByPodSolver(map[string]*node_info.NodeInfo{}, nil, false, framework.Reclaim)
	solver.victimMinimization = &victimMinimization{}

	result := solver.solve(ssn, sn)

	require.True(t, result.solved)
	require.ElementsMatch(t, victims, result.victimsTasks)
	// Every attempt to spare a victim failed, so the statement had to be rebuilt.
	for _, task := range sn.PendingTasks() {
		require.Equal(t, pod_status.Pipelined, task.Status)
	}
	for _, victim := range victims {
		require.Equal(t, pod_status.Releasing, victim.Status)
	}
	result.statement.Discard()
}

func TestMinimizeVictimsKeepsVictimsTheValidatorRequires(t *testing.T) {
	ssn, sn, victims := newVictimMinimizationTestScenario(t, 1)
	requireAllEvicted := func(api.ScenarioInfo) bool {
		for _, victim := range victims {
			if victim.Status == pod_status.Running {
				return false
			}
		}
		return true
	}
	solver := newByPodSolver(map[string]*node_info.NodeInfo{}, requireAllEvicted, false, framework.Reclaim)
	solver.victimMinimization = &victimMinimization{validator: requireAllEvicted}

	result := solver.solve(ssn, sn)

	require.True(t, result.solved)
	require.Len(t, result.victimsTasks, 2)
	result.statement.Discard()
}

func TestMinimizeVictimsStopsWhenTheSearchBudgetIsExhausted(t *testing.T) {
	ssn, sn, _ := newVictimMinimizationTestScenario(t, 1)
	solver := newByPodSolver(map[string]*node_info.NodeInfo{}, nil, false, framework.Reclaim)
	stopped := func() bool { return true }
	solver.victimMinimization = &victimMinimization{shouldStop: stopped}
	solved := &solutionResult{solved: true}

	// Both victims hold a node of their own and no pending task is placed yet, so only the
	// budget-checked loop could shrink the set.
	result := solver.minimizeVictims(ssn, sn, ssn.Statement(), 0, groupVictimsByJob(sn.PotentialVictimsTasks()),
		nil, solved)

	require.Same(t, solved, result)
}

func TestGroupVictimsByJobKeepsVictimOrderAndOriginalNodes(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 2, "node-2": 1})
	_, firstJobTasks := addGeneratorTestJob(t, ssn, 2, 20, "team-victim", "node-1", "node-2")
	_, secondJobTasks := addGeneratorTestJob(t, ssn, 1, 30, "team-victim", "node-1")

	groups := groupVictimsByJob([]*pod_info.PodInfo{firstJobTasks[0], secondJobTasks[0], firstJobTasks[1]})

	require.Len(t, groups, 2)
	require.Equal(t, firstJobTasks, groups[0].tasks)
	require.ElementsMatch(t, []string{"node-1", "node-2"}, groups[0].nodes.UnsortedList())
	require.Equal(t, secondJobTasks, groups[1].tasks)
	require.ElementsMatch(t, []string{"node-1"}, groups[1].nodes.UnsortedList())
}

// newVictimMinimizationTestScenario builds two 1-GPU nodes, each held by a 1-task job, and a
// pending job of pendingTasks 1-GPU tasks. The scenario evicts both running jobs.
func newVictimMinimizationTestScenario(
	t *testing.T, pendingTasks int,
) (*framework.Session, *scenario.ByNodeScenario, []*pod_info.PodInfo) {
	t.Helper()

	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	_, firstVictim := addGeneratorTestJob(t, ssn, 1, 20, "team-victim", "node-1")
	_, secondVictim := addGeneratorTestJob(t, ssn, 1, 21, "team-victim", "node-2")
	victims := append(firstVictim, secondVictim...)

	pendingJob := addGeneratorTestPendingJob(t, ssn, pendingTasks, 5, "team-pending")
	setGeneratorTestMinAvailable(pendingJob, pendingTasks)
	tasksToAllocate := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.SimulatedTaskAllocation)
	require.Len(t, tasksToAllocate, pendingTasks)
	return ssn, scenario.NewByNodeScenario(ssn, pendingJob, tasksToAllocate, victims, nil), victims
}
