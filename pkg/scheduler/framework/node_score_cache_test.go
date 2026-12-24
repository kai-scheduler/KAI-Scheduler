// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
)

func TestScoreCacheInvalidatesIdleChangesForEveryPod(t *testing.T) {
	ssn := &Session{}
	require.NoError(t, ssn.InitNodeScoringPool())
	t.Cleanup(ssn.releaseNodeScoringPool)
	var calls atomic.Int32
	ssn.AddCacheableNodeOrderFn(func(task *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
		calls.Add(1)
		return node.IdleVector.Get(resource_info.MemoryIndex) + node.ReleasingVector.Get(resource_info.CPUIndex), nil
	}, nil)
	t.Cleanup(ssn.BeginNodeScoreCache())
	a := &node_info.NodeInfo{Name: "a", IdleVector: resource_info.ResourceVector{1, 1}, ReleasingVector: resource_info.ResourceVector{0}}
	b := &node_info.NodeInfo{Name: "b", IdleVector: resource_info.ResourceVector{1, 2}}
	nodes := []*node_info.NodeInfo{a, b}
	p := &pod_info.PodInfo{UID: "p"}
	q := &pod_info.PodInfo{UID: "q"}
	for _, task := range []*pod_info.PodInfo{p, q, p} {
		require.Equal(t, []*node_info.NodeInfo{b, a}, ssn.OrderedNodesByTask(nodes, task))
	}
	require.EqualValues(t, 4, calls.Load())

	changed := &pod_info.PodInfo{UID: "changed", Pod: &v1.Pod{}}
	ssn.recordNodeChange(a, changed, evict, false)
	a.IdleVector.Set(resource_info.MemoryIndex, 3)
	for _, task := range []*pod_info.PodInfo{q, p} {
		require.Equal(t, nodes, ssn.OrderedNodesByTask(nodes, task))
	}
	require.EqualValues(t, 6, calls.Load())
	for i := range 100 {
		// The initial value is zero. Subsequent iterations simulate a placement or its undo.
		if i > 0 {
			ssn.recordNodeChange(a, changed, pipeline, i%2 == 0)
		}
		a.ReleasingVector.Set(resource_info.CPUIndex, float64(-i))
		ssn.OrderedNodesByTask(nodes, p)
	}
	require.EqualValues(t, 105, calls.Load())
	require.Len(t, ssn.nodeScoreCache.nodes, 2)
	require.Len(t, ssn.nodeScoreCache.pods, 2)
	require.Len(t, ssn.nodeScoreCache.pods[p.UID].scores, 2)
}

func TestScoreCacheRetriesErrorsAndBypassesDynamicState(t *testing.T) {
	ssn := &Session{}
	require.NoError(t, ssn.InitNodeScoringPool())
	t.Cleanup(ssn.releaseNodeScoringPool)
	first, failPreOrder, dynamic := true, false, false
	var calls atomic.Int32
	var preOrders int
	ssn.AddNodePreOrderFn(func(*pod_info.PodInfo, []*node_info.NodeInfo) error {
		preOrders++
		if failPreOrder {
			return errors.New("pre-order unavailable")
		}
		return nil
	})
	ssn.AddCacheableNodeOrderFn(func(_ *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
		calls.Add(1)
		if node.Name == "a" {
			if first {
				return 0, errors.New("score unavailable")
			}
			if dynamic || failPreOrder {
				return -1, nil
			}
		}
		return 0, nil
	}, func(*pod_info.PodInfo) (any, bool) { return nil, !dynamic })
	t.Cleanup(ssn.BeginNodeScoreCache())
	a, b := &node_info.NodeInfo{Name: "a"}, &node_info.NodeInfo{Name: "b"}
	nodes := []*node_info.NodeInfo{b, a}
	task := &pod_info.PodInfo{UID: "p"}
	require.Equal(t, []*node_info.NodeInfo{b}, ssn.OrderedNodesByTask(nodes, task))
	first = false
	require.Equal(t, []*node_info.NodeInfo{a, b}, ssn.OrderedNodesByTask(nodes, task))
	require.EqualValues(t, 3, calls.Load())
	failPreOrder = true
	require.Equal(t, nodes, ssn.OrderedNodesByTask(nodes, task))
	failPreOrder, dynamic = false, true
	require.Equal(t, nodes, ssn.OrderedNodesByTask(nodes, task))
	dynamic = false
	require.Equal(t, []*node_info.NodeInfo{a, b}, ssn.OrderedNodesByTask(nodes, task))
	require.EqualValues(t, 7, calls.Load())
	require.Equal(t, 5, preOrders)
}

func TestScoreCacheRequiresEveryScorerToOptIn(t *testing.T) {
	ssn := &Session{}
	var calls int
	score := func(*pod_info.PodInfo, *node_info.NodeInfo) (float64, error) {
		calls++
		return 1, nil
	}
	ssn.AddCacheableNodeOrderFn(score, nil)
	ssn.AddNodeOrderFn(score)
	t.Cleanup(ssn.BeginNodeScoreCache())
	nodes := []*node_info.NodeInfo{{Name: "a"}}
	for range 2 {
		ssn.OrderedNodesByTask(nodes, &pod_info.PodInfo{UID: "p"})
	}
	require.Equal(t, 4, calls)
}
