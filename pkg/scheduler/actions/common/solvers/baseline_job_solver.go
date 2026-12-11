// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/sets"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
	"github.com/kai-scheduler/api/constants"
)

type BaselineJobSolver struct {
	feasibleNodes        []*node_info.NodeInfo
	solutionValidator    SolutionValidator
	generateVictimsQueue GenerateVictimsQueue
	actionType           framework.ActionType
	actionBudget         *ActionSearchBudget
	failedScenarios      sets.Set[scenarioFingerprint]
}

type baselineSolvingState struct {
	recordedVictimsJobs  []*podgroup_info.PodGroupInfo
	recordedVictimsTasks []*pod_info.PodInfo
}

func NewBaselineJobsSolver(
	feasibleNodes []*node_info.NodeInfo,
	solutionValidator SolutionValidator,
	generateVictimsQueue GenerateVictimsQueue,
	action framework.ActionType,
	actionBudget *ActionSearchBudget,
) *BaselineJobSolver {
	budget := actionBudget
	if budget == nil {
		budget = baselineNewUnlimitedActionSearchBudget(action)
	}
	return &BaselineJobSolver{
		feasibleNodes:        feasibleNodes,
		solutionValidator:    solutionValidator,
		generateVictimsQueue: generateVictimsQueue,
		actionType:           action,
		actionBudget:         budget,
	}
}

func baselineNewUnlimitedActionSearchBudget(action framework.ActionType) *ActionSearchBudget {
	now := time.Now
	return &ActionSearchBudget{
		action:   action,
		deadline: newDeadlineBudget(unlimitedRemaining, now),
	}
}

// Solve attempts to find a feasible allocation for all of pendingJob's pending tasks,
// evicting tasks from other jobs as victims when necessary. It operates with all-or-nothing
// semantics: either the full set of pending tasks is scheduled, or no allocation is produced.
//
// Returns:
//   - solved: true when every pending task was allocated and pendingJob is gang-satisfied.
//   - statement: on success, a live Statement holding the speculative allocations and victim
//     evictions; the caller is responsible for Commit or Discard. nil on failure.
//   - victimTaskNames: formatted "<namespace>/<name>" strings of the victim tasks, for logging.
//
// Session state is mutated only on success (to reflect the speculative operations in the
// returned statement) and is left unchanged on failure.
func (s *BaselineJobSolver) Solve(
	ssn *framework.Session, pendingJob *podgroup_info.PodGroupInfo) (bool, *framework.Statement, []string) {
	solved, statement, victimTaskNames, _ := s.SolveWithResult(ssn, pendingJob)
	return solved, statement, victimTaskNames
}

// SolveWithResult attempts to solve pendingJob and returns a structured search result
// describing why the scenario search stopped.
func (s *BaselineJobSolver) SolveWithResult(
	ssn *framework.Session, pendingJob *podgroup_info.PodGroupInfo,
) (solved bool, statement *framework.Statement, victimTaskNames []string, searchResult *SearchResult) {
	defer func() {
		if searchResult != nil {
			metrics.IncScenarioSearchJobs(
				s.actionType, searchResult.scenarioSearchMetricResult(), searchResult.ReducedBudget(),
			)
		}
	}()

	originalNumActiveTasks := pendingJob.GetNumActiveUsedTasks()

	tasksToAllocate := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.SimulatedTaskAllocation)
	n := len(tasksToAllocate)
	if n == 0 {
		searchResult := terminalSearchResult(SearchResultGeneratorsExhausted, false)
		searchResult.metricResult = string(SearchResultNotAttempted)
		return false, nil, nil, searchResult
	}

	jobBudget := s.actionBudget.BeginJob()
	if jobBudget.Exhausted() {
		return false, nil, nil, terminalSearchResult(SearchResultNotAttempted, false)
	}

	if s.generateVictimsQueue == nil {
		return false, nil, nil, terminalSearchResult(SearchResultNoGenerator, jobBudget.ReducedBudget())
	}
	availableGenerators := baselineGeneratorsForJob(ssn.ScenarioGeneratorRegistrations, pendingJob)
	if len(availableGenerators) == 0 {
		return false, nil, nil, terminalSearchResult(SearchResultNoGenerator, jobBudget.ReducedBudget())
	}

	s.failedScenarios = sets.New[scenarioFingerprint]()

	var lastVictimTasks []*pod_info.PodInfo
	var lastResult *SearchResult
	for _, availableGenerator := range availableGenerators {
		state := baselineSolvingState{}
		generatorBudget := jobBudget.BeginGenerator(availableGenerator.Name)
		result := s.baselineSolvePendingJobWithGenerator(
			ssn, &state, pendingJob, tasksToAllocate, jobBudget, availableGenerator, generatorBudget,
		)
		lastVictimTasks = state.recordedVictimsTasks
		lastResult = result

		if baselineResultSolved(result) {
			solution := result.solution
			numActiveTasks := pendingJob.GetNumActiveUsedTasks()
			jobSolved := pendingJob.IsGangSatisfied()
			if originalNumActiveTasks >= numActiveTasks {
				jobSolved = false
			}

			log.InfraLogger.V(4).Infof(
				"Scenario solved for %d tasks to allocate for %s. Victims: %s",
				n, pendingJob.Name, baselineVictimPrintingStruct{solution.victimsTasks})
			return jobSolved, solution.statement, baselineCalcVictimNames(solution.victimsTasks), result
		}

		if baselineShouldStopSearch(result) {
			return false, nil, baselineCalcVictimNames(lastVictimTasks), result
		}
	}

	if lastResult == nil {
		lastResult = terminalSearchResult(SearchResultGeneratorsExhausted, jobBudget.ReducedBudget())
	}
	return false, nil, baselineCalcVictimNames(lastVictimTasks), lastResult
}

func baselineGeneratorsForJob(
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

func (s *BaselineJobSolver) baselineSolvePendingJobWithGenerator(
	ssn *framework.Session,
	state *baselineSolvingState,
	pendingJob *podgroup_info.PodGroupInfo,
	tasksToAllocate []*pod_info.PodInfo,
	jobBudget *jobSearchBudget,
	availableGenerator framework.ScenarioGeneratorRegistration,
	generatorBudget *generatorSearchBudget,
) *SearchResult {
	n := len(tasksToAllocate)
	if n > 1 {
		maxSolvedK, searchResult := s.baselineSearchMaxSolvableK(
			ssn, state, pendingJob, tasksToAllocate, jobBudget, availableGenerator, generatorBudget,
		)
		if maxSolvedK == 0 {
			if searchResult == nil {
				searchResult = terminalSearchResult(SearchResultGeneratorsExhausted, jobBudget.ReducedBudget())
			}
			return searchResult
		}
	}

	result := s.baselineProbeAtK(ssn, state, pendingJob, tasksToAllocate, n, jobBudget, availableGenerator, generatorBudget)
	return result
}

// baselineSearchMaxSolvableK returns the largest k in [0, n) for which a probe at k succeeds.
// Each probe is discarded before returning, so session state is clean on return.
// Successful probes update hints in state for use by subsequent probes.
// Complexity: O(log n) probes — exponential doubling to locate a failing k (or reach n),
// then binary search between the last success and first failure.
func (s *BaselineJobSolver) baselineSearchMaxSolvableK(
	ssn *framework.Session,
	state *baselineSolvingState,
	pendingJob *podgroup_info.PodGroupInfo,
	tasksToAllocate []*pod_info.PodInfo,
	jobBudget *jobSearchBudget,
	availableGenerator framework.ScenarioGeneratorRegistration,
	generatorBudget *generatorSearchBudget,
) (int, *SearchResult) {
	n := len(tasksToAllocate)
	if n <= 1 {
		return 0, nil
	}

	return baselineSearchMaxSolvableK(n, func(k int) *SearchResult {
		return s.baselineTryProbeAndDiscard(
			ssn, state, pendingJob, tasksToAllocate, k, jobBudget, availableGenerator, generatorBudget,
		)
	})
}

func baselineSearchMaxSolvableK(n int, probe func(k int) *SearchResult) (int, *SearchResult) {
	if n <= 1 {
		return 0, nil
	}

	lo := 0
	var hi int
	var lastUnsolvedResult *SearchResult
	k := 1
	for k < n {
		result := probe(k)
		if baselineShouldStopSearch(result) {
			return 0, result
		}
		if !baselineResultSolved(result) {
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
		if baselineShouldStopSearch(result) {
			return 0, result
		}
		if baselineResultSolved(result) {
			lo = mid
		} else {
			lastUnsolvedResult = result
			hi = mid
		}
	}
	return lo, lastUnsolvedResult
}

// baselineTryProbeAndDiscard probes at k and always discards a solved statement so the session
// is left clean. On success, hints are written to state.
func (s *BaselineJobSolver) baselineTryProbeAndDiscard(
	ssn *framework.Session,
	state *baselineSolvingState,
	pendingJob *podgroup_info.PodGroupInfo,
	tasksToAllocate []*pod_info.PodInfo,
	k int,
	jobBudget *jobSearchBudget,
	availableGenerator framework.ScenarioGeneratorRegistration,
	generatorBudget *generatorSearchBudget,
) *SearchResult {
	result := s.baselineProbeAtK(ssn, state, pendingJob, tasksToAllocate, k, jobBudget, availableGenerator, generatorBudget)
	if !baselineResultSolved(result) {
		log.InfraLogger.V(5).Do(func() {
			log.InfraLogger.Infof("No solution found for %d tasks out of %d tasks to allocate for %s",
				k, len(tasksToAllocate), pendingJob.Name)
		})
		return result
	}
	solution := result.solution
	log.InfraLogger.V(5).Do(func() {
		log.InfraLogger.Infof(
			"Scenario probed for %d tasks out of %d tasks to allocate for %s. Victims: %s",
			k, len(tasksToAllocate), pendingJob.Name, baselineVictimPrintingStruct{solution.victimsTasks})
	})
	state.recordedVictimsTasks = solution.victimsTasks
	state.recordedVictimsJobs = solution.victimJobs
	if solution.statement != nil {
		solution.statement.Discard()
	}
	return result
}

func (s *BaselineJobSolver) baselineProbeAtK(
	ssn *framework.Session,
	state *baselineSolvingState,
	pendingJob *podgroup_info.PodGroupInfo,
	tasksToAllocate []*pod_info.PodInfo,
	k int,
	jobBudget *jobSearchBudget,
	availableGenerator framework.ScenarioGeneratorRegistration,
	generatorBudget *generatorSearchBudget,
) *SearchResult {
	pendingTasks := tasksToAllocate[:k]
	partialPendingJob := baselineGetPartialJobRepresentative(pendingJob, pendingTasks)
	return s.baselineSolvePartialJob(ssn, state, partialPendingJob, jobBudget, availableGenerator, generatorBudget, k)
}

func (s *BaselineJobSolver) baselineSolvePartialJob(
	ssn *framework.Session, state *baselineSolvingState, partialPendingJob *podgroup_info.PodGroupInfo,
	jobBudget *jobSearchBudget, availableGenerator framework.ScenarioGeneratorRegistration,
	generatorBudget *generatorSearchBudget, probeK int,
) *SearchResult {
	if jobBudget == nil {
		jobBudget = baselineNewUnlimitedActionSearchBudget(s.actionType).BeginJob()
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
		FeasibleNodes:        feasibleNodeMap,
		ProbeK:               probeK,
	}
	portfolio := newSingleGeneratorScenarioPortfolio(solveCtx, jobBudget, availableGenerator, generatorBudget)

	for {
		if jobBudget.Exhausted() {
			s.baselineObserveActionBudgetExhausted()
			return terminalSearchResult(SearchResultDeadlineExhausted, jobBudget.ReducedBudget())
		}
		scenarioToSolve := portfolio.Next()
		if scenarioToSolve == nil {
			break
		}
		generatorName := portfolio.CurrentGeneratorName()

		var fingerprint scenarioFingerprint
		if s.failedScenarios != nil {
			fingerprint = fingerprintScenario(scenarioToSolve)
			if s.failedScenarios.Has(fingerprint) {
				metrics.IncScenarioSearchScenario(s.actionType, generatorName, scenarioStateDuplicate)
				portfolio.ObserveCurrentAttempt(scenarioStateDuplicate)
				continue
			}
		}

		validatorRejected := false
		scenarioSolver := newByPodSolver(feasibleNodeMap, s.baselineSolutionValidatorWithMetrics(generatorName, &validatorRejected),
			ssn.AllowConsolidatingReclaim(),
			s.actionType)

		log.InfraLogger.V(5).Do(func() {
			log.InfraLogger.Infof("Trying to solve scenario: %s", scenarioToSolve)
		})
		metrics.IncScenarioSimulatedByAction()
		metrics.IncScenarioSearchScenario(s.actionType, generatorName, "simulated")

		result := scenarioSolver.solve(ssn, scenarioToSolve)
		attemptResult := scenarioSearchResultUnsolved
		if validatorRejected {
			attemptResult = scenarioSearchResultValidatorRejected
		}
		if result.solved {
			portfolio.ObserveCurrentAttempt(string(SearchResultSolved))
			return solvedSearchResult(result, jobBudget.ReducedBudget())
		}
		if s.failedScenarios != nil {
			s.failedScenarios.Insert(fingerprint)
		}
		portfolio.ObserveCurrentAttempt(attemptResult)
	}

	return terminalSearchResult(portfolio.StopReason(), jobBudget.ReducedBudget())
}

func (s *BaselineJobSolver) baselineObserveActionBudgetExhausted() {
	if s.actionBudget != nil && s.actionBudget.Exhausted() {
		metrics.IncScenarioSearchActionBudgetExhausted(s.actionType)
	}
}

func (s *BaselineJobSolver) baselineSolutionValidatorWithMetrics(generator string, rejected *bool) SolutionValidator {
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

func baselineShouldStopSearch(result *SearchResult) bool {
	switch result.Reason() {
	case SearchResultDeadlineExhausted, SearchResultNotAttempted, SearchResultNoGenerator:
		return true
	default:
		return false
	}
}

func baselineResultSolved(result *SearchResult) bool {
	return result != nil && result.Reason() == SearchResultSolved &&
		result.solution != nil && result.solution.solved
}

func baselineGetPartialJobRepresentative(
	job *podgroup_info.PodGroupInfo, pendingTasks []*pod_info.PodInfo) *podgroup_info.PodGroupInfo {
	representativeTasks := append(job.GetAllAllocatedPods(), pendingTasks...)
	jobRepresentative := job.CloneWithTasks(representativeTasks)

	baselineAdjustSubGroupsMinAvailable(jobRepresentative)
	baselineAdjustSubGroupsMinSubGroup(jobRepresentative.RootSubGroupSet)

	return jobRepresentative
}

// baselineAdjustSubGroupsMinAvailable adjusts the minAvailable of the subGroups of the job representative to the number of tasks in the job representative.
// This is done to ensure that the job representative has the correct minAvailable for each subGroup,
// taking into account that the representative is a PARTIAL clone of the original job.
func baselineAdjustSubGroupsMinAvailable(jobRepresentative *podgroup_info.PodGroupInfo) {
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

// baselineAdjustSubGroupsMinSubGroup recursively walks the SubGroupSet tree and sets each node's
// minSubGroup to the number of direct members that have tasks in the partial clone.
// This mirrors the minAvailable adjustment done on PodSets: the clone must only require
// what it actually contains, so that gang-satisfaction checks work correctly on the partial job.
// Returns true if this node contains any tasks.
func baselineAdjustSubGroupsMinSubGroup(sgs *subgroup_info.SubGroupSet) bool {
	nonEmptyMembers := int32(0)
	for _, podSet := range sgs.GetDirectPodSets() {
		if len(podSet.GetPodInfos()) > 0 {
			nonEmptyMembers++
		}
	}
	for _, subGroupSet := range sgs.GetDirectSubgroupsSets() {
		if baselineAdjustSubGroupsMinSubGroup(subGroupSet) {
			nonEmptyMembers++
		}
	}
	if minSubGroup := sgs.GetMinSubGroup(); minSubGroup != nil {
		minSubGroup := min(*minSubGroup, nonEmptyMembers)
		sgs.SetMinSubGroup(&minSubGroup)
	}
	return nonEmptyMembers > 0
}

func baselineCalcVictimNames(victimsTasks []*pod_info.PodInfo) []string {
	var names []string
	for _, victimTask := range victimsTasks {
		names = append(names,
			fmt.Sprintf("<%s/%s>", victimTask.Namespace, victimTask.Name))
	}
	return names
}

type baselineVictimPrintingStruct struct {
	victims []*pod_info.PodInfo
}

func (v baselineVictimPrintingStruct) String() string {
	if len(v.victims) == 0 {
		return ""
	}
	stringBuilder := strings.Builder{}

	stringBuilder.WriteString(v.victims[0].Namespace)
	stringBuilder.WriteString("/")
	stringBuilder.WriteString(v.victims[0].Name)

	for _, victimTask := range v.victims[1:] {
		stringBuilder.WriteString(", ")
		stringBuilder.WriteString(victimTask.Namespace)
		stringBuilder.WriteString("/")
		stringBuilder.WriteString(victimTask.Name)
	}

	return stringBuilder.String()
}
