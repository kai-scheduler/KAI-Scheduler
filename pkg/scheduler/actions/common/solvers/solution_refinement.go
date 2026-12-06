// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"maps"
	"time"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
)

const qualityLookahead = 4

// A certificate keeps independent slices and batch partitions: accumulated
// generators can mutate their current outer state on the next request.
func copyCandidate(source *scenario.ByNodeScenario) *scenario.ByNodeScenario {
	copy := source.NewSubScenario()
	batches := map[*podgroup_info.PodGroupInfo][]*pod_info.PodInfo{}
	var order []*podgroup_info.PodGroupInfo
	for _, task := range source.PotentialVictimsTasks() {
		representative := source.GetVictimJobRepresentativeById(task)
		if _, exists := batches[representative]; !exists {
			order = append(order, representative)
		}
		batches[representative] = append(batches[representative], task)
	}
	for _, representative := range order {
		copy.AddPotentialVictimsTasksWithRepresentative(batches[representative], representative)
	}
	return copy
}

// refineSolution spends a bounded fraction of remaining search time improving a
// complex incumbent. Every trial starts after discard; the selected certificate
// is replayed through the same validation and its actual final score is checked.
func (s *JobSolver) refineSolution(ssn *framework.Session, first *scenario.ByNodeScenario,
	incumbent *solutionResult, portfolio *scenarioPortfolio, nodes map[string]*node_info.NodeInfo,
	validator SolutionValidator, budget *jobSearchBudget, generatorBudget *generatorSearchBudget) *solutionResult {
	if s.replayAttempts >= 4 {
		return incumbent
	}
	if domain, ok := portfolio.currentGenerator().(interface{ ImprovementPending() bool }); ok && !domain.ImprovementPending() {
		return incumbent
	}
	best := s.quality.Score()
	// No downstream effects can beat zero, but any nonempty direct rank vector
	// can still improve regardless of how few jobs the incumbent disrupts.
	if len(best.DirectRanks) == 0 && best.DisruptedJobs == 0 {
		return incumbent
	}
	remaining := budget.Remaining()
	if generatorBudget != nil && generatorBudget.Remaining() < remaining {
		remaining = generatorBudget.Remaining()
	}
	if remaining <= time.Millisecond {
		return incumbent
	}
	deadline := time.Now().Add(remaining / 2)
	generatorName := portfolio.CurrentGeneratorName()
	originalStop := portfolio.ctx.SearchStopped
	portfolio.ctx.SearchStopped = func() bool {
		return !time.Now().Before(deadline) || (originalStop != nil && originalStop())
	}
	defer func() { portfolio.ctx.SearchStopped = originalStop }()
	winner := copyCandidate(first)
	original := winner
	originalQuality := best
	incumbent.statement.Discard()
	for trial := 0; trial < qualityLookahead && time.Now().Before(deadline) && !budget.Exhausted(); trial++ {
		candidate := portfolio.Next()
		if candidate == nil {
			break
		}
		if domain, ok := portfolio.currentGenerator().(interface{ ImprovementPending() bool }); ok && !domain.ImprovementPending() {
			break
		}
		if s.actionType == framework.Preempt || s.actionType == framework.Reclaim {
			addVictimsLeftStale(ssn, candidate)
		}
		simulation := newByPodSolver(maps.Clone(nodes), validator, ssn.AllowConsolidatingReclaim(), s.actionType)
		s.searchAttempts++
		metrics.IncScenarioSimulatedByAction()
		metrics.IncScenarioSearchScenario(s.actionType, generatorName, "simulated")
		result := simulation.solve(ssn, candidate)
		if result.solved {
			quality := s.quality.Score()
			if quality.Compare(best) < 0 {
				best = quality
				winner = copyCandidate(candidate)
			}
			result.statement.Discard()
		}
		outcome := scenarioSearchResultUnsolved
		if result.solved {
			outcome = string(SearchResultSolved)
		}
		portfolio.ObserveCurrentAttempt(outcome)
		if len(best.DirectRanks) == 0 && best.DisruptedJobs == 0 {
			break
		}
	}
	// Finalization replays one known feasible certificate, rather than starting a
	// fresh unbounded search when the cooperative exploration allowance ends.
	plans := []struct {
		candidate *scenario.ByNodeScenario
		quality   solutionQuality
	}{{winner, best}}
	if winner != original {
		plans = append(plans, struct {
			candidate *scenario.ByNodeScenario
			quality   solutionQuality
		}{original, originalQuality})
	}
	for _, plan := range plans {
		for replay := 0; replay < 2 && s.replayAttempts < 4; replay++ {
			simulation := newByPodSolver(maps.Clone(nodes), validator, ssn.AllowConsolidatingReclaim(), s.actionType)
			s.replayAttempts++
			metrics.IncScenarioSimulatedByAction()
			metrics.IncScenarioSearchScenario(s.actionType, generatorName, "simulated")
			result := simulation.solve(ssn, plan.candidate)
			if !result.solved {
				continue
			}
			if s.quality.Score().Compare(plan.quality) <= 0 {
				return result
			}
			result.statement.Discard()
		}
	}
	return &solutionResult{}
}
