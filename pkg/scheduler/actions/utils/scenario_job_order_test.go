// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package utils

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/queue_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/scheduler_util"
)

func TestScenarioJobOrderPreservesOrderingOnlyHeads(t *testing.T) {
	ssn := &framework.Session{ClusterInfo: api.NewClusterInfo()}
	ssn.ClusterInfo.Queues["reclaim"] = &queue_info.QueueInfo{UID: "reclaim"}
	ssn.ClusterInfo.Queues["victims"] = &queue_info.QueueInfo{UID: "victims"}
	ssn.AddQueueOrderFn(func(_, _ *queue_info.QueueInfo, l, r *podgroup_info.PodGroupInfo,
		_, _ []*podgroup_info.PodGroupInfo, _ *int64) int {
		return int(l.Priority - r.Priority)
	})
	head := &podgroup_info.PodGroupInfo{UID: "a-unrelated", Queue: "reclaim", Priority: 3}
	preemptor := &podgroup_info.PodGroupInfo{UID: "b-preemptor", Queue: "reclaim", Priority: 1}
	victim := &podgroup_info.PodGroupInfo{UID: "victim", Queue: "victims", Priority: 2}
	jobs := []*podgroup_info.PodGroupInfo{head, preemptor, victim}
	participants := map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{preemptor.UID: preemptor, victim.UID: victim}

	order := compareScenarioJobOrders(t, ssn, jobs, participants, victim, preemptor)
	require.Equal(t, 2, order.queues.queueNodes["reclaim"].children.Len())
}

func TestScenarioJobOrderUsesLiveLeafHeapAndSkipsOrphan(t *testing.T) {
	ssn := &framework.Session{ClusterInfo: api.NewClusterInfo()}
	ssn.ClusterInfo.Queues["root"] = &queue_info.QueueInfo{UID: "root", ChildQueues: []common_info.QueueID{"leaf", "other"}}
	ssn.ClusterInfo.Queues["leaf"] = &queue_info.QueueInfo{UID: "leaf", ParentQueue: "root"}
	ssn.ClusterInfo.Queues["other"] = &queue_info.QueueInfo{UID: "other", ParentQueue: "root"}
	ssn.ClusterInfo.Queues["orphan"] = &queue_info.QueueInfo{UID: "orphan", ParentQueue: "orphan-parent"}
	ssn.ClusterInfo.Queues["orphan-parent"] = &queue_info.QueueInfo{
		UID: "orphan-parent", ParentQueue: "missing", ChildQueues: []common_info.QueueID{"orphan"},
	}
	ssn.AddJobOrderFn(func(l, r any) int {
		return int(l.(*podgroup_info.PodGroupInfo).Priority - r.(*podgroup_info.PodGroupInfo).Priority)
	})
	ssn.AddQueueOrderFn(func(l, r *queue_info.QueueInfo, _, _ *podgroup_info.PodGroupInfo,
		_, _ []*podgroup_info.PodGroupInfo, _ *int64) int {
		if l.UID == "other" {
			return -1
		}
		if r.UID == "other" {
			return 1
		}
		return 0
	})
	other := &podgroup_info.PodGroupInfo{UID: "c-other", Queue: "other"}
	orphan := &podgroup_info.PodGroupInfo{UID: "d-orphan", Queue: "orphan"}
	unrelated := &podgroup_info.PodGroupInfo{UID: "a-unrelated", Queue: "leaf"}
	preemptor := &podgroup_info.PodGroupInfo{UID: "a-preemptor", Queue: "leaf", Priority: 2}
	victim := &podgroup_info.PodGroupInfo{UID: "b-victim", Queue: "leaf", Priority: 1}
	jobs := []*podgroup_info.PodGroupInfo{victim, unrelated, preemptor, other, orphan}
	participants := map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
		preemptor.UID: preemptor, victim.UID: victim, orphan.UID: orphan,
	}

	order := compareScenarioJobOrders(t, ssn, jobs, participants, victim, preemptor)
	require.Equal(t, 1, order.queues.queueNodes["other"].children.Len())
}

func compareScenarioJobOrders(
	t *testing.T, ssn *framework.Session, jobs []*podgroup_info.PodGroupInfo,
	participants map[common_info.PodGroupID]*podgroup_info.PodGroupInfo, want ...*podgroup_info.PodGroupInfo,
) *ScenarioJobOrder {
	t.Helper()
	options := JobsOrderInitOptions{MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite}
	legacy := NewJobsOrderByQueues(ssn, options)
	shortened := NewJobsOrderByQueues(ssn, options)
	for _, job := range jobs {
		legacy.PushJob(job)
		shortened.PushJob(job)
	}
	var expected []*podgroup_info.PodGroupInfo
	for !legacy.IsEmpty() {
		job := legacy.PopNextJob()
		if _, participant := participants[job.UID]; participant {
			expected = append(expected, job)
		}
	}
	require.Equal(t, want, expected)

	order := newScenarioJobOrder(shortened, participants)
	for _, job := range expected {
		require.Same(t, job, order.PopNextJob())
	}
	require.Nil(t, order.PopNextJob())
	return order
}
