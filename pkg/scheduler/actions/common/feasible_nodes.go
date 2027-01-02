// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"maps"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/scheduler_util"
)

func FeasibleNodesForJob(allNodes []*node_info.NodeInfo, job *podgroup_info.PodGroupInfo) []*node_info.NodeInfo {
	for _, task := range job.GetAllPodsMap() {
		if task.IsCPUOnlyRequest() {
			return allNodes
		}
	}
	var nodes []*node_info.NodeInfo
	for _, node := range allNodes {
		if !IsNodeUsableByJob(node, job) {
			continue
		}
		idleGPUs, _ := node.GetSumOfIdleGPUs()
		releasingGPUs, _ := node.GetSumOfReleasingGPUs()
		if idleGPUs > 0 || releasingGPUs > 0 {
			nodes = append(nodes, node)
		}
	}
	return nodes
}

// UsableNodesForJob returns the nodes that IsNodeUsableByJob admits: nodes itself when it admits
// them all, so callers must not modify the result.
func UsableNodesForJob(
	nodes map[string]*node_info.NodeInfo, job *podgroup_info.PodGroupInfo,
) map[string]*node_info.NodeInfo {
	var usable map[string]*node_info.NodeInfo
	for name, node := range nodes {
		if IsNodeUsableByJob(node, job) {
			continue
		}
		if usable == nil {
			usable = maps.Clone(nodes)
		}
		delete(usable, name)
	}
	if usable == nil {
		return nodes
	}
	return usable
}

// IsNodeUsableByJob reports whether the node condition predicate admits the node for at least
// one of the job's tasks: the node is ready, under no pressure, and not cordoned unless the
// task tolerates node.kubernetes.io/unschedulable. Otherwise the predicates plugin rejects the
// node for every task, and the proportion plugin leaves it out of the cluster's capacity.
func IsNodeUsableByJob(node *node_info.NodeInfo, job *podgroup_info.PodGroupInfo) bool {
	if scheduler_util.ValidateIsNodeReady(node.Node) {
		return true
	}
	for _, task := range job.GetAllPodsMap() {
		if usable, _, _ := scheduler_util.CheckNodeConditionPredicate(node.Node, task.Pod.Spec.Tolerations); usable {
			return true
		}
	}
	return false
}
