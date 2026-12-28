// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
)

func TestSimulationNodeTracksExactReplayAndBoundsHistory(t *testing.T) {
	ssn := &Session{}
	t.Cleanup(ssn.BeginNodeScoreCache())
	n := &node_info.NodeInfo{Name: "a"}
	state := ssn.nodeScoreCache.node(n)
	a := &pod_info.PodInfo{UID: "a", Pod: &v1.Pod{}}
	b := &pod_info.PodInfo{UID: "b", Pod: &v1.Pod{}}
	ssn.recordNodeChange(n, a, evict, false)
	ssn.recordNodeChange(n, b, evict, false)
	both := state.version
	ssn.recordNodeChange(n, a, evict, true)
	ssn.recordNodeChange(n, b, evict, true)
	require.Zero(t, state.version)
	ssn.recordNodeChange(n, b, evict, false)
	ssn.recordNodeChange(n, a, evict, false)
	require.Equal(t, both, state.version)
	ssn.recordNodeChange(n, a, pipeline, false)
	require.NotEqual(t, both, state.version)
	ssn.recordNodeChange(n, a, pipeline, true)
	require.Equal(t, both, state.version)
	for i := range 1000 {
		task := &pod_info.PodInfo{UID: common_info.PodID(strconv.Itoa(i)), Pod: &v1.Pod{}}
		before := state.version
		ssn.recordNodeChange(n, task, allocate, false)
		require.NotEqual(t, before, state.version)
		ssn.recordNodeChange(n, task, allocate, true)
	}
	require.Len(t, state.changes, 63)
	require.Equal(t, both, state.version, "temporary overflow must not disable replay")
	before := state.version
	ssn.recordNodeChange(n, a, evict, true)
	require.NotEqual(t, before, state.version)
}

func TestSimulationPredicateCacheIsolation(t *testing.T) {
	ssn := &Session{}
	t.Cleanup(ssn.BeginNodeScoreCache())
	n := &node_info.NodeInfo{Name: "a"}
	p := &pod_info.PodInfo{UID: "p", Pod: &v1.Pod{}}
	q := &pod_info.PodInfo{UID: "q", Pod: &v1.Pod{}}
	calls := 0
	check := func() error {
		calls++
		if calls == 1 {
			return errors.New("transient")
		}
		return nil
	}
	require.Error(t, ssn.CachedNodePredicate("x", p, n, check))
	require.NoError(t, ssn.CachedNodePredicate("x", p, n, check))
	require.NoError(t, ssn.CachedNodePredicate("x", p.Clone(), n, check))
	require.NoError(t, ssn.CachedNodePredicate("y", p, n, check))
	ssn.SetNodeScoreCacheReadOnly(true)
	require.NoError(t, ssn.CachedNodePredicate("x", p, n, check))
	require.NoError(t, ssn.CachedNodePredicate("x", q, n, check))
	require.NoError(t, ssn.CachedNodePredicate("x", q, n, check))
	require.Equal(t, 5, calls)
	require.Len(t, ssn.nodeScoreCache.predicates, 2)
}

func TestSortedRowMergesChangedCandidatesAndRetriesFailedScores(t *testing.T) {
	ssn := &Session{}
	require.NoError(t, ssn.InitNodeScoringPool())
	t.Cleanup(ssn.releaseNodeScoringPool)
	p := &pod_info.PodInfo{UID: "p", Pod: &v1.Pod{}}
	a, b, c, d := &node_info.NodeInfo{Name: "a"}, &node_info.NodeInfo{Name: "b"}, &node_info.NodeInfo{Name: "c"}, &node_info.NodeInfo{Name: "d"}
	values := map[*node_info.NodeInfo]float64{a: 1, b: 3, c: 1, d: 2}
	ssn.AddCacheableNodeOrderFn(func(_ *pod_info.PodInfo, n *node_info.NodeInfo) (float64, error) {
		if value, ok := values[n]; ok {
			return value, nil
		}
		return 0, errors.New("retry")
	}, nil)
	t.Cleanup(ssn.BeginNodeScoreCache())
	check := func(nodes []*node_info.NodeInfo, want ...*node_info.NodeInfo) {
		t.Helper()
		got := ssn.OrderedNodesByTask(nodes, p)
		require.Equal(t, want, got)
		if len(got) > 0 {
			got[0] = nil
		}
	}
	check([]*node_info.NodeInfo{c, b, a}, b, a, c)
	check([]*node_info.NodeInfo{d, a, c}, d, a, c)
	ssn.recordNodeChange(c, p, allocate, false)
	values[c] = 2
	check([]*node_info.NodeInfo{a, d, c, b}, b, c, d, a)
	ssn.recordNodeChange(b, p, evict, false)
	delete(values, b)
	check([]*node_info.NodeInfo{a, b, c, d}, c, d, a)
	values[b] = 2
	check([]*node_info.NodeInfo{a, b, d, c}, b, c, d, a)
	ssn.SetNodeScoreCacheReadOnly(true)
	check([]*node_info.NodeInfo{c, a}, c, a)
	ssn.SetNodeScoreCacheReadOnly(false)
	check([]*node_info.NodeInfo{d, c, b, a}, b, c, d, a)
}
