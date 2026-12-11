// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim_test

import (
	"testing"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/integration_tests/integration_tests_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/solver_comparison"
)

func TestContractComparisonExistingIntegrationReclaimFixtures(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	catalogs := []struct {
		name     string
		fixtures []integration_tests_utils.TestTopologyMetadata
	}{
		{"basic", getReclaimTestsMetadata()}, {"fractional", getReclaimFractionalTestsMetadata()},
		{"MIG", getMIGTestsMetadata()},
	}
	options := solver_comparison.Options{Prepare: func(ssn *framework.Session) { allocate.New().Execute(ssn); consolidation.New().Execute(ssn) }}
	total := solver_comparison.Stats{}
	for _, catalog := range catalogs {
		t.Run(catalog.name, func(t *testing.T) {
			stats := solver_comparison.Stats{}
			for _, fixture := range catalog.fixtures {
				t.Run(fixture.TestTopologyBasic.Name, func(t *testing.T) { stats.Add(solver_comparison.CompareFixture(t, fixture.TestTopologyBasic, options)) })
			}
			total.Add(stats)
			t.Logf("catalog %s: %+v", catalog.name, stats)
		})
	}
	t.Logf("existing integration reclaim comparison total (after allocate/consolidation): %+v", total)
}
