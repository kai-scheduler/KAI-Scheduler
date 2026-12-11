// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"fmt"
	"maps"
	"time"

	"k8s.io/apimachinery/pkg/util/sets"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
	"github.com/kai-scheduler/api/constants"
)

type GenerateVictimsQueue func() *utils.JobsOrderByQueues

type JobSolver struct {
	feasibleNodes                  []*node_info.NodeInfo
	solutionValidator              SolutionValidator
	generateVictimsQueue           GenerateVictimsQueue
	actionType                     framework.ActionType
	actionBudget                   *ActionSearchBudget
	failedScenarios                sets.Set[scenarioFingerprint]
	quality                        *qualityState
	rankQueue                      *utils.JobsOrderByQueues
	peekVictim                     func() *podgroup_info.PodGroupInfo
	preserveVictimsQueue           func()
	firstUnitVictim                common_info.PodID
	firstUnitElastic               bool
	searchAttempts, replayAttempts int
}

type solvingState struct {
	recordedVictimsJobs  []*podgroup_info.PodGroupInfo
	recordedVictimsTasks []*pod_info.PodInfo
}

func NewJobsSolver(
	feasibleNodes []*node_info.NodeInfo,
	solutionValidator SolutionValidator,
	generateVictimsQueue GenerateVictimsQueue,
	action framework.ActionType,
	actionBudget *ActionSearchBudget,
) *JobSolver {
	budget := actionBudget
	if budget == nil {
		budget = newUnlimitedActionSearchBudget(action)
	}
	return &JobSolver{
		feasibleNodes:        feasibleNodes,
		solutionValidator:    solutionValidator,
		generateVictimsQueue: generateVictimsQueue,
		actionType:           action,
		actionBudget:         budget,
	}
}

func newUnlimitedActionSearchBudget(action framework.ActionType) *ActionSearchBudget {
	now := time.Now
	return &ActionSearchBudget{
		action:   action,
		deadline: newDeadlineBudget(unlimitedRemaining, now),
	}
}

// Solve returns a caller-owned speculative statement only for a valid admission
// or same-node resize. A bounded unsuccessful search does not prove infeasibility.
func (s *JobSolver) Solve(
	ssn *framework.Session, pendingJob *podgroup_info.PodGroupInfo) (bool, *framework.Statement, []string) {
	solved, statement, victims, _ := s.SolveWithResult(ssn, pendingJob)
	return solved, statement, victims
}

// SolveWithResult preserves generator deadlines across probes. Prefix simulations
// collect hints; only the full selected batch can transfer statement ownership.
func (s *JobSolver) SolveWithResult(
	ssn *framework.Session, pendingJob *podgroup_info.PodGroupInfo,
) (solved bool, statement *framework.Statement, victims []string, result *SearchResult) {
	defer func() {
		if result != nil {
			metrics.IncScenarioSearchJobs(s.actionType, result.scenarioSearchMetricResult(), result.ReducedBudget())
		}
	}()
	tasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.SimulatedTaskAllocation)
	if len(tasks) == 0 {
		result = terminalSearchResult(SearchResultGeneratorsExhausted, false)
		result.metricResult = string(SearchResultNotAttempted)
		return false, nil, nil, result
	}
	s.searchAttempts, s.replayAttempts = 0, 0
	budget := s.actionBudget.BeginJob()
	if budget.Exhausted() {
		return false, nil, nil, terminalSearchResult(SearchResultNotAttempted, budget.ReducedBudget())
	}
	generators := generatorsForJob(ssn.ScenarioGeneratorRegistrations, pendingJob)
	if s.generateVictimsQueue == nil || len(generators) == 0 {
		return false, nil, nil, terminalSearchResult(SearchResultNoGenerator, budget.ReducedBudget())
	}
	accept := finalAllocationCheck(ssn, pendingJob, tasks)
	// Keep the initial eligible queue before simulation. Materialize ranks and
	// victim placements only when a multi-victim plan needs quality refinement;
	// unit plans retain the cheap best-first streaming path.
	generateVictimsQueue := s.generateVictimsQueue
	s.rankQueue = generateVictimsQueue()
	s.firstUnitVictim = ""
	s.firstUnitElastic = false
	s.peekVictim = nil
	s.preserveVictimsQueue = nil
	if s.rankQueue != nil {
		// Unit first-success paths only inspect the first victim. Defer copying
		// the frozen heap until search actually requests a mutable queue.
		initialQueueAvailable, peekAvailable := true, true
		var initialQueue *utils.JobsOrderByQueues
		s.preserveVictimsQueue = func() {
			peekAvailable = false
			if initialQueueAvailable && initialQueue == nil {
				initialQueue = s.rankQueue.Clone()
			}
		}
		s.peekVictim = func() *podgroup_info.PodGroupInfo {
			if !peekAvailable || s.quality != nil {
				return nil
			}
			peekAvailable = false
			job := s.rankQueue.PeekNextJob()
			if job != nil {
				if len(job.GetAllPodsMap()) == 1 {
					for uid := range job.GetAllPodsMap() {
						s.firstUnitVictim = uid
					}
				} else {
					tasks, _ := podgroup_info.GetTasksToEvict(job, ssn.SubGroupOrderFn, ssn.TaskOrderFn)
					if len(tasks) == 1 {
						s.firstUnitVictim = tasks[0].UID
						s.firstUnitElastic = true
					}
				}
			}
			return job
		}
		s.generateVictimsQueue = func() *utils.JobsOrderByQueues {
			peekAvailable = false
			if initialQueueAvailable {
				initialQueueAvailable = false
				if initialQueue != nil {
					queue := initialQueue
					initialQueue = nil
					return queue
				}
				return s.rankQueue.Clone()
			}
			return generateVictimsQueue()
		}
		defer func() {
			s.generateVictimsQueue = generateVictimsQueue
			s.peekVictim = nil
			s.preserveVictimsQueue = nil
			s.firstUnitVictim = ""
			s.firstUnitElastic = false
		}()
	}
	s.quality = nil
	s.failedScenarios = sets.New[scenarioFingerprint]()
	for _, generator := range generators {
		state := &solvingState{}
		result = s.searchGenerator(ssn, state, pendingJob, tasks, budget, generator,
			budget.BeginGenerator(generator.Name), accept)
		victims = calcVictimNames(state.recordedVictimsTasks)
		if resultSolved(result) {
			solution := result.solution
			return true, solution.statement, calcVictimNames(solution.victimsTasks), result
		}
		if shouldStopSearch(result) {
			return false, nil, victims, result
		}
	}
	return false, nil, victims, result
}

// finalAllocationCheck closes over pre-search demand and checks the original
// hierarchy, never a probe's relaxed subgroup minima. Resize checks the real pod,
// because its stand-in intentionally contributes no active-task-count progress.
func finalAllocationCheck(ssn *framework.Session, job *podgroup_info.PodGroupInfo,
	tasks []*pod_info.PodInfo) func() bool {
	if job.IsResizeStandIn() {
		for _, task := range tasks {
			if !task.IsResizeStandIn {
				continue
			}
			uid, nodeName := task.UID, task.NodeName
			return func() bool {
				original := ssn.ClusterInfo.PodGroupInfos[job.UID]
				if original == nil {
					return false
				}
				actual := original.GetAllPodsMap()[uid]
				node := ssn.ClusterInfo.Nodes[nodeName]
				return actual != nil && node != nil && actual.NodeName == nodeName &&
					pod_status.IsActiveAllocatedStatus(actual.Status) && node.IsInPlaceResizeAllocatable(actual)
			}
		}
		return func() bool { return false }
	}
	activeBefore := job.GetNumActiveUsedTasks()
	return func() bool {
		if !job.IsGangSatisfied() || job.GetNumActiveUsedTasks() <= activeBefore {
			return false
		}
		for _, selected := range tasks {
			task := job.GetAllPodsMap()[selected.UID]
			if task == nil || !pod_status.IsActiveAllocatedStatus(task.Status) || task.NodeName == "" {
				return false
			}
		}
		return true
	}
}

func (s *JobSolver) searchGenerator(ssn *framework.Session, state *solvingState,
	job *podgroup_info.PodGroupInfo, tasks []*pod_info.PodInfo, budget *jobSearchBudget,
	generator framework.ScenarioGeneratorRegistration, generatorBudget *generatorSearchBudget,
	accept func() bool) *SearchResult {
	probe := func(k int, final bool) *SearchResult {
		representative := getPartialJobRepresentative(job, tasks[:k])
		var check func() bool
		if final {
			check = accept
		}
		result := s.evaluateScenarios(ssn, state, representative, budget, generator, generatorBudget, k, check)
		if !final && resultSolved(result) {
			solution := result.solution
			state.recordedVictimsTasks = solution.victimsTasks
			state.recordedVictimsJobs = solution.victimJobs
			solution.statement.Discard()
			// The discarded probe is a search hint, never caller-owned live state.
			solution.statement = nil
		}
		return result
	}
	direct := probe(len(tasks), true)
	if resultSolved(direct) || shouldStopSearch(direct) || len(tasks) == 1 {
		return direct
	}
	// Prefix simulations are a recovery strategy for contexts whose full search
	// needs recorded-victim hints, rather than a prerequisite to every solve.
	if len(tasks) > 1 {
		_, stopped := searchMaxSolvableK(len(tasks), func(k int) *SearchResult { return probe(k, false) })
		if shouldStopSearch(stopped) {
			return stopped
		}
	}
	// A failed heuristic prefix cannot establish failure of a larger batch.
	return probe(len(tasks), true)
}

func generatorsForJob(
	registrations []framework.ScenarioGeneratorRegistration, pendingJob *podgroup_info.PodGroupInfo,
) []framework.ScenarioGeneratorRegistration {
	if len(registrations) != 2 ||
		registrations[0].Name != constants.GeneratorNodeLocalGreedy ||
		registrations[1].Name != constants.GeneratorMultiNodeGang ||
		len(pendingJob.GetAllPodsMap()) <= 1 {
		return registrations
	}

	return []framework.ScenarioGeneratorRegistration{registrations[1], registrations[0]}
}

func searchMaxSolvableK(n int, probe func(k int) *SearchResult) (int, *SearchResult) {
	if n <= 1 {
		return 0, nil
	}

	lo := 0
	var hi int
	var lastUnsolvedResult *SearchResult
	k := 1
	for k < n {
		result := probe(k)
		if shouldStopSearch(result) {
			return 0, result
		}
		if !resultSolved(result) {
			lastUnsolvedResult = result
			hi = k
			break
		}
		lo = k
		k *= 2
		if k >= n {
			return lo, lastUnsolvedResult
		}
	}

	for hi-lo > 1 {
		mid := (lo + hi) / 2
		result := probe(mid)
		if shouldStopSearch(result) {
			return 0, result
		}
		if resultSolved(result) {
			lo = mid
		} else {
			lastUnsolvedResult = result
			hi = mid
		}
	}
	return lo, lastUnsolvedResult
}

func (s *JobSolver) solvePartialJob(
	ssn *framework.Session, state *solvingState, partialPendingJob *podgroup_info.PodGroupInfo,
	jobBudget *jobSearchBudget, availableGenerator framework.ScenarioGeneratorRegistration,
	generatorBudget *generatorSearchBudget, probeK int,
) *SearchResult {
	return s.evaluateScenarios(ssn, state, partialPendingJob, jobBudget, availableGenerator, generatorBudget, probeK, nil)
}

func (s *JobSolver) evaluateScenarios(
	ssn *framework.Session, state *solvingState, partialPendingJob *podgroup_info.PodGroupInfo,
	jobBudget *jobSearchBudget, availableGenerator framework.ScenarioGeneratorRegistration,
	generatorBudget *generatorSearchBudget, probeK int, accept func() bool,
) *SearchResult {
	if jobBudget == nil {
		jobBudget = newUnlimitedActionSearchBudget(s.actionType).BeginJob()
	}

	feasibleNodeMap := map[string]*node_info.NodeInfo{}
	for _, node := range s.feasibleNodes {
		feasibleNodeMap[node.Name] = node
	}
	for _, task := range state.recordedVictimsTasks {
		node := ssn.ClusterInfo.Nodes[task.NodeName]
		feasibleNodeMap[task.NodeName] = node
	}

	solveCtx := &SolveContext{
		Session:              ssn,
		ActionType:           s.actionType,
		PartialPendingJob:    partialPendingJob,
		RecordedVictimsJobs:  state.recordedVictimsJobs,
		RecordedVictimsTasks: state.recordedVictimsTasks,
		GenerateVictimsQueue: s.generateVictimsQueue,
		PeekVictim:           s.peekVictim,
		FeasibleNodes:        feasibleNodeMap,
		ProbeK:               probeK,
		HintProbe:            accept == nil,
		SearchStopped:        func() bool { return jobBudget.Exhausted() || (generatorBudget != nil && generatorBudget.Exhausted()) },
	}
	refinementNodes := feasibleNodeMap
	refinementFrozen := false
	portfolio := newSingleGeneratorScenarioPortfolio(solveCtx, jobBudget, availableGenerator, generatorBudget)

	for {
		if jobBudget.Exhausted() {
			s.observeActionBudgetExhausted()
			return terminalSearchResult(SearchResultDeadlineExhausted, jobBudget.ReducedBudget())
		}
		scenarioToSolve := portfolio.Next()
		if scenarioToSolve == nil {
			break
		}
		if s.actionType == framework.Preempt || s.actionType == framework.Reclaim {
			addVictimsLeftStale(ssn, scenarioToSolve)
		}
		generatorName := portfolio.CurrentGeneratorName()

		var fingerprint scenarioFingerprint
		if len(s.failedScenarios) != 0 {
			fingerprint = fingerprintSearchScenario(scenarioToSolve, refinementNodes)
			if s.failedScenarios.Has(fingerprint) {
				metrics.IncScenarioSearchScenario(s.actionType, generatorName, scenarioStateDuplicate)
				portfolio.ObserveCurrentAttempt(scenarioStateDuplicate)
				continue
			}
		}

		var provisional *qualityState
		if accept != nil && s.quality == nil && s.rankQueue != nil {
			if s.firstUnitScenario(scenarioToSolve) {
				if s.firstUnitElastic {
					// Snapshot actual effects without enumerating every residual
					// elastic batch. Only a proven minimum score may bypass capture.
					provisional = captureLayeredQualityState(ssn, partialPendingJob, nil,
						[]utils.VictimBatch{{TaskUIDs: []common_info.PodID{s.firstUnitVictim}}})
				}
			} else if !s.captureSolutionQuality(ssn, partialPendingJob, jobBudget) {
				return terminalSearchResult(SearchResultDeadlineExhausted, jobBudget.ReducedBudget())
			}
		}
		if accept != nil && (s.quality != nil || provisional != nil) && !refinementFrozen {
			// Successful simulation can add victim nodes to its map. Refinement
			// needs an independent pre-simulation reference; unit success does not.
			refinementNodes = maps.Clone(feasibleNodeMap)
			refinementFrozen = true
		}
		validatorRejected := false
		validator := s.solutionValidatorWithMetrics(generatorName, &validatorRejected)
		if accept != nil {
			policy := validator
			validator = func(candidate api.ScenarioInfo) bool {
				if policy != nil && !policy(candidate) {
					return false
				}
				if accept() {
					return true
				}
				validatorRejected = true
				metrics.IncScenarioSearchScenario(s.actionType, generatorName, "validator_rejected")
				return false
			}
		}
		scenarioSolver := newByPodSolver(feasibleNodeMap, validator,
			ssn.AllowConsolidatingReclaim(),
			s.actionType)

		log.InfraLogger.V(5).Do(func() {
			log.InfraLogger.Infof("Trying to solve scenario: %s", scenarioToSolve)
		})
		s.searchAttempts++
		metrics.IncScenarioSimulatedByAction()
		metrics.IncScenarioSearchScenario(s.actionType, generatorName, "simulated")

		result := scenarioSolver.solve(ssn, scenarioToSolve)
		if result.solved && provisional != nil && !provisional.firstBatchOnly() {
			// A relocation chain or collateral effect invalidates the cheap
			// certificate. Freeze complete ranks only after restoring the trial.
			result.statement.Discard()
			clear(feasibleNodeMap)
			maps.Copy(feasibleNodeMap, refinementNodes)
			if !s.captureSolutionQuality(ssn, partialPendingJob, jobBudget) || jobBudget.Exhausted() {
				return terminalSearchResult(SearchResultDeadlineExhausted, jobBudget.ReducedBudget())
			}
			s.searchAttempts++
			metrics.IncScenarioSimulatedByAction()
			metrics.IncScenarioSearchScenario(s.actionType, generatorName, "simulated")
			result = newByPodSolver(maps.Clone(refinementNodes), validator,
				ssn.AllowConsolidatingReclaim(), s.actionType).solve(ssn, scenarioToSolve)
		}
		attemptResult := scenarioSearchResultUnsolved
		if validatorRejected {
			attemptResult = scenarioSearchResultValidatorRejected
		}
		if result.solved {
			portfolio.ObserveCurrentAttempt(string(SearchResultSolved))
			if accept != nil && s.quality != nil {
				result = s.refineSolution(ssn, scenarioToSolve, result, portfolio, refinementNodes, validator, jobBudget, generatorBudget)
			}
			if !result.solved {
				return terminalSearchResult(SearchResultGeneratorsExhausted, jobBudget.ReducedBudget())
			}
			return solvedSearchResult(result, jobBudget.ReducedBudget())
		}
		if s.failedScenarios != nil {
			// The first successful plan needs no memoization key. Failed simulations
			// restore victim state before recording the key for later alternatives.
			if len(s.failedScenarios) == 0 {
				fingerprint = fingerprintSearchScenario(scenarioToSolve, refinementNodes)
			}
			s.failedScenarios.Insert(fingerprint)
		}
		portfolio.ObserveCurrentAttempt(attemptResult)
	}

	return terminalSearchResult(portfolio.StopReason(), jobBudget.ReducedBudget())
}

func (s *JobSolver) observeActionBudgetExhausted() {
	if s.actionBudget != nil && s.actionBudget.Exhausted() {
		metrics.IncScenarioSearchActionBudgetExhausted(s.actionType)
	}
}

func (s *JobSolver) solutionValidatorWithMetrics(generator string, rejected *bool) SolutionValidator {
	if s.solutionValidator == nil {
		return nil
	}
	return func(scenario api.ScenarioInfo) bool {
		valid := s.solutionValidator(scenario)
		if !valid {
			if rejected != nil {
				*rejected = true
			}
			metrics.IncScenarioSearchScenario(s.actionType, generator, "validator_rejected")
		}
		return valid
	}
}

func shouldStopSearch(result *SearchResult) bool {
	if result == nil {
		return false
	}
	switch result.Reason() {
	case SearchResultDeadlineExhausted, SearchResultNotAttempted, SearchResultNoGenerator:
		return true
	default:
		return false
	}
}

func resultSolved(result *SearchResult) bool {
	return result != nil && result.Reason() == SearchResultSolved &&
		result.solution != nil && result.solution.solved
}

func getPartialJobRepresentative(
	job *podgroup_info.PodGroupInfo, pendingTasks []*pod_info.PodInfo) *podgroup_info.PodGroupInfo {
	representativeTasks := append(job.GetAllAllocatedPods(), pendingTasks...)
	jobRepresentative := job.CloneWithTasks(representativeTasks)

	adjustSubGroupsMinAvailable(jobRepresentative)
	adjustSubGroupsMinSubGroup(jobRepresentative.RootSubGroupSet)

	return jobRepresentative
}

// adjustSubGroupsMinAvailable adjusts the minAvailable of the subGroups of the job representative to the number of tasks in the job representative.
// This is done to ensure that the job representative has the correct minAvailable for each subGroup,
// taking into account that the representative is a PARTIAL clone of the original job.
func adjustSubGroupsMinAvailable(jobRepresentative *podgroup_info.PodGroupInfo) {
	subGroupsPodCount := map[string]int{}
	for _, pendingTask := range jobRepresentative.GetAllPodsMap() {
		if _, found := jobRepresentative.GetAllPodSets()[pendingTask.SubGroupName]; found {
			subGroupsPodCount[pendingTask.SubGroupName] += 1
		} else {
			subGroupsPodCount[podgroup_info.DefaultSubGroup] += 1
		}
	}
	for subGroupName, podCount := range subGroupsPodCount {
		subGroup, found := jobRepresentative.GetAllPodSets()[subGroupName]
		if !found {
			log.InfraLogger.V(2).Warnf("Couldn't find SubGroup with name %s for job %s",
				subGroupName, jobRepresentative.NamespacedName,
			)
			continue
		}
		minAvailable := min(subGroup.GetMinAvailable(), int32(podCount))
		subGroup.SetMinAvailable(minAvailable)
	}
}

// adjustSubGroupsMinSubGroup recursively walks the SubGroupSet tree and sets each node's
// minSubGroup to the number of direct members that have tasks in the partial clone.
// This mirrors the minAvailable adjustment done on PodSets: the clone must only require
// what it actually contains, so that gang-satisfaction checks work correctly on the partial job.
// Returns true if this node contains any tasks.
func adjustSubGroupsMinSubGroup(sgs *subgroup_info.SubGroupSet) bool {
	nonEmptyMembers := int32(0)
	for _, podSet := range sgs.GetDirectPodSets() {
		if len(podSet.GetPodInfos()) > 0 {
			nonEmptyMembers++
		}
	}
	for _, subGroupSet := range sgs.GetDirectSubgroupsSets() {
		if adjustSubGroupsMinSubGroup(subGroupSet) {
			nonEmptyMembers++
		}
	}
	if minSubGroup := sgs.GetMinSubGroup(); minSubGroup != nil {
		minSubGroup := min(*minSubGroup, nonEmptyMembers)
		sgs.SetMinSubGroup(&minSubGroup)
	}
	return nonEmptyMembers > 0
}

func calcVictimNames(victimsTasks []*pod_info.PodInfo) []string {
	var names []string
	for _, victimTask := range victimsTasks {
		names = append(names,
			fmt.Sprintf("<%s/%s>", victimTask.Namespace, victimTask.Name))
	}
	return names
}
