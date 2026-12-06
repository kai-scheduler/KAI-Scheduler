// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

func TestContractFullBatchSurvivesFailedHeuristicPrefix(t *testing.T) {
	for _, baseline := range []bool{true, false} {
		name := "candidate"
		if baseline {
			name = "baseline"
		}
		t.Run(name, func(t *testing.T) {
			ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1})
			require.NoError(t, ssn.InitNodeScoringPool())
			pending := addGeneratorTestPendingJob(t, ssn, 2, 10, "team-pending")
			setGeneratorTestMinAvailable(pending, 2)
			victim, victims := addGeneratorTestJob(t, ssn, 2, 20, "team-victim", "node-1", "node-2")
			var probes []int
			ssn.AddScenarioGenerator("prefix-misses", func(ctx framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
				solve := ctx.(*SolveContext)
				probes = append(probes, solve.ProbeK)
				generator := &portfolioTestGenerator{name: "prefix-misses"}
				if solve.ProbeK == 2 {
					tasks := podgroup_info.GetTasksToAllocate(solve.PartialPendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.SimulatedTaskAllocation)
					generator.scenarios = []api.ScenarioInfo{scenario.NewByNodeScenario(ssn, solve.PartialPendingJob, tasks, victims, nil)}
				}
				return generator
			})
			nodes := jobSolverResultTestFeasibleNodes(ssn)
			queue := generatorTestVictimsQueueFactory(ssn, victim)
			var solved bool
			var statement *framework.Statement
			if baseline {
				solved, statement, _, _ = NewBaselineJobsSolver(nodes, nil, queue, framework.Reclaim, nil).SolveWithResult(ssn, pending)
			} else {
				solved, statement, _, _ = NewJobsSolver(nodes, nil, queue, framework.Reclaim, nil).SolveWithResult(ssn, pending)
			}
			if statement != nil {
				defer statement.Discard()
			}
			require.Equal(t, !baseline, solved)
			if baseline {
				require.Nil(t, statement)
				require.Equal(t, []int{1}, probes)
			} else {
				require.NotNil(t, statement)
				require.True(t, pending.IsGangSatisfied())
				require.Equal(t, 2, pending.GetNumActiveUsedTasks())
				require.Equal(t, []int{1, 2}, probes)
			}
		})
	}
}

func TestContractRejectsRelaxedHierarchyWithoutLiveStatement(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	pending := addGeneratorTestPendingJob(t, ssn, 2, 10, "team-pending")
	setGeneratorTestMinAvailable(pending, 2)
	victim, victims := addGeneratorTestJob(t, ssn, 2, 20, "team-victim", "node-1", "node-2")
	validatorCalls := 0
	ssn.AddScenarioGenerator("relaxed-admission", func(ctx framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
		solve := ctx.(*SolveContext)
		selected := podgroup_info.GetTasksToAllocate(solve.PartialPendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.SimulatedTaskAllocation)
		// A generator may produce a feasible partial representative, but that cannot
		// grant ownership of an admission statement for the original two-pod gang.
		relaxed := getPartialJobRepresentative(pending, selected[:1])
		return &portfolioTestGenerator{name: "relaxed-admission", scenarios: []api.ScenarioInfo{
			scenario.NewByNodeScenario(ssn, relaxed, selected[:1], victims, nil),
		}}
	})
	solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), func(api.ScenarioInfo) bool { validatorCalls++; return true }, generatorTestVictimsQueueFactory(ssn, victim), framework.Reclaim, nil)
	solved, statement, _, result := solver.SolveWithResult(ssn, pending)
	require.False(t, solved)
	require.Nil(t, statement)
	require.Equal(t, SearchResultGeneratorsExhausted, result.Reason())
	require.Positive(t, validatorCalls, "retained simulation succeeded before final hierarchy rejection")
	require.Zero(t, pending.GetNumActiveUsedTasks())
	for _, task := range pending.GetAllPodsMap() {
		require.Equal(t, pod_status.Pending, task.Status)
		require.Empty(t, task.NodeName)
	}
	for _, task := range victims {
		require.Equal(t, pod_status.Running, task.Status)
	}
	for _, node := range ssn.ClusterInfo.Nodes {
		require.True(t, node.ReleasingVector.IsZero())
	}

	// Reuse the restored input with a stream that supplies a valid full scenario
	// after the relaxed one. Rejection must permit continued search in that stream.
	ssn.ScenarioGeneratorRegistrations = nil
	fullRejections := 0
	ssn.AddScenarioGenerator("relaxed-then-full", func(ctx framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
		solve := ctx.(*SolveContext)
		selected := podgroup_info.GetTasksToAllocate(solve.PartialPendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.SimulatedTaskAllocation)
		relaxed := getPartialJobRepresentative(pending, selected[:1])
		candidates := []api.ScenarioInfo{scenario.NewByNodeScenario(ssn, relaxed, selected[:1], victims, nil)}
		if solve.ProbeK == 2 {
			candidates = append(candidates, scenario.NewByNodeScenario(ssn, solve.PartialPendingJob, selected, victims, nil))
		}
		return &portfolioTestGenerator{name: "relaxed-then-full", scenarios: candidates}
	})
	solver = NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), func(sn api.ScenarioInfo) bool {
		if !pending.IsGangSatisfied() {
			fullRejections++
		}
		return true
	}, generatorTestVictimsQueueFactory(ssn, victim), framework.Reclaim, nil)
	solved, statement, _, result = solver.SolveWithResult(ssn, pending)
	if statement != nil {
		defer statement.Discard()
	}
	require.True(t, solved)
	require.NotNil(t, statement)
	require.Equal(t, SearchResultSolved, result.Reason())
	require.Positive(t, fullRejections)
	require.True(t, pending.IsGangSatisfied())
}

func TestContractResizeSuccessRequiresNoTaskCountProgress(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 2})
	require.NoError(t, ssn.InitNodeScoringPool())
	job, tasks := addGeneratorTestJob(t, ssn, 1, 10, "team-pending", "node-1")
	victim, victims := addGeneratorTestJob(t, ssn, 1, 20, "team-victim", "node-1")
	standIn := pod_info.NewResizeStandIn(tasks[0])
	representative := job.CloneWithTasks([]*pod_info.PodInfo{standIn})
	require.True(t, ssn.ClusterInfo.Nodes["node-1"].IsInPlaceResizeAllocatable(tasks[0]))
	ssn.AddScenarioGenerator("resize", func(ctx framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
		solve := ctx.(*SolveContext)
		return &portfolioTestGenerator{name: "resize", scenarios: []api.ScenarioInfo{
			scenario.NewByNodeScenario(ssn, solve.PartialPendingJob, []*pod_info.PodInfo{standIn}, victims, nil),
		}}
	})
	before := job.GetNumActiveUsedTasks()
	solved, statement, _, result := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), nil, generatorTestVictimsQueueFactory(ssn, victim), framework.Reclaim, nil).SolveWithResult(ssn, representative)
	if statement != nil {
		defer statement.Discard()
	}
	require.True(t, solved)
	require.NotNil(t, statement)
	require.Equal(t, SearchResultSolved, result.Reason())
	require.Equal(t, before, job.GetNumActiveUsedTasks())
	require.Equal(t, "node-1", tasks[0].NodeName)
}
