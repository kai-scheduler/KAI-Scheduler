// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim_test

import (
	"testing"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/integration_tests/integration_tests_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/solver_comparison"
)

func TestContractComparisonExistingReclaimFixtures(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	catalogs := []struct {
		name     string
		fixtures []integration_tests_utils.TestTopologyMetadata
	}{
		{"fairshare", getTestsMetadata()}, {"gang", getTestsGangReclaimMetadata()},
		{"departments", getTestsDepartmentsMetadata()}, {"elastic", getTestsElasticMetadata()},
		{"subgroups", getReclaimSubGroupsTestsMetadata()}, {"gpu-memory", getReclaimGpuMemoryTestsMetadata()},
		{"MIG", getMIGTestsMetadata()}, {"anti-affinity", getReclaimPodAntiAffinityTestsMetadata()},
	}
	total := solver_comparison.Stats{}
	for _, catalog := range catalogs {
		t.Run(catalog.name, func(t *testing.T) {
			stats := solver_comparison.Stats{}
			for _, fixture := range catalog.fixtures {
				t.Run(fixture.TestTopologyBasic.Name, func(t *testing.T) {
					stats.Add(solver_comparison.CompareFixture(t, fixture.TestTopologyBasic, solver_comparison.Options{}))
				})
			}
			total.Add(stats)
			t.Logf("catalog %s: %+v", catalog.name, stats)
		})
	}
	for _, catalog := range []struct {
		name     string
		fixtures []test_utils.TestTopologyBasic
	}{{"NUMA", getNumaReclaimTestsMetadata()}, {"resize", deferredResizeReclaimTopologies()}} {
		t.Run(catalog.name, func(t *testing.T) {
			stats := solver_comparison.Stats{}
			for _, fixture := range catalog.fixtures {
				t.Run(fixture.Name, func(t *testing.T) {
					stats.Add(solver_comparison.CompareFixture(t, fixture, solver_comparison.Options{}))
				})
			}
			total.Add(stats)
			t.Logf("catalog %s: %+v", catalog.name, stats)
		})
	}
	t.Logf("existing action reclaim comparison total: %+v", total)
}
