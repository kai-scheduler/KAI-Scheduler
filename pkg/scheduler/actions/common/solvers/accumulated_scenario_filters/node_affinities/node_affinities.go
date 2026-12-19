// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package node_affinities

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/allocprobe"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

const nodeAffinitiesFilterName = "AccumulatedNodeAffinities"

type NodeAffinitiesFilter struct {
	session       *framework.Session
	feasibleNodes map[string]*node_info.NodeInfo
	victims       scenario.VictimCursor

	// Equivalent constraints share one immutable set of matching nodes. Whether
	// any of those nodes has become feasible belongs to this scenario alone.
	matchingNodes map[*framework.NodeAffinityMatches]bool
	remaining     int
}

func NewNodeAffinitiesFilter(
	sn *scenario.ByNodeScenario,
	feasibleNodeInfos map[string]*node_info.NodeInfo,
	session *framework.Session,
) *NodeAffinitiesFilter {
	allocprobe.AffinityInit.Add(1)
	if sn == nil || !preemptorHasPodsWithNodeAffinities(sn) {
		return nil
	}
	return &NodeAffinitiesFilter{session: session, feasibleNodes: feasibleNodeInfos}
}

func preemptorHasPodsWithNodeAffinities(scenario *scenario.ByNodeScenario) bool {
	for _, task := range scenario.PendingTasks() {
		if hasRequiredNodeAffinity(task) {
			return true
		}
	}
	return false
}

func (naf *NodeAffinitiesFilter) Name() string {
	return nodeAffinitiesFilterName
}

func (naf *NodeAffinitiesFilter) Filter(sn *scenario.ByNodeScenario) (bool, error) {
	allocprobe.Affinity.Add(1)
	recorded, potential, first := naf.victims.Advance(sn)
	if first {
		naf.initMatches(sn)
	}
	if naf.remaining == 0 {
		return true, nil
	}

	// Feasibility only grows as the builder appends victims. A satisfied
	// constraint needs no further checks until a different scenario arrives.
	for matches, satisfied := range naf.matchingNodes {
		if !satisfied && (matchesVictim(matches, recorded) || matchesVictim(matches, potential)) {
			naf.matchingNodes[matches] = true
			naf.remaining--
		}
	}
	return naf.remaining == 0, nil
}

func (naf *NodeAffinitiesFilter) initMatches(sn *scenario.ByNodeScenario) {
	naf.matchingNodes = make(map[*framework.NodeAffinityMatches]bool)
	naf.remaining = 0
	for _, task := range sn.PendingTasks() {
		if !hasRequiredNodeAffinity(task) {
			continue
		}
		matches := naf.session.RequiredNodeAffinityMatches(task.Pod)
		if _, seen := naf.matchingNodes[matches]; seen {
			continue
		}
		satisfied := matches.AnyFeasible(naf.feasibleNodes)
		naf.matchingNodes[matches] = satisfied
		if !satisfied {
			naf.remaining++
		}
	}
}

func matchesVictim(matches *framework.NodeAffinityMatches, tasks []*pod_info.PodInfo) bool {
	for _, task := range tasks {
		if task.NodeName != "" && matches.Has(task.NodeName) {
			return true
		}
	}
	return false
}

func hasRequiredNodeAffinity(task *pod_info.PodInfo) bool {
	if task.Pod == nil {
		return false
	}
	if task.Pod.Spec.NodeSelector != nil {
		return true
	}
	if task.Pod.Spec.Affinity == nil || task.Pod.Spec.Affinity.NodeAffinity == nil {
		return false
	}
	return task.Pod.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution != nil
}
