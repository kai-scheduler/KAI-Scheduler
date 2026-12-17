// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
)

func TestSharedScoreRowFollowsNodeChangesAcrossJobs(t *testing.T) {
	ssn := &Session{}
	a, b, c := &node_info.NodeInfo{Name: "a"}, &node_info.NodeInfo{Name: "b"}, &node_info.NodeInfo{Name: "c"}
	p, q, r := scoreReplica("p"), scoreReplica("q"), scoreReplica("r")
	q.Job = "another-job"
	calls := map[string]int{}
	scores := map[string]float64{"a": 3, "b": 2, "c": 1}
	ssn.AddSharedNodeOrderFn(func(_ *pod_info.PodInfo, n *node_info.NodeInfo) (float64, error) {
		calls[n.Name]++
		return scores[n.Name], nil
	}, nil)
	t.Cleanup(ssn.BeginNodeScoreCache(p, q))
	require.Equal(t, []*node_info.NodeInfo{a, b}, ssn.OrderedNodesByTask([]*node_info.NodeInfo{b, a}, p))
	require.Equal(t, []*node_info.NodeInfo{a, b}, ssn.OrderedNodesByTask([]*node_info.NodeInfo{a, b}, q))
	require.Equal(t, map[string]int{"a": 1, "b": 1}, calls)

	// Existing groups can refresh in the full attempt. The next replica sees
	// both the changed score and the newly introduced candidate.
	ssn.SetNodeScoreCacheReadOnly(true)
	ssn.recordNodeChange(a, p, evict, false)
	scores["a"] = 0
	for _, task := range []*pod_info.PodInfo{q, r} {
		require.Equal(t, []*node_info.NodeInfo{b, c, a}, ssn.OrderedNodesByTask([]*node_info.NodeInfo{c, a, b}, task))
	}
	require.Equal(t, map[string]int{"a": 2, "b": 1, "c": 1}, calls)
	ssn.recordNodeChange(a, p, evict, true)
	scores["a"] = 3
	require.Equal(t, []*node_info.NodeInfo{a, b}, ssn.OrderedNodesByTask([]*node_info.NodeInfo{a, b}, r))
	require.Equal(t, map[string]int{"a": 3, "b": 1, "c": 1}, calls)
	require.Len(t, ssn.nodeScoreCache.shared, 1)
	require.Empty(t, ssn.nodeScoreCache.pods)
}

func TestSharedScoresSeparateRequestsConstraintsAndDevices(t *testing.T) {
	ssn := &Session{}
	calls := 0
	ssn.AddSharedNodeOrderFn(func(_ *pod_info.PodInfo, _ *node_info.NodeInfo) (float64, error) { calls++; return 1, nil }, nil)
	t.Cleanup(ssn.BeginNodeScoreCache())
	nodes := []*node_info.NodeInfo{{Name: "a"}, {Name: "b"}}
	p, q := scoreReplica("p"), scoreReplica("q")
	p.ResReqVector = append(p.ResReqVector, 0, 0, 0, 0, 1)
	q.ResReqVector = append(q.ResReqVector, 0, 0, 0, 0, 2)
	r := scoreReplica("r")
	r.ResReqVector = p.ResReqVector.Clone()
	r.Pod.Spec.NodeSelector = map[string]string{"zone": "west"}
	d := scoreReplica("device")
	d.ResReqVector = p.ResReqVector.Clone()
	d.HasDRAGPUClaim = true
	other := scoreReplica("other")
	other.ResReqVector = p.ResReqVector.Clone()
	other.VectorMap = resource_info.NewResourceVectorMap()
	for _, task := range []*pod_info.PodInfo{p, q, r, d, other} {
		ssn.OrderedNodesByTask(nodes, task)
		ssn.OrderedNodesByTask(nodes, task.Clone())
	}
	require.Equal(t, 10, calls)
	require.Len(t, ssn.nodeScoreCache.shared, 4)
	require.Len(t, ssn.nodeScoreCache.pods, 1)
}

func TestSharedScoresRequireEveryScorerToOptIn(t *testing.T) {
	ssn := &Session{}
	ssn.AddSharedNodeOrderFn(func(_ *pod_info.PodInfo, _ *node_info.NodeInfo) (float64, error) { return 0, nil }, nil)
	ssn.AddReplicaInvariantNodeOrderFn(func(task *pod_info.PodInfo, n *node_info.NodeInfo) (float64, error) {
		if string(task.UID) == n.Name {
			return 1, nil
		}
		return 0, nil
	}, nil)
	t.Cleanup(ssn.BeginNodeScoreCache())
	a, b := &node_info.NodeInfo{Name: "a"}, &node_info.NodeInfo{Name: "b"}
	nodes := []*node_info.NodeInfo{a, b}
	require.Equal(t, nodes, ssn.OrderedNodesByTask(nodes, scoreReplica("a")))
	require.Equal(t, []*node_info.NodeInfo{b, a}, ssn.OrderedNodesByTask(nodes, scoreReplica("b")))
	require.Nil(t, ssn.nodeScoreCache.shared)
}
