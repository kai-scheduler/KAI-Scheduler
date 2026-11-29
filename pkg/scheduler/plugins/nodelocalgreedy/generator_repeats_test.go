// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package nodelocalgreedy

import (
	"fmt"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

type repeatsTestCase struct {
	name  string
	setup func(t *testing.T) (*framework.Session, []*podgroup_info.PodGroupInfo, *podgroup_info.PodGroupInfo)
}

func repeatsTestCases() []repeatsTestCase {
	return []repeatsTestCase{
		{
			name: "elastic job spread over nodes",
			setup: func(t *testing.T) (*framework.Session, []*podgroup_info.PodGroupInfo, *podgroup_info.PodGroupInfo) {
				ssn := newGeneratorTestSession(t, map[string]int{"node-1": 2, "node-2": 2, "node-3": 2})
				job, _ := addGeneratorTestJob(t, ssn, 6, 1, "team-victim", "node-1", "node-2", "node-3")
				setGeneratorTestMinAvailable(job, 2)
				pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
				return ssn, []*podgroup_info.PodGroupInfo{job}, pending
			},
		},
		{
			name: "gang over 2 nodes",
			setup: func(t *testing.T) (*framework.Session, []*podgroup_info.PodGroupInfo, *podgroup_info.PodGroupInfo) {
				ssn := newGeneratorTestSession(t, map[string]int{"node-1": 2, "node-2": 1})
				gang, _ := addGeneratorTestJob(t, ssn, 2, 1, "team-gang", "node-1", "node-2")
				setGeneratorTestMinAvailable(gang, 2)
				other, _ := addGeneratorTestJob(t, ssn, 1, 2, "team-other", "node-1")
				pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
				return ssn, []*podgroup_info.PodGroupInfo{gang, other}, pending
			},
		},
		{
			name: "core on one node and surplus elsewhere",
			setup: func(t *testing.T) (*framework.Session, []*podgroup_info.PodGroupInfo, *podgroup_info.PodGroupInfo) {
				ssn := newGeneratorTestSession(t, map[string]int{"node-1": 2, "node-2": 1, "node-3": 1})
				job, _ := addGeneratorTestJob(t, ssn, 4, 1, "team-victim", "node-1", "node-1", "node-2", "node-3")
				setGeneratorTestMinAvailable(job, 2)
				pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
				return ssn, []*podgroup_info.PodGroupInfo{job}, pending
			},
		},
		{
			name: "mixed jobs on one node",
			setup: func(t *testing.T) (*framework.Session, []*podgroup_info.PodGroupInfo, *podgroup_info.PodGroupInfo) {
				ssn := newGeneratorTestSession(t, map[string]int{"node-1": 4, "node-2": 2})
				elastic, _ := addGeneratorTestJob(t, ssn, 4, 1, "team-elastic", "node-1", "node-2")
				setGeneratorTestMinAvailable(elastic, 1)
				first, _ := addGeneratorTestJob(t, ssn, 1, 2, "team-first", "node-1")
				second, _ := addGeneratorTestJob(t, ssn, 1, 3, "team-second", "node-1")
				pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
				return ssn, []*podgroup_info.PodGroupInfo{elastic, first, second}, pending
			},
		},
	}
}

func TestNodeLocalGreedyDoesNotRepeatScenarios(t *testing.T) {
	for _, tt := range repeatsTestCases() {
		t.Run(tt.name, func(t *testing.T) {
			ssn, victimJobs, pending := tt.setup(t)
			reference := referenceScenarioKeys(t, ssn, victimJobs, pending)

			ssn, victimJobs, pending = tt.setup(t)
			generator := NewNodeLocalGreedyGenerator(&SolveContext{
				Session:              ssn,
				ActionType:           framework.Reclaim,
				PartialPendingJob:    pending,
				GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, victimJobs...),
				FeasibleNodes:        ssn.ClusterInfo.Nodes,
			})
			require.NotNil(t, generator)

			var got []string
			for next := generator.Next(); next != nil; next = generator.Next() {
				got = append(got, scenarioKey(requireByNodeScenario(t, next)))
			}

			require.Equal(t, firstOccurrences(reference), got, "same victim sets in the same order")
			require.Equal(t, firstOccurrences(got), got, "no victim set is emitted twice")
		})
	}
}

// The elastic case is where the old expansion repeated scenarios; make sure the test exercises that.
func TestReferenceExpansionRepeatsForElasticJob(t *testing.T) {
	ssn, victimJobs, pending := repeatsTestCases()[0].setup(t)
	reference := referenceScenarioKeys(t, ssn, victimJobs, pending)
	require.Greater(t, len(reference), len(firstOccurrences(reference)))
}

// referenceScenarioKeys replays the previous expansion: every node of the latest victim's whole job.
func referenceScenarioKeys(
	t *testing.T, ssn *framework.Session, victimJobs []*podgroup_info.PodGroupInfo, pending *podgroup_info.PodGroupInfo,
) []string {
	t.Helper()
	builder := solvers.NewPodAccumulatedScenarioBuilder(
		ssn, pending, nil, generatorTestVictimsQueue(ssn, victimJobs...), ssn.ClusterInfo.Nodes)

	var keys []string
	for base := builder.GetValidAccumulatedScenario(); base != nil; base = builder.GetNextAccumulatedScenario() {
		if len(base.PotentialVictimsTasks()) == 0 {
			continue
		}
		seen := map[string]struct{}{}
		for _, nodeName := range nodeNamesOfWholeJob(base.LatestPotentialVictim()) {
			victims := base.VictimsTasksFromNodes([]string{nodeName})
			if len(victims) == 0 {
				continue
			}
			key := victimUIDSetKey(victims)
			if _, found := seen[key]; found {
				continue
			}
			seen[key] = struct{}{}
			keys = append(keys, key)
		}
	}
	return keys
}

func nodeNamesOfWholeJob(job *podgroup_info.PodGroupInfo) []string {
	seen := map[string]struct{}{}
	for _, task := range job.GetAllPodsMap() {
		if task.NodeName != "" {
			seen[task.NodeName] = struct{}{}
		}
	}
	var names []string
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func scenarioKey(sn *scenario.ByNodeScenario) string {
	return victimUIDSetKey(sn.PotentialVictimsTasks())
}

func firstOccurrences(keys []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, key := range keys {
		if _, found := seen[key]; found {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	return out
}

// BenchmarkNodeLocalGreedyLargeElasticVictim drains the generator for one pending pod against a
// 1000-pod elastic job spread over 80 nodes plus a few small jobs.
func BenchmarkNodeLocalGreedyLargeElasticVictim(b *testing.B) {
	t := &testing.T{}
	nodeGPUs := map[string]int{}
	nodeNames := make([]string, 0, 80)
	for i := range 80 {
		name := fmt.Sprintf("node-%02d", i)
		nodeGPUs[name] = 14
		nodeNames = append(nodeNames, name)
	}

	scenarios := 0
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		ssn := newGeneratorTestSession(t, nodeGPUs)
		elastic, _ := addGeneratorTestJob(t, ssn, 1000, 1, "team-elastic", nodeNames...)
		setGeneratorTestMinAvailable(elastic, 1)
		victims := []*podgroup_info.PodGroupInfo{elastic}
		for j := range 5 {
			job, _ := addGeneratorTestJob(t, ssn, 2, 2000+j, fmt.Sprintf("team-small-%d", j), nodeNames[j], nodeNames[j+40])
			victims = append(victims, job)
		}
		pending := addGeneratorTestPendingJob(t, ssn, 1, 9999, "team-pending")
		generator := NewNodeLocalGreedyGenerator(&SolveContext{
			Session:              ssn,
			ActionType:           framework.Reclaim,
			PartialPendingJob:    pending,
			GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, victims...),
			FeasibleNodes:        ssn.ClusterInfo.Nodes,
		})
		b.StartTimer()

		scenarios = 0
		for next := generator.Next(); next != nil; next = generator.Next() {
			scenarios++
		}
	}
	b.ReportMetric(float64(scenarios), "scenarios/op")
}
