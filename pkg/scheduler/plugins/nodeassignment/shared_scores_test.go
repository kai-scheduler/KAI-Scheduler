// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package nodeassignment

import (
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/nominatednode"
)

func TestSharedScoresRespectQueueAndNominatedNode(t *testing.T) {
	a := newNode("a", map[string]string{DefaultLabelKey: "team-a"})
	b := newNode("b", map[string]string{DefaultLabelKey: "team-b"})
	nodes := []*node_info.NodeInfo{a, b}
	ssn := newSession(nodes,
		&podgroup_info.PodGroupInfo{UID: "first", Queue: "team-a"},
		&podgroup_info.PodGroupInfo{UID: "second", Queue: "team-b"})
	New(nil).OnSessionOpen(ssn)
	nominatednode.New(nil).OnSessionOpen(ssn)
	t.Cleanup(ssn.BeginNodeScoreCache())
	task := func(id common_info.PodID, job common_info.PodGroupID, nomination string) *pod_info.PodInfo {
		return &pod_info.PodInfo{UID: id, Job: job, ResourceRequestType: pod_info.RequestTypeRegular,
			ResReqVector: resource_info.ResourceVector{0, 0, 1, 1},
			Pod:          &v1.Pod{Status: v1.PodStatus{NominatedNodeName: nomination}}}
	}
	require.Same(t, a, ssn.OrderedNodesByTask(nodes, task("p", "first", ""))[0])
	require.Same(t, b, ssn.OrderedNodesByTask(nodes, task("q", "second", ""))[0])
	require.Same(t, a, ssn.OrderedNodesByTask(nodes, task("r", "second", "a"))[0])
}
