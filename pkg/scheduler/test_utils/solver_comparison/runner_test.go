// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solver_comparison_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/solver_comparison"
)

func TestBaselineUsesFrozenFactoriesAndRestoresCandidateFactories(t *testing.T) {
	ssn, pending, _, _ := reconstructionFixture(t)
	require.NotEmpty(t, ssn.ScenarioGeneratorRegistrations)
	for index := range ssn.ScenarioGeneratorRegistrations {
		ssn.ScenarioGeneratorRegistrations[index].Factory = func(framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
			panic("candidate factory invoked")
		}
	}
	ssn.OnJobSolutionStart()
	solved, statement, _, result := solver_comparison.Baseline(ssn, pending, ssn.ReclaimScenarioValidatorFn, solver_comparison.ReclaimQueue(ssn, pending, ""), nil)
	require.True(t, solved)
	require.NotNil(t, statement)
	require.EqualValues(t, "solved", result.Reason())
	statement.Discard()
	ssn.OnJobSolutionStart()
	require.PanicsWithValue(t, "candidate factory invoked", func() {
		solver_comparison.Current(ssn, pending, ssn.ReclaimScenarioValidatorFn, solver_comparison.ReclaimQueue(ssn, pending, ""), nil)
	})
}
