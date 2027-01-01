// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"slices"

	"k8s.io/apimachinery/pkg/util/sets"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
)

type victimMinimization struct {
	// validator is handed the whole scenario although only part of its victims is evicted, so it
	// has to judge victims by their simulated state, not by their presence in the scenario.
	validator  SolutionValidator
	shouldStop func() bool
}

// victimGroup is the part of one job a scenario evicts, with the nodes it held before eviction.
type victimGroup struct {
	tasks []*pod_info.PodInfo
	nodes sets.Set[string]
}

func groupVictimsByJob(victims []*pod_info.PodInfo) []victimGroup {
	var groups []victimGroup
	indexByJob := map[common_info.PodGroupID]int{}
	for _, task := range victims {
		index, found := indexByJob[task.Job]
		if !found {
			index = len(groups)
			indexByJob[task.Job] = index
			groups = append(groups, victimGroup{nodes: sets.New[string]()})
		}
		groups[index].tasks = append(groups[index].tasks, task)
		groups[index].nodes.Insert(task.NodeName)
	}
	return groups
}

// minimizeVictims re-simulates a solved scenario while evicting fewer jobs and keeps the smallest
// set found that still solves it. A scenario accumulates victims in queue order and carries the
// ones recorded by earlier probes, so a solved one can hold jobs it does not need; left in, they
// are evicted and moved for nothing.
//
// The result is minimal per job, not globally: none of the remaining jobs can stay in place
// without the simulation failing.
func (s *byPodSolver) minimizeVictims(
	session *framework.Session, sn *scenario.ByNodeScenario, statement *framework.Statement,
	checkpoint framework.Checkpoint, evicted []victimGroup, nodes []*node_info.NodeInfo, solved *solutionResult,
) *solutionResult {
	if len(evicted) <= 1 {
		return solved
	}

	best := solved
	// statementHoldsBest is false after a failed attempt, which leaves the statement rolled back
	// or half simulated.
	statementHoldsBest := true
	try := func(groups []victimGroup) bool {
		result := s.simulateEvicting(session, sn, statement, checkpoint, groups, nodes)
		statementHoldsBest = result != nil
		if result == nil {
			return false
		}
		evicted, best = groups, result
		return true
	}

	// The jobs holding a node the pending job landed on are the likely needed ones. Trying them
	// alone first settles the common case in one simulation.
	direct := groupsHoldingAnyNode(evicted, placedNodes(sn))
	if len(direct) > 0 && len(direct) < len(evicted) {
		try(direct)
	}

	// Later groups come later in the victims order, so they are the first to be spared.
	for i := len(evicted) - 1; i >= 0 && len(evicted) > 1; i-- {
		if s.victimMinimization.shouldStop != nil && s.victimMinimization.shouldStop() {
			break
		}
		try(slices.Delete(slices.Clone(evicted), i, i+1))
	}

	if !statementHoldsBest && !try(evicted) {
		log.InfraLogger.V(4).Infof(
			"Failed to restore the minimized solution for job <%s/%s>, dropping the scenario",
			sn.GetPreemptor().Namespace, sn.GetPreemptor().Name)
		statement.Discard()
		return &solutionResult{false, nil, nil, nil}
	}

	log.InfraLogger.V(5).Do(func() {
		log.InfraLogger.Infof("Minimized victims for job <%s/%s> from %d to %d tasks",
			sn.GetPreemptor().Namespace, sn.GetPreemptor().Name, len(solved.victimsTasks), len(best.victimsTasks))
	})
	return best
}

// simulateEvicting replaces whatever the statement holds past checkpoint with a simulation that
// evicts only groups. It returns nil when that does not solve the scenario.
func (s *byPodSolver) simulateEvicting(
	session *framework.Session, sn *scenario.ByNodeScenario, statement *framework.Statement,
	checkpoint framework.Checkpoint, groups []victimGroup, nodes []*node_info.NodeInfo,
) *solutionResult {
	if err := statement.Rollback(checkpoint); err != nil {
		log.InfraLogger.Errorf("Failed to rollback statement while minimizing victims: %v", err)
		return nil
	}

	var victims []*pod_info.PodInfo
	for _, group := range groups {
		victims = append(victims, group.tasks...)
	}

	metrics.IncScenarioSimulatedByAction()
	if err := common.EvictAllPreemptees(session, victims, sn.GetPreemptor(), statement, s.actionType); err != nil {
		return nil
	}
	simulated, solutionVictims := s.tryScenarioWithEvictedVictims(session, sn, statement, victims, nodes)
	if !simulated {
		return nil
	}
	if validator := s.victimMinimization.validator; validator != nil && !validator(sn) {
		return nil
	}

	victimsTasks := append(slices.Clone(solutionVictims.preemptedVictims), solutionVictims.pipelinedVictims...)
	return &solutionResult{true, victimsTasks, getVictimJobsFromVictimTasks(victimsTasks, sn), statement}
}

func placedNodes(sn *scenario.ByNodeScenario) sets.Set[string] {
	nodes := sets.New[string]()
	for _, task := range sn.PendingTasks() {
		if task.NodeName != "" {
			nodes.Insert(task.NodeName)
		}
	}
	return nodes
}

func groupsHoldingAnyNode(groups []victimGroup, nodes sets.Set[string]) []victimGroup {
	var holding []victimGroup
	for _, group := range groups {
		if group.nodes.HasAny(nodes.UnsortedList()...) {
			holding = append(holding, group)
		}
	}
	return holding
}
