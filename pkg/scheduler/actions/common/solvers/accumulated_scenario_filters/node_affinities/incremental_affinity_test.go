// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package node_affinities

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
)

func TestIncrementalAffinityConstraintsGainWitnessesAtDifferentPrefixes(t *testing.T) {
	nodes := map[string]*node_info.NodeInfo{
		"a": newNodeInfo(newNode("a", map[string]string{"kind": "a"})),
		"b": newNodeInfo(newNode("b", map[string]string{"kind": "b"})),
	}
	var pending []*pod_info.PodInfo
	for i := range 64 {
		pending = append(pending, podWithNodeSelector(fmt.Sprintf("pending-%d", i), "pending", "pending", map[string]string{"kind": "a"}))
	}
	pending = append(pending, podWithNodeAffinity("pending-b", "pending", "pending", "kind", "b"))
	va := victimPodOnNode("victim-a", "victim-a", "victims", "a")
	vb := victimPodOnNode("victim-b", "victim-b", "victims", "b")
	job := podgroup_info.NewPodGroupInfo("test/victims", va, vb)
	ssn := newTestSession(t, nodes, map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{job.UID: job})
	sn := scenario.NewByNodeScenario(ssn, nil, pending, nil, nil)
	filter := NewNodeAffinitiesFilter(sn, nil, ssn)
	check := func(want bool) {
		t.Helper()
		got, err := filter.Filter(sn)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	check(false)
	sn.AddPotentialVictimsTasks([]*pod_info.PodInfo{va})
	check(false)
	check(false)
	sn.AddPotentialVictimsTasks([]*pod_info.PodInfo{vb})
	check(true)
	check(true)
	require.Len(t, filter.matchingNodes, 2, "equivalent pods must share matching work")

	// An independent bundle has no victim witnesses even after the first filter passed.
	independent := scenario.NewByNodeScenario(ssn, nil, pending, nil, nil)
	other := NewNodeAffinitiesFilter(independent, nil, ssn)
	got, err := other.Filter(independent)
	require.NoError(t, err)
	require.False(t, got)
}

func TestIncrementalAffinityNewScenarioRescansUIDsAndKeepsAccumulatedWitnesses(t *testing.T) {
	nodes := map[string]*node_info.NodeInfo{
		"a": newNodeInfo(newNode("a", map[string]string{"kind": "a"})),
		"b": newNodeInfo(newNode("b", map[string]string{"kind": "b"})),
	}
	pending := []*pod_info.PodInfo{podWithNodeSelector("pending", "pending", "pending", map[string]string{"kind": "b"})}
	va := victimPodOnNode("victim-a", "victim-a", "victims", "a")
	vb := victimPodOnNode("victim-b", "victim-b", "victims", "b")
	job := podgroup_info.NewPodGroupInfo("test/victims", va, vb)
	ssn := newTestSession(t, nodes, map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{job.UID: job})
	first := scenario.NewByNodeScenario(ssn, nil, pending, []*pod_info.PodInfo{va}, nil)
	filter := NewNodeAffinitiesFilter(first, nil, ssn)
	passed, err := filter.Filter(first)
	require.NoError(t, err)
	require.False(t, passed)

	// Equal length does not mean equal tasks when the scenario object changes.
	second := scenario.NewByNodeScenario(ssn, nil, pending, []*pod_info.PodInfo{vb}, nil)
	passed, err = filter.Filter(second)
	require.NoError(t, err)
	require.True(t, passed)
	require.Len(t, filter.processedVictims, 2)

	// This filter is an accumulating stream, so its previous witness remains usable.
	passed, err = filter.Filter(first)
	require.NoError(t, err)
	require.True(t, passed)
}
