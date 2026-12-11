// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

func TestSolveWithResultReusesInitialQueueWithoutConsumingFrozenRanks(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1})
	victim, _ := addGeneratorTestJob(t, ssn, 1, 20, "team-victim", "node-1")
	pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
	factoryCalls := 0
	originalFactory := generatorTestVictimsQueueFactory(ssn, victim)
	var initial *utils.JobsOrderByQueues
	solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), nil, func() *utils.JobsOrderByQueues {
		factoryCalls++
		queue := originalFactory()
		if factoryCalls%2 == 1 {
			initial = queue
		}
		return queue
	}, framework.Reclaim, nil)
	ssn.AddScenarioGenerator("queue-clone", func(ctx framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
		generate := ctx.(*SolveContext).GenerateVictimsQueue
		first, second := generate(), generate()
		require.NotSame(t, initial, first)
		require.Same(t, victim, first.PopNextJob())
		require.Same(t, victim, second.PopNextJob())
		require.Equal(t, 1, initial.Len())
		return &portfolioTestGenerator{name: "queue-clone"}
	})
	for invocation := 1; invocation <= 2; invocation++ {
		solved, statement, _, result := solver.SolveWithResult(ssn, pending)
		require.False(t, solved)
		require.Nil(t, statement)
		require.Equal(t, SearchResultGeneratorsExhausted, result.Reason())
		require.Equal(t, invocation*2, factoryCalls)
	}
}
