// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

func TestBorrowedUnitRejectedPolicyResumesWithoutRepeatingVictim(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	first, firstTasks := addGeneratorTestJob(t, ssn, 1, 20, "team-victim", "node-1")
	second, secondTasks := addGeneratorTestJob(t, ssn, 1, 21, "team-victim", "node-2")
	pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
	queue := generatorTestVictimsQueueFactory(ssn, first, second)
	firstUID := queue().PeekNextJob().UID
	var visits []common_info.PodGroupID
	ssn.AddScenarioGenerator("borrowed-unit", func(ctx framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
		return NewVictimBundleGenerator(ctx.(*SolveContext), "borrowed-unit", true, nil)
	})
	solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), func(sn api.ScenarioInfo) bool {
		victims := sn.(*scenario.ByNodeScenario).PotentialVictimsTasks()
		require.Len(t, victims, 1)
		visits = append(visits, victims[0].Job)
		return victims[0].Job != firstUID
	}, queue, framework.Reclaim, nil)
	solved, statement, _, _ := solver.SolveWithResult(ssn, pending)
	defer func() {
		if statement != nil {
			statement.Discard()
		}
	}()
	require.True(t, solved)
	require.NotNil(t, statement)
	require.Len(t, visits, 3)
	require.Equal(t, firstUID, visits[0])
	require.NotEqual(t, firstUID, visits[1])
	// The rejected batch is not explored again. Priority refinement replays the
	// accepted certificate once after discarding its speculative statement.
	require.Equal(t, visits[1], visits[2])
	require.Equal(t, 2, solver.searchAttempts)
	require.Equal(t, 1, solver.replayAttempts)
	statement.Discard()
	statement = nil
	for _, job := range []*podgroup_info.PodGroupInfo{first, second} {
		require.Equal(t, 1, job.GetActiveAllocatedTasksCount())
	}
	require.Equal(t, pod_status.Running, firstTasks[0].Status)
	require.Equal(t, pod_status.Running, secondTasks[0].Status)
	require.Zero(t, pending.GetNumActiveUsedTasks())
}

func TestBorrowedUnitStreamRetainsFallbackAfterRejection(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1, "node-3": 1})
	first, _ := addGeneratorTestJob(t, ssn, 1, 20, "team-victim", "node-1")
	second, _ := addGeneratorTestJob(t, ssn, 1, 21, "team-victim", "node-2")
	_, tasks := addGeneratorTestJob(t, ssn, 1, 22, "team-victim", "node-3")
	pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
	frozen := generatorTestVictimsQueue(ssn, first, second)
	mutableCalls := 0
	peekAvailable := true
	ctx := &SolveContext{Session: ssn, PartialPendingJob: pending, FeasibleNodes: ssn.ClusterInfo.Nodes,
		GenerateVictimsQueue: func() *utils.JobsOrderByQueues { mutableCalls++; return frozen.Clone() },
		PeekVictim: func() *podgroup_info.PodGroupInfo {
			if !peekAvailable {
				return nil
			}
			peekAvailable = false
			return frozen.PeekNextJob()
		},
	}
	fallbackCalls := 0
	g := NewVictimBundleGenerator(ctx, "borrowed-unit", true, func() framework.ScenarioGenerator {
		fallbackCalls++
		return &portfolioTestGenerator{name: "coverage", scenarios: []api.ScenarioInfo{scenario.NewByNodeScenario(ssn, pending, podgroup_info.GetTasksToAllocate(pending, ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.PartialTaskAllocation), tasks, nil)}}
	})
	emitted := map[string]bool{}
	for i := 0; i < 10; i++ {
		sn := g.Next()
		if sn == nil {
			break
		}
		key := searchScenarioKey(sn.(*scenario.ByNodeScenario))
		require.False(t, emitted[key], "peeked victim must not reappear after mutable initialization")
		emitted[key] = true
		if len(emitted) == 1 {
			require.Zero(t, mutableCalls)
		}
	}
	require.Len(t, emitted, 3)
	require.Equal(t, 1, mutableCalls)
	require.Equal(t, 1, fallbackCalls)
	require.True(t, emitted[searchTasksKey(tasks)])
	require.Equal(t, 2, frozen.Len())
}

func TestBorrowedUnitMutableRequestDisablesPeekAndReuseResets(t *testing.T) {
	for _, mutableFirst := range []bool{false, true} {
		ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1})
		victim, _ := addGeneratorTestJob(t, ssn, 1, 20, "team-victim", "node-1")
		pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
		ssn.AddScenarioGenerator("inspect", func(raw framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
			ctx := raw.(*SolveContext)
			if mutableFirst {
				require.NotNil(t, ctx.GenerateVictimsQueue())
				require.Nil(t, ctx.PeekVictim())
			} else {
				require.Same(t, victim, ctx.PeekVictim())
				require.Nil(t, ctx.PeekVictim())
				require.Same(t, victim, ctx.GenerateVictimsQueue().PopNextJob())
			}
			return &portfolioTestGenerator{name: "inspect"}
		})
		solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), nil, generatorTestVictimsQueueFactory(ssn, victim), framework.Reclaim, nil)
		for range 2 {
			solved, statement, _, _ := solver.SolveWithResult(ssn, pending)
			require.False(t, solved)
			require.Nil(t, statement)
			require.Nil(t, solver.peekVictim)
		}
	}
}

func TestBorrowedUnitCustomComplexPlanPreservesFirstMutableQueue(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	first, firstTasks := addGeneratorTestJob(t, ssn, 1, 20, "team-victim", "node-1")
	second, secondTasks := addGeneratorTestJob(t, ssn, 1, 21, "team-victim", "node-2")
	pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
	frozen := generatorTestVictimsQueue(ssn, first, second)
	reference := frozen.Clone()
	ssn.AddScenarioGenerator("complex-without-queue", func(raw framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
		ctx := raw.(*SolveContext)
		selected := podgroup_info.GetTasksToAllocate(ctx.PartialPendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.PartialTaskAllocation)
		sn := scenario.NewByNodeScenario(ssn, ctx.PartialPendingJob, selected, append(firstTasks, secondTasks...), nil)
		return &portfolioTestGenerator{name: "complex-without-queue", scenarios: []api.ScenarioInfo{sn}}
	})
	inspected := false
	ssn.AddScenarioGenerator("later-mutable", func(raw framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
		ctx := raw.(*SolveContext)
		require.Nil(t, ctx.PeekVictim())
		queue := ctx.GenerateVictimsQueue()
		require.Equal(t, 2, queue.Len(), "scoring the custom plan must not consume the first mutable stream")
		for !reference.IsEmpty() {
			require.Same(t, reference.PopNextJob(), queue.PopNextJob())
		}
		require.True(t, queue.IsEmpty())
		inspected = true
		return &portfolioTestGenerator{name: "later-mutable"}
	})
	rejected := 0
	solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), func(api.ScenarioInfo) bool { rejected++; return false }, func() *utils.JobsOrderByQueues { return frozen.Clone() }, framework.Reclaim, nil)
	solved, statement, _, _ := solver.SolveWithResult(ssn, pending)
	require.False(t, solved)
	require.Nil(t, statement)
	require.True(t, inspected)
	require.Positive(t, rejected)
	require.Zero(t, pending.GetNumActiveUsedTasks())
	require.Equal(t, pod_status.Running, firstTasks[0].Status)
	require.Equal(t, pod_status.Running, secondTasks[0].Status)
}

func TestBorrowedUnitSuccessfulSolveNeverRequestsMutableQueue(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	victim, tasks := addGeneratorTestJob(t, ssn, 1, 20, "team-victim", "node-1")
	pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
	mutableRequests := 0
	ssn.AddScenarioGenerator("unit-success", func(raw framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
		ctx := raw.(*SolveContext)
		mutable := ctx.GenerateVictimsQueue
		ctx.GenerateVictimsQueue = func() *utils.JobsOrderByQueues { mutableRequests++; return mutable() }
		return NewVictimBundleGenerator(ctx, "unit-success", true, nil)
	})
	factory := generatorTestVictimsQueueFactory(ssn, victim)
	discoveries := 0
	solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), nil, func() *utils.JobsOrderByQueues { discoveries++; return factory() }, framework.Reclaim, nil)
	solved, statement, _, _ := solver.SolveWithResult(ssn, pending)
	defer func() {
		if statement != nil {
			statement.Discard()
		}
	}()
	require.True(t, solved)
	require.NotNil(t, statement)
	require.Equal(t, 1, discoveries)
	require.Zero(t, mutableRequests, "first valid unit plan borrows the frozen queue without cloning it")
	require.Nil(t, solver.quality)
	require.Equal(t, 1, solver.rankQueue.Len())
	statement.Discard()
	statement = nil
	require.Equal(t, pod_status.Running, tasks[0].Status)
	require.Zero(t, pending.GetNumActiveUsedTasks())
}
