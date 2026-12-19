// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package node_affinities

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
)

func TestRequiredAffinityMatchesScopedToSession(t *testing.T) {
	nodes := map[string]*node_info.NodeInfo{
		"a": newNodeInfo(newNode("a", map[string]string{"type": "gpu"})),
	}
	ssn := newTestSession(t, nodes, nil)
	first := podWithNodeAffinity("1", "p1", "j1", "type", "gpu")
	other := podWithNodeAffinity("2", "p2", "j2", "type", "gpu")
	matches := ssn.RequiredNodeAffinityMatches(first.Pod)
	require.True(t, matches.Has("a"))
	require.False(t, matches.Has("missing"))
	require.Same(t, matches, ssn.RequiredNodeAffinityMatches(other.Pod))

	other.Pod.Spec.NodeSelector = map[string]string{"zone": "west"}
	none := ssn.RequiredNodeAffinityMatches(other.Pod)
	require.False(t, none.Has("a"))
	require.Same(t, none, ssn.RequiredNodeAffinityMatches(other.Pod))

	next := newTestSession(t, map[string]*node_info.NodeInfo{
		"a": newNodeInfo(newNode("a", map[string]string{"type": "cpu"})),
	}, nil)
	require.False(t, next.RequiredNodeAffinityMatches(first.Pod).Has("a"))
}

func TestAccumulatedAffinityIsLocalToScenario(t *testing.T) {
	nodes := map[string]*node_info.NodeInfo{
		"a": newNodeInfo(newNode("a", map[string]string{"type": "a"})),
		"b": newNodeInfo(newNode("b", map[string]string{"type": "b"})),
	}
	tasks := []*pod_info.PodInfo{
		podWithNodeSelector("1", "p1", "j", map[string]string{"type": "a"}),
		podWithNodeSelector("2", "p2", "j", map[string]string{"type": "b"}),
	}
	a := victimPodOnNode("va", "va", "ja", "a")
	b := victimPodOnNode("vb", "vb", "jb", "b")
	recorded := podgroup_info.NewPodGroupInfo(a.Job, a)
	ssn := newTestSession(t, nodes, map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
		a.Job: recorded, b.Job: podgroup_info.NewPodGroupInfo(b.Job, b),
	})
	sn := scenario.NewByNodeScenario(ssn, nil, tasks, nil, []*podgroup_info.PodGroupInfo{recorded})
	filter := NewNodeAffinitiesFilter(sn, nil, ssn)
	check := func(f *NodeAffinitiesFilter, current *scenario.ByNodeScenario, want bool) {
		t.Helper()
		ok, err := f.Filter(current)
		require.NoError(t, err)
		require.Equal(t, want, ok)
	}
	check(filter, sn, false)
	sn.AddPotentialVictimsTasks([]*pod_info.PodInfo{b})
	check(filter, sn, true)
	check(filter, sn, true)

	// A different prefix of the same length must not inherit the previous match.
	replacement := scenario.NewByNodeScenario(ssn, nil, tasks, []*pod_info.PodInfo{a}, nil)
	check(filter, replacement, false)
	check(NewNodeAffinitiesFilter(replacement, nil, ssn), replacement, false)
	check(NewNodeAffinitiesFilter(replacement, nodes, ssn), replacement, true)
	replacement.AddPotentialVictimsTasks([]*pod_info.PodInfo{b})
	check(filter, replacement, true)
}
