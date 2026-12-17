// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
)

func TestSimulationCacheDistinguishesEqualSizeVictims(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"a": 2, "b": 2})
	require.NoError(t, ssn.InitNodeScoringPool())
	_, victims := addGeneratorTestJob(t, ssn, 2, 20, "victims", "a")
	pod := addGeneratorTestPendingJob(t, ssn, 1, 10, "pending").GetPendingTasks()[0]
	a, b := ssn.ClusterInfo.Nodes["a"], ssn.ClusterInfo.Nodes["b"]
	var aCalls, bCalls atomic.Int32
	ssn.AddCacheableNodeOrderFn(func(_ *pod_info.PodInfo, n *node_info.NodeInfo) (float64, error) {
		if n == b {
			bCalls.Add(1)
			return 1, nil
		}
		aCalls.Add(1)
		if victims[0].Status == pod_status.Releasing {
			return 2, nil
		}
		return 0, nil
	}, nil)
	t.Cleanup(ssn.BeginNodeScoreCache())
	stmt := ssn.Statement()
	defer stmt.Discard()
	var checks int
	check := func() error {
		checks++
		if victims[0].Status != pod_status.Releasing {
			return common_info.NewFitError(pod.Name, pod.Namespace, a.Name, "first victim still running")
		}
		return nil
	}
	// Both scenarios release one GPU. Replaying one can reuse the answer,
	// but moving the eviction to another pod on a must change both answers.
	for _, index := range []int{0, 0, 1, 1} {
		require.NoError(t, stmt.Evict(victims[index], "", eviction_info.EvictionMetadata{}))
		ordered := ssn.OrderedNodesByTask([]*node_info.NodeInfo{b, a}, pod)
		err := ssn.CachedNodePredicate("victim", pod, a, check)
		if index == 0 {
			require.NoError(t, err)
			require.Same(t, a, ordered[0])
		} else {
			require.Error(t, err)
			require.Same(t, b, ordered[0])
		}
		require.NoError(t, stmt.Rollback(0))
	}
	require.EqualValues(t, 2, aCalls.Load())
	require.EqualValues(t, 1, bCalls.Load())
	require.Equal(t, 2, checks)
}

func TestPredicateCacheTracksStatementsAndTheirUndo(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"a": 2, "b": 2})
	_, victims := addGeneratorTestJob(t, ssn, 1, 20, "victims", "a")
	tasks := addGeneratorTestPendingJob(t, ssn, 2, 10, "pending").GetPendingTasks()
	a, b := ssn.ClusterInfo.Nodes["a"], ssn.ClusterInfo.Nodes["b"]
	calls := map[string]int{}
	check := func() {
		for _, n := range []*node_info.NodeInfo{a, b} {
			require.NoError(t, ssn.CachedNodePredicate("local", tasks[1], n, func() error {
				calls[n.Name]++
				return nil
			}))
		}
	}
	end := ssn.BeginNodeScoreCache()
	stmt := ssn.Statement()
	check()
	check()
	require.NoError(t, stmt.Evict(victims[0], "", eviction_info.EvictionMetadata{}))
	check()
	require.NoError(t, stmt.Unevict(victims[0]))
	check()
	require.NoError(t, stmt.Allocate(tasks[0], "a"))
	check()
	stmt.Discard()
	check()
	require.NoError(t, stmt.Pipeline(tasks[0], "a", false))
	check()
	stmt.Discard()
	check()
	require.Equal(t, map[string]int{"a": 7, "b": 1}, calls)
	end()
	check()
	check()
	require.Equal(t, map[string]int{"a": 9, "b": 3}, calls)
}
