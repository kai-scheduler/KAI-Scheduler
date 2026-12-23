// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package nodelocalgreedy

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/api/constants"
)

func NewNodeLocalGreedyGenerator(ctx framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
	solveCtx, _, ok := solvers.ValidateScenarioGeneratorContext(ctx)
	if !ok {
		return nil
	}
	if solveCtx.HintProbe {
		return NewBaselineNodeLocalGreedyGenerator(ctx)
	}
	return solvers.NewVictimBundleGenerator(solveCtx, constants.GeneratorNodeLocalGreedy, true,
		func() framework.ScenarioGenerator { return NewBaselineNodeLocalGreedyGenerator(ctx) })
}
