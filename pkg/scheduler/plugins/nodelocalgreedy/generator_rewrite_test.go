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
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/multinodegang"
)

func TestGeneratorRewriteRetainsBaselineCoverage(t *testing.T) {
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
						baseline := drainCandidateStream(t, generator.baseline(ctx))
						candidate := drainCandidateStream(t, generator.candidate(ctx))
						for _, old := range baseline {
							require.Contains(t, candidate, old)
						}
					})
				}
			}
		}
	}
}

func TestRewrittenGeneratorsDelayQueueConstructionUntilNext(t *testing.T) {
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
				require.Zero(t, builds)
				require.NotNil(t, generator)
				drainCandidateStream(t, generator)
				expected := 2
				if nilQueue {
					expected = 1
				}
				require.Equal(t, expected, builds)
				require.Nil(t, generator.Next())
				require.Equal(t, expected, builds)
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
			keys = append(keys, baselineVictimUIDSetKey(tasks))
		}
		sort.Strings(keys)
		stream = append(stream, "recorded="+baselineVictimUIDSetKey(sn.RecordedVictimsTasks())+";potential="+
			baselineVictimUIDSetKey(sn.PotentialVictimsTasks())+";batches="+strings.Join(keys, "|"))
	}
	t.Fatal("candidate stream did not terminate within the fixture bound")
	return nil
}

// Protecting the later direct batch takes precedence over disrupting fewer jobs.
// The later gang must remain available as an atomic alternative.
func TestBundleSearchProtectsLaterBatchBeforeJobCount(t *testing.T) {
	for name, factory := range map[string]framework.ScenarioGeneratorFactory{
		"node-local": NewNodeLocalGreedyGenerator, "multi-node": multinodegang.NewMultiNodeGangGenerator,
	} {
		t.Run(name, func(t *testing.T) {
			ssn := newGeneratorTestSession(t, map[string]int{"small": 2, "large": 2})
			smallFirst, firstTasks := addGeneratorTestJob(t, ssn, 1, 3, "small-first", "small")
			smallSecond, secondTasks := addGeneratorTestJob(t, ssn, 1, 2, "small-second", "small")
			large, largeTasks := addGeneratorTestJob(t, ssn, 2, 1, "large", "large", "large")
			setGeneratorTestMinAvailable(large, 2)
			pending := addGeneratorTestPendingJob(t, ssn, 2, 10, "pending")
			setGeneratorTestMinAvailable(pending, 2)
			ctx := &solvers.SolveContext{Session: ssn, ActionType: framework.Reclaim, PartialPendingJob: pending,
				GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, smallFirst, smallSecond, large), FeasibleNodes: ssn.ClusterInfo.Nodes}
			var baseline framework.ScenarioGenerator
			if name == "node-local" {
				baseline = NewBaselineNodeLocalGreedyGenerator(ctx)
			} else {
				baseline = multinodegang.NewBaselineMultiNodeGangGenerator(ctx)
			}
			old := requireByNodeScenario(t, baseline.Next())
			oldJobs := map[interface{}]bool{}
			for _, task := range old.PotentialVictimsTasks() {
				oldJobs[task.Job] = true
			}
			require.Len(t, oldJobs, 2)
			generator := factory(ctx)
			candidate := requireByNodeScenario(t, generator.Next())
			earlierTasks := append(append([]*pod_info.PodInfo{}, firstTasks...), secondTasks...)
			require.ElementsMatch(t, podNames(earlierTasks), podNames(candidate.PotentialVictimsTasks()))
			foundLaterGang := false
			for next := generator.Next(); next != nil; next = generator.Next() {
				victims := requireByNodeScenario(t, next).PotentialVictimsTasks()
				for _, task := range victims {
					if task.Job == large.UID {
						for _, member := range largeTasks {
							require.Contains(t, victims, member, "later gang must remain atomic")
						}
						foundLaterGang = true
					}
				}
			}
			require.True(t, foundLaterGang)
		})
	}
}

func TestBundleSearchChecksBudgetBeforeBuildingQueue(t *testing.T) {
	for name, factory := range map[string]framework.ScenarioGeneratorFactory{
		"node-local": NewNodeLocalGreedyGenerator, "multi-node": multinodegang.NewMultiNodeGangGenerator,
	} {
		t.Run(name, func(t *testing.T) {
			ssn := newGeneratorTestSession(t, map[string]int{"node": 1})
			pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "pending")
			builds := 0
			generator := factory(&solvers.SolveContext{Session: ssn, ActionType: framework.Reclaim, PartialPendingJob: pending,
				SearchStopped: func() bool { return true }, FeasibleNodes: ssn.ClusterInfo.Nodes,
				GenerateVictimsQueue: func() *utils.JobsOrderByQueues { builds++; return generatorTestVictimsQueue(ssn) }})
			require.NotNil(t, generator)
			require.Nil(t, generator.Next())
			require.Zero(t, builds)
		})
	}
}

func TestBundleSearchFallsBackBeyondBoundedPool(t *testing.T) {
	for name, factory := range map[string]framework.ScenarioGeneratorFactory{
		"node-local": NewNodeLocalGreedyGenerator, "multi-node": multinodegang.NewMultiNodeGangGenerator,
	} {
		t.Run(name, func(t *testing.T) {
			const count = 65
			ssn := newGeneratorTestSession(t, map[string]int{"node": count})
			jobs := make([]*podgroup_info.PodGroupInfo, 0, count)
			for i := 0; i < count; i++ {
				job, _ := addGeneratorTestJob(t, ssn, 1, i+1, fmt.Sprintf("victim-%d", i), "node")
				jobs = append(jobs, job)
			}
			pending := addGeneratorTestPendingJob(t, ssn, count, 100, "pending")
			setGeneratorTestMinAvailable(pending, count)
			builds := 0
			generator := factory(&solvers.SolveContext{Session: ssn, ActionType: framework.Reclaim, PartialPendingJob: pending,
				FeasibleNodes: ssn.ClusterInfo.Nodes, GenerateVictimsQueue: func() *utils.JobsOrderByQueues {
					builds++
					return generatorTestVictimsQueue(ssn, jobs...)
				}})
			candidate := requireByNodeScenario(t, generator.Next())
			require.Len(t, candidate.PotentialVictimsTasks(), count)
			require.Equal(t, 2, builds, "the coverage queue must remain available beyond the improvement pool")
			require.Nil(t, generator.Next())
		})
	}
}

func TestBundleSearchPreservesElasticPeelingPrerequisites(t *testing.T) {
	for name, factory := range map[string]framework.ScenarioGeneratorFactory{
		"node-local": NewNodeLocalGreedyGenerator, "multi-node": multinodegang.NewMultiNodeGangGenerator,
	} {
		for _, size := range []int{3, 5} {
			t.Run(fmt.Sprintf("%s/size=%d", name, size), func(t *testing.T) {
				ssn := newGeneratorTestSession(t, map[string]int{"node": size})
				locations := make([]string, size)
				for i := range locations {
					locations[i] = "node"
				}
				victim, _ := addGeneratorTestJob(t, ssn, size, 1, "elastic-victim", locations...)
				setGeneratorTestMinAvailable(victim, 2)
				pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "pending")
				// Surplus batches may be selected independently, but removing the final
				// two-task core also requires every previously peeled singleton.
				core := map[common_info.PodID]bool{}
				remaining := victim
				for {
					batch, more := podgroup_info.GetTasksToEvict(remaining, ssn.SubGroupOrderFn, ssn.TaskOrderFn)
					require.NotEmpty(t, batch)
					if !more {
						for _, task := range batch {
							core[task.UID] = true
						}
						break
					}
					var rest []*pod_info.PodInfo
					for _, task := range remaining.GetAllPodsMap() {
						found := false
						for _, selected := range batch {
							if selected.UID == task.UID {
								found = true
								break
							}
						}
						if !found {
							rest = append(rest, task)
						}
					}
					remaining = remaining.CloneWithTasks(rest)
				}
				generator := factory(&solvers.SolveContext{Session: ssn, ActionType: framework.Reclaim, PartialPendingJob: pending,
					FeasibleNodes: ssn.ClusterInfo.Nodes, GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, victim)})
				sawFullVictim := false
				for next := generator.Next(); next != nil; next = generator.Next() {
					sn := requireByNodeScenario(t, next)
					tasks := sn.PotentialVictimsTasks()
					selected := map[common_info.PodID]bool{}
					for _, task := range tasks {
						selected[task.UID] = true
						if core[task.UID] {
							require.Len(t, tasks, size, "removing the final core requires every earlier surplus batch")
						}
					}
					var survivors []*pod_info.PodInfo
					for uid, task := range victim.GetAllPodsMap() {
						if !selected[uid] {
							survivors = append(survivors, task)
						}
					}
					require.True(t, len(survivors) == 0 || victim.CloneWithTasks(survivors).IsGangSatisfied(),
						"every emitted alternative must preserve the original victim gang: %v", podNames(tasks))
					if len(tasks) == size {
						sawFullVictim = true
					}
				}
				require.True(t, sawFullVictim, "dependency closure must retain the complete eviction alternative")
			})
		}
	}
}

func TestBundleSearchDefersRemainingPoolUntilUnitCandidateFails(t *testing.T) {
	for name, factory := range map[string]framework.ScenarioGeneratorFactory{
		"node-local": NewNodeLocalGreedyGenerator, "multi-node": multinodegang.NewMultiNodeGangGenerator,
	} {
		t.Run(name, func(t *testing.T) {
			ssn := newGeneratorTestSession(t, map[string]int{"first": 1, "later": 2})
			first, firstTasks := addGeneratorTestJob(t, ssn, 1, 2, "z-first", "first")
			later, _ := addGeneratorTestJob(t, ssn, 2, 1, "a-later", "later", "later")
			setGeneratorTestMinAvailable(later, 2)
			pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "pending")
			var retainedQueue *utils.JobsOrderByQueues
			generator := factory(&solvers.SolveContext{Session: ssn, ActionType: framework.Reclaim, PartialPendingJob: pending,
				FeasibleNodes: ssn.ClusterInfo.Nodes, GenerateVictimsQueue: func() *utils.JobsOrderByQueues {
					retainedQueue = generatorTestVictimsQueue(ssn, first, later)
					return retainedQueue
				}})
			candidate := requireByNodeScenario(t, generator.Next())
			require.ElementsMatch(t, podNames(firstTasks), podNames(candidate.PotentialVictimsTasks()))
			require.Equal(t, 1, retainedQueue.Len(), "later victims must remain unpeeled until another candidate is requested")
			require.NotNil(t, generator.Next())
			require.Zero(t, retainedQueue.Len(), "the next request must resume the retained victim queue")
		})
	}
}
