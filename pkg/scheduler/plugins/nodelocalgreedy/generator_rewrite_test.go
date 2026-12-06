// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package nodelocalgreedy

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/multinodegang"
)

func TestGeneratorRewritePreservesBaselineCandidateStream(t *testing.T) {
	generators := []struct {
		name                string
		baseline, candidate framework.ScenarioGeneratorFactory
	}{
		{"node-local", NewBaselineNodeLocalGreedyGenerator, NewNodeLocalGreedyGenerator},
		{"multi-node", multinodegang.NewBaselineMultiNodeGangGenerator, multinodegang.NewMultiNodeGangGenerator},
	}
	for _, generator := range generators {
		for nodes := 1; nodes <= 4; nodes++ {
			for _, elastic := range []bool{false, true} {
				for _, recorded := range []bool{false, true} {
					name := fmt.Sprintf("%s/nodes=%d/elastic=%t/recorded=%t", generator.name, nodes, elastic, recorded)
					t.Run(name, func(t *testing.T) {
						capacities := map[string]int{}
						var locations []string
						for n := 0; n < nodes; n++ {
							node := fmt.Sprintf("node-%d", n)
							capacities[node] = 4
							locations = append(locations, node)
						}
						ssn := newGeneratorTestSession(t, capacities)
						first, _ := addGeneratorTestJob(t, ssn, nodes, 1, "first", locations...)
						second, _ := addGeneratorTestJob(t, ssn, nodes, 2, "second", locations...)
						minimum := nodes
						if elastic {
							minimum = 1
						}
						setGeneratorTestMinAvailable(first, minimum)
						setGeneratorTestMinAvailable(second, minimum)
						pending := addGeneratorTestPendingJob(t, ssn, nodes, 10, "pending")
						setGeneratorTestMinAvailable(pending, nodes)
						ctx := &solvers.SolveContext{
							Session: ssn, ActionType: framework.Reclaim, PartialPendingJob: pending,
							GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, first, second),
							FeasibleNodes:        ssn.ClusterInfo.Nodes,
						}
						if recorded {
							tasks, _ := podgroup_info.GetTasksToEvict(first, ssn.SubGroupOrderFn, ssn.TaskOrderFn)
							ctx.RecordedVictimsJobs = []*podgroup_info.PodGroupInfo{first.CloneWithTasks(tasks)}
						}
						require.Equal(t, drainCandidateStream(t, generator.baseline(ctx)), drainCandidateStream(t, generator.candidate(ctx)))
					})
				}
			}
		}
	}
}

func TestRewrittenGeneratorsPreserveQueueConstructionBoundary(t *testing.T) {
	for name, factory := range map[string]framework.ScenarioGeneratorFactory{
		"node-local": NewNodeLocalGreedyGenerator,
		"multi-node": multinodegang.NewMultiNodeGangGenerator,
	} {
		for _, nilQueue := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/nil-queue=%t", name, nilQueue), func(t *testing.T) {
				ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1})
				pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "pending")
				builds := 0
				generator := factory(&solvers.SolveContext{
					Session: ssn, ActionType: framework.Reclaim, PartialPendingJob: pending,
					FeasibleNodes: ssn.ClusterInfo.Nodes,
					GenerateVictimsQueue: func() *utils.JobsOrderByQueues {
						builds++
						if nilQueue {
							return nil
						}
						return generatorTestVictimsQueue(ssn)
					},
				})
				if name == "multi-node" {
					require.Equal(t, 1, builds)
					if nilQueue {
						require.Nil(t, generator)
						return
					}
				} else {
					require.Zero(t, builds)
				}
				require.NotNil(t, generator)
				drainCandidateStream(t, generator)
				require.Equal(t, 1, builds)
				require.Nil(t, generator.Next())
				require.Equal(t, 1, builds)
			})
		}
	}
}

func drainCandidateStream(t *testing.T, generator framework.ScenarioGenerator) []string {
	t.Helper()
	require.NotNil(t, generator)
	var stream []string
	for attempt := 0; attempt < 1000; attempt++ {
		candidate := generator.Next()
		if candidate == nil {
			return stream
		}
		sn := candidate.(*scenario.ByNodeScenario)
		// Compare atomic victim representatives as well as the flattened task set.
		batches := map[*podgroup_info.PodGroupInfo]bool{}
		for _, task := range sn.PotentialVictimsTasks() {
			batches[sn.GetVictimJobRepresentativeById(task)] = true
		}
		var keys []string
		for representative := range batches {
			require.NotNil(t, representative)
			var tasks []*pod_info.PodInfo
			for _, task := range representative.GetAllPodsMap() {
				tasks = append(tasks, task)
			}
			keys = append(keys, victimUIDSetKey(tasks))
		}
		sort.Strings(keys)
		stream = append(stream, "recorded="+victimUIDSetKey(sn.RecordedVictimsTasks())+";potential="+
			victimUIDSetKey(sn.PotentialVictimsTasks())+";batches="+strings.Join(keys, "|"))
	}
	t.Fatal("candidate stream did not terminate within the fixture bound")
	return nil
}
