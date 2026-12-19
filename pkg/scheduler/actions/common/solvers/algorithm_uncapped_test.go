// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"fmt"
	"math/bits"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

func TestAlgorithmUncappedRejectedSimulationsRollback(t *testing.T) {
	ssn, pending, victim, victims, clean := uncappedFixture(t)
	ssn.AddScenarioGenerator("many", uncappedFactory(ssn, victims, new(int), 100, nil))
	calls := 0
	solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), func(api.ScenarioInfo) bool {
		calls++
		require.Positive(t, pending.GetNumActiveUsedTasks(), "validator must observe a real successful simulation")
		return false
	}, generatorTestVictimsQueueFactory(ssn, victim), framework.Reclaim, nil)
	solved, statement, _, result := solver.SolveWithResult(ssn, pending)
	require.False(t, solved)
	require.Nil(t, statement)
	require.Nil(t, result.solution, "bounded failure carries no feasibility certificate")
	require.Equal(t, SearchResultGeneratorsExhausted, result.Reason())
	require.Equal(t, 120, calls, "all distinct rejected plans must be simulated beyond the old cap")
	require.Equal(t, calls, solver.searchAttempts)
	require.Zero(t, solver.replayAttempts)
	clean()
}

func TestAlgorithmUncappedLateSuccessTransfersStatement(t *testing.T) {
	ssn, pending, victim, victims, clean := uncappedFixture(t)
	ssn.AddScenarioGenerator("many", uncappedFactory(ssn, victims, new(int), 100, nil))
	calls := 0
	solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), func(api.ScenarioInfo) bool {
		calls++
		return calls >= 90
	}, generatorTestVictimsQueueFactory(ssn, victim), framework.Reclaim, nil)
	solved, statement, _, result := solver.SolveWithResult(ssn, pending)
	require.True(t, solved)
	require.NotNil(t, statement)
	defer statement.Discard()
	require.Equal(t, SearchResultSolved, result.Reason())
	require.GreaterOrEqual(t, calls, 90)
	require.GreaterOrEqual(t, solver.searchAttempts, 90)
	require.Equal(t, calls, solver.searchAttempts+solver.replayAttempts)
	require.True(t, pending.IsGangSatisfied())
	require.Equal(t, 2, pending.GetNumActiveUsedTasks())
	releasing := 0
	for _, task := range victims {
		if task.Status == pod_status.Releasing {
			releasing++
		}
	}
	require.GreaterOrEqual(t, releasing, 2, "a complex incumbent exercises the refinement guard")
	statement.Discard()
	clean()
}

func TestAlgorithmUncappedRecoveryAcrossProbesAndGenerators(t *testing.T) {
	ssn, pending, victim, victims, clean := uncappedFixture(t)
	cursor := 0
	var probes []string
	ssn.AddScenarioGenerator("first", uncappedFactory(ssn, victims, &cursor, 10, &probes))
	ssn.AddScenarioGenerator("second", uncappedFactory(ssn, victims, &cursor, 80, &probes))
	// The helper's generator name does not affect registration ordering.
	calls := 0
	solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), func(api.ScenarioInfo) bool {
		calls++
		return false
	}, generatorTestVictimsQueueFactory(ssn, victim), framework.Reclaim, nil)
	solved, statement, _, result := solver.SolveWithResult(ssn, pending)
	require.False(t, solved)
	require.Nil(t, statement)
	require.Equal(t, SearchResultGeneratorsExhausted, result.Reason())
	require.Equal(t, []string{"10:2", "10:1", "10:2", "80:2", "80:1", "80:2"}, probes)
	require.Equal(t, 120, calls, "remaining unique plans stay reachable across generators and probes")
	require.Equal(t, calls, solver.searchAttempts)
	require.Zero(t, solver.replayAttempts)
	clean()
}

func TestAlgorithmUncappedReplayRejectionReturnsCleanFailure(t *testing.T) {
	ssn, pending, victim, victims, clean := uncappedFixture(t)
	ssn.AddScenarioGenerator("many", uncappedFactory(ssn, victims, new(int), 5, nil))
	calls := 0
	solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), func(api.ScenarioInfo) bool {
		calls++
		return calls == 1
	}, generatorTestVictimsQueueFactory(ssn, victim), framework.Reclaim, nil)
	solved, statement, _, result := solver.SolveWithResult(ssn, pending)
	require.False(t, solved)
	require.Nil(t, statement)
	require.Nil(t, result.solution)
	require.Equal(t, SearchResultGeneratorsExhausted, result.Reason())
	require.Equal(t, 15, solver.searchAttempts, "five initial/refinement trials followed by five prefix and five final recovery trials")
	require.Equal(t, 2, solver.replayAttempts, "the original certificate has two bounded replay attempts")
	require.Equal(t, solver.searchAttempts+solver.replayAttempts, calls)
	clean()
}

// Seven occupied GPUs provide over a hundred distinct feasible victim subsets;
// failed-scenario memoization cannot hide a residual simulation-count cap.
func uncappedFixture(t *testing.T) (*framework.Session, *podgroup_info.PodGroupInfo, *podgroup_info.PodGroupInfo, []*pod_info.PodInfo, func()) {
	t.Helper()
	ssn := newGeneratorTestSession(t, map[string]int{"node": 7})
	require.NoError(t, ssn.InitNodeScoringPool())
	pending := addGeneratorTestPendingJob(t, ssn, 2, 10, "pending")
	setGeneratorTestMinAvailable(pending, 2)
	victim, victims := addGeneratorTestJob(t, ssn, 7, 20, "victim", "node")
	setGeneratorTestMinAvailable(victim, 1)
	node := ssn.ClusterInfo.Nodes["node"]
	idle, used, releasing := node.IdleVector.Clone(), node.UsedVector.Clone(), node.ReleasingVector.Clone()
	clean := func() {
		t.Helper()
		for _, task := range pending.GetAllPodsMap() {
			require.Equal(t, pod_status.Pending, task.Status)
			require.Empty(t, task.NodeName)
		}
		for _, task := range victims {
			require.Equal(t, pod_status.Running, task.Status)
			require.Equal(t, "node", task.NodeName)
		}
		require.Equal(t, idle, node.IdleVector)
		require.Equal(t, used, node.UsedVector)
		require.Equal(t, releasing, node.ReleasingVector)
	}
	return ssn, pending, victim, victims, clean
}

func uncappedFactory(ssn *framework.Session, victims []*pod_info.PodInfo, cursor *int, count int, probes *[]string) framework.ScenarioGeneratorFactory {
	var subsets [][]*pod_info.PodInfo
	for mask := 1; mask < 1<<len(victims); mask++ {
		if bits.OnesCount(uint(mask)) < 2 {
			continue
		}
		var tasks []*pod_info.PodInfo
		for index, task := range victims {
			if mask&(1<<index) != 0 {
				tasks = append(tasks, task)
			}
		}
		subsets = append(subsets, tasks)
	}
	return func(ctx framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
		solve := ctx.(*SolveContext)
		if probes != nil {
			*probes = append(*probes, fmt.Sprintf("%d:%d", count, solve.ProbeK))
		}
		selected := podgroup_info.GetTasksToAllocate(solve.PartialPendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.SimulatedTaskAllocation)
		stream := &portfolioTestGenerator{name: fmt.Sprintf("stream-%d", count)}
		for index := 0; index < count && *cursor < len(subsets); index++ {
			stream.scenarios = append(stream.scenarios, scenario.NewByNodeScenario(ssn, solve.PartialPendingJob, selected, subsets[*cursor], nil))
			(*cursor)++
		}
		return stream
	}
}
