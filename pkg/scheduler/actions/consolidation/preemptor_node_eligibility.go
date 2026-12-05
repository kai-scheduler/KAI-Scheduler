// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package consolidation

import (
	"context"

	"k8s.io/apimachinery/pkg/util/sets"
	ksf "k8s.io/kube-scheduler/framework"
	k8sframework "k8s.io/kubernetes/pkg/scheduler/framework"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal"
)

// preemptorNodeEligibility tells which nodes could ever host a pending task of the preemptor,
// judged only by the node-level predicates that no eviction can change: node selector, required
// node affinity and taints. Moving a victim that holds none of these nodes frees nothing the
// preemptor can use.
type preemptorNodeEligibility struct {
	ssn              *framework.Session
	pendingTasks     []*pod_info.PodInfo
	nodeFilters      []k8s_internal.NodeFilter
	filtersResolved  bool
	eligibleByNode   map[string]bool
	unknownPreemptor bool
}

func newPreemptorNodeEligibility(
	ssn *framework.Session, preemptor *podgroup_info.PodGroupInfo,
) *preemptorNodeEligibility {
	eligibility := &preemptorNodeEligibility{
		ssn:            ssn,
		eligibleByNode: map[string]bool{},
	}

	seenConstraints := sets.New[common_info.SchedulingConstraintsSignature]()
	for _, task := range preemptor.GetPendingTasks() {
		if task.Pod == nil {
			eligibility.unknownPreemptor = true
			return eligibility
		}
		signature := task.GetSchedulingConstraintsSignature()
		if seenConstraints.Has(signature) {
			continue
		}
		seenConstraints.Insert(signature)
		eligibility.pendingTasks = append(eligibility.pendingTasks, task)
	}
	eligibility.unknownPreemptor = len(eligibility.pendingTasks) == 0
	return eligibility
}

func (e *preemptorNodeEligibility) holdsEligibleNode(victim *podgroup_info.PodGroupInfo) bool {
	if e.unknownPreemptor {
		return true
	}
	for _, task := range victim.GetAllPodsMap() {
		if !pod_status.IsActiveAllocatedStatus(task.Status) {
			continue
		}
		if e.isNodeEligible(task.NodeName) {
			return true
		}
	}
	return false
}

func (e *preemptorNodeEligibility) isNodeEligible(nodeName string) bool {
	if eligible, found := e.eligibleByNode[nodeName]; found {
		return eligible
	}
	eligible := e.anyPendingTaskFitsNode(nodeName)
	e.eligibleByNode[nodeName] = eligible
	return eligible
}

func (e *preemptorNodeEligibility) anyPendingTaskFitsNode(nodeName string) bool {
	nodeInfo := e.ssn.ClusterInfo.Nodes[nodeName]
	if nodeInfo == nil || nodeInfo.Node == nil {
		return true
	}
	filters := e.filters()
	if len(filters) == 0 {
		return true
	}

	k8sNodeInfo := k8sframework.NewNodeInfo()
	k8sNodeInfo.SetNode(nodeInfo.Node)
	for _, task := range e.pendingTasks {
		if passesAllFilters(filters, task, k8sNodeInfo) {
			return true
		}
	}
	return false
}

func passesAllFilters(filters []k8s_internal.NodeFilter, task *pod_info.PodInfo, nodeInfo ksf.NodeInfo) bool {
	state := k8s_internal.NewSessionState()
	for _, filter := range filters {
		status := filter.Filter(context.Background(), state, task.Pod, nodeInfo)
		if status != nil && !status.IsSuccess() {
			return false
		}
	}
	return true
}

// filters is resolved on first use, so sessions that never reach a known node need no cache.
func (e *preemptorNodeEligibility) filters() []k8s_internal.NodeFilter {
	if e.filtersResolved {
		return e.nodeFilters
	}
	e.filtersResolved = true

	if e.ssn.Cache == nil {
		return nil
	}
	plugins := e.ssn.InternalK8sPlugins()
	if plugins == nil {
		return nil
	}
	for _, plugin := range []ksf.Plugin{plugins.NodeAffinity, plugins.TaintToleration} {
		if filter, ok := plugin.(k8s_internal.NodeFilter); ok {
			e.nodeFilters = append(e.nodeFilters, filter)
		}
	}
	return e.nodeFilters
}
