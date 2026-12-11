// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim

import (
	"testing"

	featuregates "github.com/kai-scheduler/KAI-scheduler/pkg/common/feature_gates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/solver_comparison"
)

func TestContractComparisonExistingGPUReclaimDRAFixtures(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	featuregates.SetDynamicResourcesEnabledForTest(true)
	t.Cleanup(func() { featuregates.SetDynamicResourcesEnabledForTest(false) })
	stats := solver_comparison.Stats{}
	for _, fixture := range getReclaimGpuDRATestsMetadata() {
		t.Run(fixture.TestTopologyBasic.Name, func(t *testing.T) {
			stats.Add(solver_comparison.CompareFixture(t, fixture.TestTopologyBasic, solver_comparison.Options{Prepare: func(ssn *framework.Session) { allocate.New().Execute(ssn); consolidation.New().Execute(ssn) }}))
		})
	}
	t.Logf("catalog GPU-DRA (after allocate/consolidation): %+v", stats)
}
