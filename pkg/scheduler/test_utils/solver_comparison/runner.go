// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solver_comparison

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/contractcheck"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/multinodegang"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/nodelocalgreedy"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	"github.com/kai-scheduler/api/constants"
)

// Implementation is the replaceable search seam. Policy, victim ordering,
// simulation and statement ownership remain the scheduler's retained machinery.
type Implementation func(*framework.Session, *podgroup_info.PodGroupInfo, solvers.SolutionValidator, solvers.GenerateVictimsQueue, *solvers.ActionSearchBudget) (bool, *framework.Statement, []string, *solvers.SearchResult)

type Options struct {
	Prepare   func(*framework.Session)
	Candidate Implementation
}

type Stats struct {
	Fixtures, AdmissionAttempts, ResizeAttempts, Solved, Unknown, Skipped, PendingScratchChanges int
	BaselineStopReasons, CandidateStopReasons                                                    map[string]int
}

func (s *Stats) Add(other Stats) {
	s.Fixtures += other.Fixtures
	s.AdmissionAttempts += other.AdmissionAttempts
	s.ResizeAttempts += other.ResizeAttempts
	s.Solved += other.Solved
	s.Unknown += other.Unknown
	s.Skipped += other.Skipped
	s.PendingScratchChanges += other.PendingScratchChanges
	addReasons := func(dst *map[string]int, src map[string]int) {
		if len(src) == 0 {
			return
		}
		if *dst == nil {
			*dst = map[string]int{}
		}
		for reason, count := range src {
			(*dst)[reason] += count
		}
	}
	addReasons(&s.BaselineStopReasons, other.BaselineStopReasons)
	addReasons(&s.CandidateStopReasons, other.CandidateStopReasons)
}

// UseBaselineGenerators preserves registration ordering and custom factories while
// replacing the two rewritten default factories with their frozen versions.
func UseBaselineGenerators(ssn *framework.Session) {
	registrations := append([]framework.ScenarioGeneratorRegistration(nil), ssn.ScenarioGeneratorRegistrations...)
	for index := range registrations {
		switch registrations[index].Name {
		case constants.GeneratorNodeLocalGreedy:
			registrations[index].Factory = nodelocalgreedy.NewBaselineNodeLocalGreedyGenerator
		case constants.GeneratorMultiNodeGang:
			registrations[index].Factory = multinodegang.NewBaselineMultiNodeGangGenerator
		}
	}
	ssn.ScenarioGeneratorRegistrations = registrations
}

// Baseline executes the frozen pre-rewrite orchestration and default generators.
func Baseline(ssn *framework.Session, job *podgroup_info.PodGroupInfo, validator solvers.SolutionValidator, queue solvers.GenerateVictimsQueue, budget *solvers.ActionSearchBudget) (bool, *framework.Statement, []string, *solvers.SearchResult) {
	registrations := ssn.ScenarioGeneratorRegistrations
	UseBaselineGenerators(ssn)
	defer func() { ssn.ScenarioGeneratorRegistrations = registrations }()
	return solvers.NewBaselineJobsSolver(feasibleNodes(ssn, job), validator, queue, framework.Reclaim, budget).SolveWithResult(ssn, job)
}

func Current(ssn *framework.Session, job *podgroup_info.PodGroupInfo, validator solvers.SolutionValidator, queue solvers.GenerateVictimsQueue, budget *solvers.ActionSearchBudget) (bool, *framework.Statement, []string, *solvers.SearchResult) {
	return solvers.NewJobsSolver(feasibleNodes(ssn, job), validator, queue, framework.Reclaim, budget).SolveWithResult(ssn, job)
}

func feasibleNodes(ssn *framework.Session, job *podgroup_info.PodGroupInfo) []*node_info.NodeInfo {
	nodes := make([]*node_info.NodeInfo, 0, len(ssn.ClusterInfo.Nodes))
	for _, node := range ssn.ClusterInfo.Nodes {
		nodes = append(nodes, node)
	}
	if job.IsResizeStandIn() {
		for _, task := range job.GetAllPodsMap() {
			if task.IsResizeStandIn {
				nodes = []*node_info.NodeInfo{ssn.ClusterInfo.Nodes[task.NodeName]}
				break
			}
		}
	} else {
		nodes = common.FeasibleNodesForJob(nodes, job)
	}
	return nodes
}

// CompareFixture replays the actual existing fixture from fresh serialized input
// for every baseline/candidate attempt. It does not replace its action assertions
// and never scores an already committed statement as live ownership.
func CompareFixture(t *testing.T, topology test_utils.TestTopologyBasic, options Options) Stats {
	t.Helper()
	stats := Stats{Fixtures: 1, BaselineStopReasons: map[string]int{}, CandidateStopReasons: map[string]int{}}
	defer func() { t.Logf("fixture comparison %q: %+v", topology.Name, stats) }()
	// Explicit mock expectations describe ordinary action commits. Comparison
	// solves discard instead; their independent builds retain the same config.
	if topology.Mocks != nil {
		copied := *topology.Mocks
		copied.Cache = nil
		copied.CacheRequirements = &test_utils.CacheMocking{NumberOfCacheBinds: 100000, NumberOfCacheEvictions: 100000, NumberOfPipelineActions: 100000}
		topology.Mocks = &copied
	}
	fixture, err := json.Marshal(topology)
	require.NoError(t, err)
	build := func() *framework.Session {
		var input test_utils.TestTopologyBasic
		require.NoError(t, json.Unmarshal(fixture, &input))
		for index, job := range topology.Jobs {
			if job.RootSubGroupSet != nil {
				input.Jobs[index].RootSubGroupSet = job.RootSubGroupSet.Clone()
				detachSubgroupMetadata(input.Jobs[index].RootSubGroupSet)
			}
		}

		// The fixture builder invents UUIDs for unspecified running fractional
		// devices. Freeze those otherwise arbitrary identities deterministically.
		for _, job := range input.Jobs {
			if job.RequiredGPUsPerTask == float64(int(job.RequiredGPUsPerTask)) {
				continue
			}
			count := 1
			if job.RequiredMultiFractionDevicesPerTask != nil {
				count = int(*job.RequiredMultiFractionDevicesPerTask)
			}
			for index, task := range job.Tasks {
				if task.NodeName == "" {
					continue
				}
				groups := tasks_fake.GetTestTaskGPUIndex(task)
				for len(groups) < count {
					groups = append(groups, fmt.Sprintf("comparison-device-%s-%s-%d-%d", job.Namespace, job.Name, index, len(groups)))
				}
				task.GPUGroups = groups
			}
		}
		for name, node := range topology.Nodes {
			if node.NumaTopology != nil {
				copied := input.Nodes[name]
				copied.NumaTopology = node.NumaTopology.Clone()
				input.Nodes[name] = copied
			}
		}
		ssn := test_utils.BuildSession(input, gomock.NewController(t))
		if options.Prepare != nil {
			options.Prepare(ssn)
		}
		return ssn
	}
	reference := build()
	type target struct {
		job    common_info.PodGroupID
		resize common_info.PodID
	}
	var targets []target
	var ids []string
	for uid := range reference.ClusterInfo.PodGroupInfos {
		ids = append(ids, string(uid))
	}
	sort.Strings(ids)
	for _, id := range ids {
		job := reference.ClusterInfo.PodGroupInfos[common_info.PodGroupID(id)]
		if !job.IsReadyForScheduling() || job.IsWithinPreemptionDelay(time.Now()) {
			continue
		}
		if job.GetNumPendingTasks() > 0 && reference.CanReclaimResources(job) {
			tasks := podgroup_info.GetTasksToAllocate(job, reference.SubGroupOrderFn, reference.TaskOrderFn, podgroup_info.SimulatedTaskAllocation)
			if len(tasks) > 0 {
				if _, failure := common.VictimInvariantPrePredicateFailureForTasks(reference, tasks); failure != nil {
					t.Logf("comparison skip admission job %s: victim-invariant predicate: %v", id, failure)
				} else {
					targets = append(targets, target{job: job.UID})
				}
			}
		}
		if reference.DeferredResizePreemptionEnabled() && job.RootSubGroupSet.IsMinRequirementSatisfied() {
			for _, task := range job.GetAllPodsMap() {
				node := reference.ClusterInfo.Nodes[task.NodeName]
				if node != nil && pod_info.IsDeferredResizeTask(task) && !node.IsInPlaceResizeAllocatable(task) {
					targets = append(targets, target{job: job.UID, resize: task.UID})
				}
			}
		}
	}
	if len(targets) == 0 {
		stats.Skipped++
		t.Log("comparison skip: no eligible pending admission or deferred resize at this fixture boundary")
		return stats
	}
	for _, target := range targets {
		name := string(target.job)
		if target.resize != "" {
			name += "/resize-" + string(target.resize)
		}
		t.Run(name, func(t *testing.T) {
			selected := func(ssn *framework.Session) *podgroup_info.PodGroupInfo {
				job := ssn.ClusterInfo.PodGroupInfos[target.job]
				if target.resize == "" {
					return job
				}
				task := job.GetAllPodsMap()[target.resize]
				tasks := []*pod_info.PodInfo{pod_info.NewResizeStandIn(task)}
				for _, allocated := range job.GetAllAllocatedPods() {
					if allocated.UID != task.UID {
						tasks = append(tasks, allocated)
					}
				}
				return job.CloneWithTasks(tasks)
			}
			initial := build()
			job := selected(initial)
			problem := contractcheck.ComparisonCase{Initial: Capture(initial, fixture), PendingJobUID: string(job.UID), Mode: contractcheck.Admission}
			resizeNode := ""
			if target.resize != "" {
				problem.Mode = contractcheck.Resize
				problem.ResizeTask = string(target.resize)
				resizeNode = initial.ClusterInfo.PodGroupInfos[target.job].GetAllPodsMap()[target.resize].NodeName
				stats.ResizeAttempts++
			} else {
				stats.AdmissionAttempts++
				for _, task := range podgroup_info.GetTasksToAllocate(job, initial.SubGroupOrderFn, initial.TaskOrderFn, podgroup_info.SimulatedTaskAllocation) {
					problem.RequiredTasks = append(problem.RequiredTasks, string(task.UID))
				}
				sort.Strings(problem.RequiredTasks)
			}
			queue := ReclaimQueue(initial, job, resizeNode)()
			for _, batch := range queue.Clone().DrainVictimBatches() {
				frozen := contractcheck.VictimBatch{JobUID: string(batch.JobUID)}
				for _, uid := range batch.TaskUIDs {
					frozen.TaskUIDs = append(frozen.TaskUIDs, string(uid))
				}
				problem.VictimBatches = append(problem.VictimBatches, frozen)
			}
			for !queue.IsEmpty() {
				problem.VictimOrder = append(problem.VictimOrder, string(queue.PopNextJob().UID))
			}
			runner := func(label string, implementation Implementation) contractcheck.Runner {
				return func(start contractcheck.Snapshot) (out contractcheck.Outcome, err error) {
					ssn := build()
					job := selected(ssn)
					before := Capture(ssn, fixture)
					beforeScratch := PendingScratch(ssn)
					if !reflect.DeepEqual(start, before) {

						return out, fmt.Errorf("independent fixture rebuild differs from frozen input: tasksEqual=%v", reflect.DeepEqual(start.Tasks, before.Tasks))
					}
					reconstruction, err := BeginJob(ssn, job)
					if err != nil {
						return out, err
					}
					budget, err := solvers.NewActionSearchBudget(ssn, framework.Reclaim)
					if err != nil {
						return out, err
					}
					ssn.OnJobSolutionStart()
					countsBefore := scenarioCounts(t)
					raw, statement, _, result := implementation(ssn, job, ssn.ReclaimScenarioValidatorFn, ReclaimQueue(ssn, job, resizeNode), budget)
					if statement != nil {
						defer statement.Discard()
					}
					out = contractcheck.Outcome{Solved: raw, RawAdmissionSolved: &raw, LiveStatement: statement != nil, Final: Capture(ssn, fixture)}
					if result != nil {
						out.SearchReason = fmt.Sprint(result.Reason())
					}
					if label == "baseline" {
						stats.BaselineStopReasons[out.SearchReason]++
					} else {
						stats.CandidateStopReasons[out.SearchReason]++
					}
					t.Logf("%s search reason=%s rawSolved=%v statement=%v scenarios=%v", label, out.SearchReason, raw, statement != nil, scenarioDelta(countsBefore, scenarioCounts(t)))
					if target.resize != "" {
						out.Solved = statement != nil && result != nil && result.Reason() == solvers.SearchResultSolved
						out.GrowthReady = ssn.ClusterInfo.Nodes[resizeNode].IsInPlaceResizeAllocatable(ssn.ClusterInfo.PodGroupInfos[target.job].GetAllPodsMap()[target.resize])
					}
					out.Evicted = Evictions(before, out.Final)
					if out.Solved {
						if target.resize == "" && !ssn.ClusterInfo.PodGroupInfos[target.job].IsGangSatisfied() {
							return out, fmt.Errorf("original subgroup hierarchy not satisfied")
						}
						if err := validateFinalCapacity(ssn); err != nil {
							return out, err
						}
						if err := reconstruction.ValidateFinal(ssn.ReclaimScenarioValidatorFn); err != nil {
							return out, err
						}
						out.PolicyAccepted = true
					}
					if statement != nil {
						statement.Discard()
					}
					if afterScratch := PendingScratch(ssn); !reflect.DeepEqual(beforeScratch, afterScratch) {
						stats.PendingScratchChanges++
						t.Logf("pending scratch diagnostics after discard: %s", payloadDifference(beforeScratch, afterScratch))
					}
					if !reflect.DeepEqual(before, Capture(ssn, fixture)) {

						return out, fmt.Errorf("discard/rejection leaked projected state: %s", payloadDifference(before.Payload, Capture(ssn, fixture).Payload))
					}
					return out, nil
				}
			}
			candidate := options.Candidate
			if candidate == nil {
				candidate = Current
			}
			// Each runner reconstructs and invokes policy from final observed effects;
			// no supplied ScenarioInfo or acceptance boolean is trusted by that gate.
			result, err := contractcheck.RunPaired(problem, runner("baseline", Baseline), runner("candidate", candidate), func(_ contractcheck.Snapshot, _ contractcheck.Outcome) error { return nil })
			require.NoError(t, err)
			if result.CoverageRequired {
				stats.Solved++
			} else {
				stats.Unknown++
			}
			t.Logf("comparison mode=%s solved=%v baseline=%+v candidate=%+v", problem.Mode, result.CoverageRequired, result.BaselineScore, result.CandidateScore)
		})
	}
	return stats
}

func payloadDifference(left, right []byte) string {
	var a, b any
	_ = json.Unmarshal(left, &a)
	_ = json.Unmarshal(right, &b)
	var walk func(any, any, string) string
	walk = func(a, b any, path string) string {
		if reflect.DeepEqual(a, b) {
			return ""
		}
		am, aok := a.(map[string]any)
		bm, bok := b.(map[string]any)
		if aok && bok {
			keys := make([]string, 0, len(am)+len(bm))
			seen := map[string]bool{}
			for k := range am {
				seen[k] = true
			}
			for k := range bm {
				seen[k] = true
			}
			for k := range seen {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if diff := walk(am[k], bm[k], path+"/"+k); diff != "" {
					return diff
				}
			}
		}
		return fmt.Sprintf("%s: %.200v -> %.200v", path, a, b)
	}
	return walk(a, b, "")
}
