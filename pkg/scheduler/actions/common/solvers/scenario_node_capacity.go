// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

// victimBatch corresponds to one call into the accumulator's addNextPotentialVictims:
// for a non-elastic gang job that's all its tasks at once; for an elastic job that's
// the slice the accumulator chose to peel off on that pop. Treating batches as atomic
// matches what the OLD per-node iteration did via VictimsTasksFromNodes (which returned
// tasks from each victim-job-representative grouped under one node).
type victimBatch struct {
	representative *podgroup_info.PodGroupInfo
	tasks          []*pod_info.PodInfo
}

func canHostPendingTask(capacity, minPendingTask float64) bool {
	return minPendingTask <= 0 || capacity >= minPendingTask
}

// FilterViableVictimNodes keeps nodes that can fit the smallest pending task,
// preserving the caller's node order. Only each node's local share of victims
// contributes, even when a victim batch spans multiple nodes.
func FilterViableVictimNodes(session *framework.Session, base *scenario.ByNodeScenario, nodes []string) []string {
	_, minPendingTask := pendingTaskGpuStats(base)
	if minPendingTask <= 0 {
		return nodes
	}
	batches, nodeBatches, _ := buildVictimBatches(base)
	capacities := nodeCapacities(session, batches, nodeBatches, recordedFreedByNode(base))
	viable := make([]string, 0, len(nodes))
	for _, node := range nodes {
		if canHostPendingTask(capacities[node], minPendingTask) {
			viable = append(viable, node)
		}
	}
	return viable
}

// recordedFreedByNode returns the per-node sum of GPUs that will be freed when the
// scenario's recorded victims (hints from prior successful probes) get
// evicted. The recorded set is the same across every sub-scenario, so its
// per-node contribution is a fixed input to capacity accounting.
func recordedFreedByNode(base *scenario.ByNodeScenario) map[string]float64 {
	out := map[string]float64{}
	for _, victim := range base.RecordedVictimsTasks() {
		if victim.NodeName == "" {
			continue
		}
		out[victim.NodeName] += victim.AcceptedGpuRequirement.GetGpusQuota()
	}
	return out
}

// buildVictimBatches groups the scenario's potential-victim tasks into batches (one
// per accumulator-call boundary, identified by the per-call representative
// PodGroupInfo) and indexes them by node. Batches are appended in insertion order,
// so a node's batch list reflects the outer priority queue's pop order; the second
// return value records when each node first appeared, used for tiebreaking equal-
// capacity nodes.
func buildVictimBatches(base *scenario.ByNodeScenario) (
	batches []victimBatch,
	nodeBatches map[string][]int,
	nodeFirstSeenAt map[string]int,
) {
	batches = []victimBatch{}
	nodeBatches = map[string][]int{}
	nodeFirstSeenAt = map[string]int{}
	repToBatch := map[*podgroup_info.PodGroupInfo]int{}
	seenBatchOnNode := map[string]map[int]bool{}

	for idx, victim := range base.PotentialVictimsTasks() {
		rep := base.GetVictimJobRepresentativeById(victim)
		if rep == nil {
			continue
		}
		bi, ok := repToBatch[rep]
		if !ok {
			bi = len(batches)
			repToBatch[rep] = bi
			batches = append(batches, victimBatch{representative: rep})
		}
		batches[bi].tasks = append(batches[bi].tasks, victim)
		if victim.NodeName == "" {
			continue
		}
		if _, seen := nodeFirstSeenAt[victim.NodeName]; !seen {
			nodeFirstSeenAt[victim.NodeName] = idx
		}
		if seenBatchOnNode[victim.NodeName] == nil {
			seenBatchOnNode[victim.NodeName] = map[int]bool{}
		}
		if !seenBatchOnNode[victim.NodeName][bi] {
			seenBatchOnNode[victim.NodeName][bi] = true
			nodeBatches[victim.NodeName] = append(nodeBatches[victim.NodeName], bi)
		}
	}
	return
}

// nodeCapacities computes per-node "pickable" capacity: existing idle/releasing on
// the node + GPUs freed by evicting recorded victims on it + GPUs freed by evicting
// the batch tasks that land *on this node*. Tasks of those same batches that live on
// OTHER nodes contribute capacity to *those* nodes; we count only the local share
// here so the sort heuristic stays per-node.
func nodeCapacities(
	session *framework.Session,
	batches []victimBatch, nodeBatches map[string][]int,
	recordedFreed map[string]float64,
) map[string]float64 {
	out := map[string]float64{}
	for nodeName, batchIdxs := range nodeBatches {
		c := recordedFreed[nodeName]
		if node := session.ClusterInfo.Nodes[nodeName]; node != nil {
			c += nodeIdleOrReleasingGpus(node)
		}
		for _, bi := range batchIdxs {
			for _, t := range batches[bi].tasks {
				if t.NodeName == nodeName {
					c += t.AcceptedGpuRequirement.GetGpusQuota()
				}
			}
		}
		out[nodeName] = c
	}
	return out
}

func pendingTaskGpuStats(s *scenario.ByNodeScenario) (totalDemand, minTask float64) {
	minTask = -1
	for _, t := range s.PendingTasks() {
		req := t.GpuRequirement.GetGpusQuota()
		totalDemand += req
		if minTask < 0 || req < minTask {
			minTask = req
		}
	}
	return totalDemand, minTask
}
