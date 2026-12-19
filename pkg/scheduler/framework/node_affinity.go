// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/allocprobe"

	"context"
	"crypto/sha256"
	"encoding/json"

	v1 "k8s.io/api/core/v1"
	ksf "k8s.io/kube-scheduler/framework"
	k8sframework "k8s.io/kubernetes/pkg/scheduler/framework"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal"
)

// Required node affinity depends only on node names and labels in the session
// snapshot. Simulated allocations and evictions do not change either.
type nodeAffinityCache struct {
	nodes   []ksf.NodeInfo
	index   map[string]int
	matches map[[sha256.Size]byte]*NodeAffinityMatches
}

// NodeAffinityMatches is shared read-only by scenarios with the same constraints.
type NodeAffinityMatches struct {
	// All rows share the node index. Each distinct constraint needs just
	// one boolean per node, independent of the number of requesting pods.
	index         map[string]int
	matching      []bool
	explicitMatch bool
}

func (m *NodeAffinityMatches) Has(name string) bool {
	i, found := m.index[name]
	return found && m.matching[i]
}

func (m *NodeAffinityMatches) AnyFeasible(feasible map[string]*node_info.NodeInfo) bool {
	// A specifically named node can be freed through preemption.
	if m.explicitMatch {
		return true
	}
	for name := range feasible {
		if m.Has(name) {
			return true
		}
	}
	return false
}

// RequiredNodeAffinityMatches is called by the serial scenario builders.
// Only selectors and required terms restrict eligibility, never preferred terms.
func (ssn *Session) RequiredNodeAffinityMatches(pod *v1.Pod) *NodeAffinityMatches {
	allocprobe.Lookup.Add(1)
	cache := &ssn.nodeAffinityCache
	key := nodeAffinityKey(pod)
	if matches := cache.matches[key]; matches != nil {
		allocprobe.CacheHit.Add(1)
		return matches
	}
	if cache.matches == nil {
		cache.matches = make(map[[sha256.Size]byte]*NodeAffinityMatches)
		cache.nodes = make([]ksf.NodeInfo, 0, len(ssn.ClusterInfo.Nodes))
		cache.index = make(map[string]int, len(ssn.ClusterInfo.Nodes))
		for name, node := range ssn.ClusterInfo.Nodes {
			info := k8sframework.NewNodeInfo()
			info.SetNode(node.Node)
			cache.index[name] = len(cache.nodes)
			cache.nodes = append(cache.nodes, info)
		}
	}
	allocprobe.Miss.Add(1)
	matches := cache.findMatchingNodes(pod, ssn.InternalK8sPlugins().NodeAffinity)
	cache.matches[key] = matches
	return matches
}

func (cache *nodeAffinityCache) findMatchingNodes(pod *v1.Pod, plugin ksf.Plugin) *NodeAffinityMatches {
	state := k8s_internal.NewSessionState()
	ctx := context.Background()
	result, status := plugin.(k8s_internal.NodePreFilter).PreFilter(ctx, state, pod, cache.nodes)
	if !status.IsSuccess() && !status.IsSkip() {
		return &NodeAffinityMatches{}
	}
	filter := plugin.(k8s_internal.NodeFilter)
	matches := &NodeAffinityMatches{index: cache.index, matching: make([]bool, len(cache.nodes))}
	if status.IsSkip() || result.AllNodes() {
		for i, node := range cache.nodes {
			matches.matching[i] = filter.Filter(ctx, state, pod, node).IsSuccess()
		}
		return matches
	}
	for name := range result.NodeNames {
		if i, found := cache.index[name]; found && filter.Filter(ctx, state, pod, cache.nodes[i]).IsSuccess() {
			matches.matching[i] = true
			matches.explicitMatch = true
		}
	}
	return matches
}

func nodeAffinityKey(pod *v1.Pod) [sha256.Size]byte {
	constraints := struct {
		NodeSelector map[string]string `json:"nodeSelector,omitempty"`
		Required     *v1.NodeSelector  `json:"required,omitempty"`
	}{NodeSelector: pod.Spec.NodeSelector}
	if pod.Spec.Affinity != nil && pod.Spec.Affinity.NodeAffinity != nil {
		constraints.Required = pod.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution
	}
	encoded, _ := json.Marshal(constraints)
	return sha256.Sum256(encoded)
}
