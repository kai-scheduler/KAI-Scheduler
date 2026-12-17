// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	k8sframework "k8s.io/kubernetes/pkg/scheduler/framework"
	"k8s.io/kubernetes/pkg/scheduler/framework/plugins/nodeports"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
)

func scoreReplica(id common_info.PodID) *pod_info.PodInfo {
	return &pod_info.PodInfo{
		UID: id, Job: "pending", Pod: &v1.Pod{},
		ResourceRequestType:    pod_info.RequestTypeRegular,
		ResReqVector:           resource_info.ResourceVector{100, 200, 8, 1},
		AcceptedResourceVector: resource_info.ResourceVector{100, 200, 8, 1},
	}
}

func TestReplacedReplicaReusesScoresOnly(t *testing.T) {
	ssn := &Session{}
	a, b := scoreReplica("a"), scoreReplica("b")
	// The scheduling signature includes the host port but omits its protocol.
	// The two placements can yield different predicate answers.
	for _, p := range []*pod_info.PodInfo{a, b} {
		p.Pod.Spec.Containers = []v1.Container{{Ports: []v1.ContainerPort{{HostPort: 80, Protocol: v1.ProtocolTCP}}}}
	}
	b.Pod.Spec.Containers[0].Ports[0].Protocol = v1.ProtocolUDP
	require.Equal(t, a.GetSchedulingConstraintsSignature(), b.GetSchedulingConstraintsSignature())
	nodes := []*node_info.NodeInfo{{Name: "a"}, {Name: "b"}}
	victim := &pod_info.PodInfo{UID: "victim", Job: "other", Pod: a.Pod.DeepCopy()}
	scores, checks := 0, 0
	ssn.AddReplicaInvariantNodeOrderFn(func(_ *pod_info.PodInfo, n *node_info.NodeInfo) (float64, error) {
		scores++
		return 0, nil
	}, nil)
	t.Cleanup(ssn.BeginNodeScoreCache(a, b))
	for i, p := range []*pod_info.PodInfo{a, b} {
		ssn.recordNodeChange(nodes[0], p, pipeline, false)
		require.Equal(t, nodes, ssn.OrderedNodesByTask(nodes, victim))
		err := ssn.CachedNodePredicate("port", victim, nodes[0], func() error {
			checks++
			if !nodeports.Fits(victim.Pod, k8sframework.NewNodeInfo(p.Pod)) {
				return common_info.NewFitError("client", "default", "a", "TCP port in use")
			}
			return nil
		})
		if i == 0 {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
		ssn.recordNodeChange(nodes[0], p, pipeline, true)
		ssn.SetNodeScoreCacheReadOnly(true)
	}
	require.Equal(t, 2, scores)
	require.Equal(t, 2, checks)
}

func TestReplicaScoreRequiresMatchingPlacement(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*pod_info.PodInfo)
	}{
		{"constraints", func(p *pod_info.PodInfo) { p.Pod.Spec.NodeSelector = map[string]string{"zone": "west"} }},
		{"request", func(p *pod_info.PodInfo) { p.ResReqVector[0]++; p.AcceptedResourceVector[0]++ }},
		{"accepted", func(p *pod_info.PodInfo) { p.AcceptedResourceVector[2]-- }},
		{"different job", func(p *pod_info.PodInfo) { p.Job = "other" }},
		{"different subgroup", func(p *pod_info.PodInfo) { p.SubGroupName = "workers" }},
		{"device claim", func(p *pod_info.PodInfo) { p.HasDRAGPUClaim = true }},
		{"identity sensitive scorer", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ssn := &Session{}
			score := func(_ *pod_info.PodInfo, _ *node_info.NodeInfo) (float64, error) { return 0, nil }
			ssn.AddReplicaInvariantNodeOrderFn(score, nil)
			a, b := scoreReplica("a"), scoreReplica("b")
			if tc.change != nil {
				tc.change(b)
			} else {
				ssn.AddCacheableNodeOrderFn(score, nil)
			}
			t.Cleanup(ssn.BeginNodeScoreCache(a, b))
			n := &node_info.NodeInfo{Name: "n"}
			state := ssn.nodeScoreCache.node(n)
			ssn.recordNodeChange(n, a, pipeline, false)
			first := state.scoreVersion
			ssn.recordNodeChange(n, a, pipeline, true)
			ssn.recordNodeChange(n, b, pipeline, false)
			require.NotEqual(t, first, state.scoreVersion)
		})
	}
}

func TestReplicaScoreTracksSimultaneousPlacements(t *testing.T) {
	ssn := &Session{}
	ssn.AddReplicaInvariantNodeOrderFn(func(_ *pod_info.PodInfo, _ *node_info.NodeInfo) (float64, error) { return 0, nil }, nil)
	a, b := scoreReplica("a"), scoreReplica("b")
	t.Cleanup(ssn.BeginNodeScoreCache(a, b))
	n := &node_info.NodeInfo{Name: "n"}
	state := ssn.nodeScoreCache.node(n)
	ssn.recordNodeChange(n, a, pipeline, false)
	first := state.scoreVersion
	ssn.recordNodeChange(n, b, pipeline, false)
	require.NotEqual(t, first, state.scoreVersion)
	ssn.recordNodeChange(n, a, pipeline, true)
	require.Equal(t, first, state.scoreVersion)
	ssn.recordNodeChange(n, b, pipeline, true)
	require.Zero(t, state.scoreVersion)
	ssn.recordNodeChange(n, a, evict, false)
	evicted := state.scoreVersion
	ssn.recordNodeChange(n, a, evict, true)
	ssn.recordNodeChange(n, b, evict, false)
	require.NotEqual(t, evicted, state.scoreVersion)
}
