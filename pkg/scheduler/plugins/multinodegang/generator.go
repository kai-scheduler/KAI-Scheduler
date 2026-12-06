// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package multinodegang

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/api/constants"
)

// multiNodeGangGenerator retains the bounded, gang-preserving prefix stream in
// the accumulated builder. Construction remains eager to preserve the budget
// check boundary before the portfolio requests its first candidate.
type multiNodeGangGenerator struct {
	next      func() *scenario.ByNodeScenario
	builder   *solvers.PodAccumulatedScenarioBuilder
	exhausted bool
}

func NewMultiNodeGangGenerator(ctx framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
	solveCtx, generateVictimsQueue, ok := solvers.ValidateScenarioGeneratorContext(ctx)
	if !ok {
		return nil
	}
	queue := generateVictimsQueue()
	if queue == nil {
		return nil
	}
	builder := solvers.NewPodAccumulatedScenarioBuilder(
		solveCtx.Session, solveCtx.PartialPendingJob, solveCtx.RecordedVictimsJobs,
		queue, solveCtx.FeasibleNodes,
	)
	return &multiNodeGangGenerator{builder: builder, next: builder.GetValidScenario}
}

func (g *multiNodeGangGenerator) Name() string {
	return constants.GeneratorMultiNodeGang
}

func (g *multiNodeGangGenerator) Next() api.ScenarioInfo {
	if g.exhausted {
		return nil
	}
	candidate := g.next()
	g.next = g.builder.GetNextScenario
	if candidate == nil {
		g.exhausted = true
		return nil
	}
	return candidate
}
