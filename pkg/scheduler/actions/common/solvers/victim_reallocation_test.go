// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"slices"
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

func TestVictimsReallocatableInOnePass(t *testing.T) {
	ssn, pendingJob, elasticTasks, gangTasks := newVictimReallocationTestSession(t)
	pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.SimulatedTaskAllocation)

	tests := []struct {
		name    string
		victims []*pod_info.PodInfo
		want    bool
	}{
		{name: "one task of an elastic job", victims: elasticTasks[:1], want: true},
		{name: "two tasks of an elastic job", victims: elasticTasks[:2], want: false},
		{name: "a whole gang", victims: gangTasks, want: true},
		{name: "part of a gang", victims: gangTasks[:1], want: true},
		{
			name:    "one task of an elastic job and a whole gang",
			victims: append(slices.Clone(elasticTasks[:1]), gangTasks...),
			want:    true,
		},
		{
			name:    "two tasks of an elastic job and a whole gang",
			victims: append(slices.Clone(elasticTasks[:2]), gangTasks...),
			want:    false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, tt.victims, nil)
			require.Equal(t, tt.want, VictimsReallocatableInOnePass(sn))
		})
	}
}

// The consolidation search skips the scenarios VictimsReallocatableInOnePass fails. That loses no solution as
// long as simulating any of them leaves a victim releasing, which this checks for every victim subset.
func TestVictimsReallocatableInOnePassFailsOnlyScenariosTheSimulationRejects(t *testing.T) {
	ssn, pendingJob, elasticTasks, gangTasks := newVictimReallocationTestSession(t)
	require.NoError(t, ssn.InitNodeScoringPool())
	pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.SimulatedTaskAllocation)
	victims := append(slices.Clone(elasticTasks), gangTasks...)

	failed, solved := 0, 0
	for mask := 1; mask < 1<<len(victims); mask++ {
		var subset []*pod_info.PodInfo
		for i, task := range victims {
			if mask&(1<<i) != 0 {
				subset = append(subset, task)
			}
		}
		sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, subset, nil)
		reallocatable := VictimsReallocatableInOnePass(sn)

		feasibleNodes := map[string]*node_info.NodeInfo{}
		for name, node := range ssn.ClusterInfo.Nodes {
			feasibleNodes[name] = node
		}
		result := newByPodSolver(feasibleNodes, everyVictimPlacedAgain, false, framework.Consolidation).solve(ssn, sn)
		if result.statement != nil {
			result.statement.Discard()
		}

		if result.solved {
			solved++
			require.True(t, reallocatable, "the simulation placed every victim of %v again", taskNames(subset))
		}
		if !reallocatable {
			failed++
		}
	}
	require.Positive(t, failed, "no scenario exercised the check")
	require.Positive(t, solved, "no scenario solved, so the comparison proves nothing")
}

func TestSolvePartialJobRejectsScenariosFailingThePrecheckWithoutSimulating(t *testing.T) {
	ssn, solver, pendingJob, victimTasks := newSolverDedupTestSetup(t)
	validatorCalls := 0
	solver.solutionValidator = func(api.ScenarioInfo) bool {
		validatorCalls++
		return false
	}
	solver.WithScenarioPrecheck(func(api.ScenarioInfo) bool { return false })
	sn := scenario.NewByNodeScenario(ssn, pendingJob, dedupCacheTestPendingTasks(ssn, pendingJob), victimTasks, nil)
	simulated := map[string]string{"action": "reclaim", "generator": "precheck-skip", "state": "simulated"}
	rejected := map[string]string{
		"action": "reclaim", "generator": "precheck-skip", "state": scenarioSearchResultValidatorRejected,
	}
	simulatedBefore := scenarioSearchCounterValue(t, "scenario_search_scenarios_total", simulated)
	rejectedBefore := scenarioSearchCounterValue(t, "scenario_search_scenarios_total", rejected)

	result := solvePartialJobForDedupTest(t, solver, ssn, pendingJob, "precheck-skip", []api.ScenarioInfo{sn})

	require.NotEqual(t, SearchResultSolved, result.Reason())
	require.Zero(t, validatorCalls)
	require.Equal(t, simulatedBefore, scenarioSearchCounterValue(t, "scenario_search_scenarios_total", simulated))
	require.Equal(t, rejectedBefore+1, scenarioSearchCounterValue(t, "scenario_search_scenarios_total", rejected))
	require.True(t, solver.failedScenarios.Has(fingerprintScenario(sn)))
}

// Positive control for the test above: without the precheck the same scenario is simulated and reaches the
// validator.
func TestSolvePartialJobSimulatesScenariosWithoutAPrecheck(t *testing.T) {
	ssn, solver, pendingJob, victimTasks := newSolverDedupTestSetup(t)
	validatorCalls := 0
	solver.solutionValidator = func(api.ScenarioInfo) bool {
		validatorCalls++
		return false
	}
	sn := scenario.NewByNodeScenario(ssn, pendingJob, dedupCacheTestPendingTasks(ssn, pendingJob), victimTasks, nil)
	simulated := map[string]string{"action": "reclaim", "generator": "no-precheck", "state": "simulated"}
	simulatedBefore := scenarioSearchCounterValue(t, "scenario_search_scenarios_total", simulated)

	result := solvePartialJobForDedupTest(t, solver, ssn, pendingJob, "no-precheck", []api.ScenarioInfo{sn})

	require.NotEqual(t, SearchResultSolved, result.Reason())
	require.Equal(t, 1, validatorCalls)
	require.Equal(t, simulatedBefore+1, scenarioSearchCounterValue(t, "scenario_search_scenarios_total", simulated))
}

// newVictimReallocationTestSession runs an elastic job (three tasks, minAvailable 1) on node-1 and a gang (two
// tasks, minAvailable 2) on node-2, leaves node-3 empty, and adds a pending single-GPU job.
func newVictimReallocationTestSession(t *testing.T) (
	*framework.Session, *podgroup_info.PodGroupInfo, []*pod_info.PodInfo, []*pod_info.PodInfo,
) {
	t.Helper()

	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 3, "node-2": 2, "node-3": 4})
	_, elasticTasks := addGeneratorTestJob(t, ssn, 3, 10, "team-elastic", "node-1")
	gang, gangTasks := addGeneratorTestJob(t, ssn, 2, 20, "team-gang", "node-2")
	setGeneratorTestMinAvailable(gang, 2)
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 50, "team-pending")
	return ssn, pendingJob, elasticTasks, gangTasks
}

func everyVictimPlacedAgain(sn api.ScenarioInfo) bool {
	for _, victim := range sn.GetVictims() {
		for _, task := range victim.Tasks {
			if task.Status == pod_status.Releasing {
				return false
			}
		}
	}
	return true
}

func taskNames(tasks []*pod_info.PodInfo) []string {
	names := make([]string, 0, len(tasks))
	for _, task := range tasks {
		names = append(names, task.Name)
	}
	return names
}
