// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
)

func TestReadOnlyNodeScoresReuseWithoutGrowingOrOverwriting(t *testing.T) {
	ssn := &Session{}
	require.NoError(t, ssn.InitNodeScoringPool())
	t.Cleanup(ssn.releaseNodeScoringPool)
	var calls atomic.Int32
	key := 1
	ssn.AddCacheableNodeOrderFn(func(_ *pod_info.PodInfo, n *node_info.NodeInfo) (float64, error) {
		calls.Add(1)
		return n.IdleVector.Get(resource_info.CPUIndex), nil
	}, func(*pod_info.PodInfo) (any, bool) { return key, true })
	p := &pod_info.PodInfo{UID: "pending"}
	v := &pod_info.PodInfo{UID: "victim"}
	a := &node_info.NodeInfo{Name: "a", IdleVector: resource_info.ResourceVector{1}}
	b := &node_info.NodeInfo{Name: "b", IdleVector: resource_info.ResourceVector{2}}
	c := &node_info.NodeInfo{Name: "c", IdleVector: resource_info.ResourceVector{3}}
	nodes := []*node_info.NodeInfo{a, b, c}

	for range 2 {
		ssn.OrderedNodesByTask(nodes, p)
	}
	require.EqualValues(t, 6, calls.Load(), "scoring outside a solve must not reuse scores")
	calls.Store(0)
	t.Cleanup(ssn.BeginNodeScoreCache())
	ssn.OrderedNodesByTask(nodes[:1], v)
	require.EqualValues(t, 1, calls.Load(), "a single candidate still runs the scorer")
	require.Empty(t, ssn.nodeScoreCache.pods)
	ssn.OrderedNodesByTask(nodes[:2], p)
	calls.Store(0)

	ssn.SetNodeScoreCacheReadOnly(true)
	changed := &pod_info.PodInfo{UID: "changed", Pod: &v1.Pod{}}
	ssn.recordNodeChange(a, changed, evict, false)
	a.IdleVector.Set(resource_info.CPUIndex, 4)
	require.Equal(t, []*node_info.NodeInfo{a, c, b}, ssn.OrderedNodesByTask(nodes, p))
	require.EqualValues(t, 2, calls.Load(), "only b is reusable")
	ssn.OrderedNodesByTask(nodes, v)
	require.Len(t, ssn.nodeScoreCache.pods, 1)
	require.Len(t, ssn.nodeScoreCache.nodes, 2)
	require.Len(t, ssn.nodeScoreCache.pods[p.UID].scores, 2)

	key++
	calls.Store(0)
	ssn.OrderedNodesByTask(nodes[:2], p)
	require.EqualValues(t, 2, calls.Load(), "a changed plugin key must bypass both scores")
	key--
	ssn.recordNodeChange(a, changed, evict, true)
	a.IdleVector.Set(resource_info.CPUIndex, 1)
	ssn.SetNodeScoreCacheReadOnly(false)
	require.Equal(t, []*node_info.NodeInfo{b, a}, ssn.OrderedNodesByTask(nodes[:2], p))
	require.EqualValues(t, 2, calls.Load(), "rollback can still reuse the original scores")
}
