// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package multinodegang

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/api/constants"
)

type multiNodeGangGenerator struct {
	name    string
	builder *solvers.PodAccumulatedScenarioBuilder
	first   bool
}

func NewMultiNodeGangGenerator(ctx framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
	solveCtx, generateVictimsQueue, ok := solvers.ValidateScenarioGeneratorContext(ctx)
	if !ok {
		return nil
	}
	return newGenerator(solveCtx, constants.GeneratorMultiNodeGang, generateVictimsQueue, nil)
}

func newAssignedGenerator(ctx framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
	sc, _, ok := solvers.ValidateScenarioGeneratorContext(ctx)
	if !ok || sc.Action() != framework.Reclaim || sc.ScopedVictimsQueue == nil {
		return nil
	}
	nodes := sc.Session.AssignedNodes(sc.PartialPendingJob.Queue)
	if len(nodes) == 0 {
		return nil
	}
	return newGenerator(sc, AssignedGeneratorName, sc.ScopedVictimsQueue, nodes)
}

func newGenerator(sc *solvers.SolveContext, name string, generate solvers.GenerateVictimsQueue,
	nodes map[string]*node_info.NodeInfo) framework.ScenarioGenerator {
	queue := generate()
	if queue == nil {
		return nil
	}
	builder := solvers.NewPodAccumulatedScenarioBuilder(sc.Session, sc.PartialPendingJob,
		sc.RecordedVictimsJobs, queue, sc.FeasibleNodes, nodes)
	return &multiNodeGangGenerator{name: name, builder: builder, first: true}
}

func (g *multiNodeGangGenerator) Name() string {
	return g.name
}

func (g *multiNodeGangGenerator) Next() api.ScenarioInfo {
	var sn *scenario.ByNodeScenario
	if g.first {
		g.first = false
		sn = g.builder.GetValidScenario()
	} else {
		sn = g.builder.GetNextScenario()
	}
	if sn == nil {
		return nil
	}
	return sn
}
