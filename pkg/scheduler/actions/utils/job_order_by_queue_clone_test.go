// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package utils

import (
	"cmp"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/queue_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/elastic"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/priority"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/scheduler_util"
)

func TestJobsOrderByQueuesCloneIndependentTraversal(t *testing.T) {
	for _, victimQueue := range []bool{false, true} {
		for _, popped := range []int{0, 2, 8} {
			t.Run(fmt.Sprintf("victims=%t/popped=%d", victimQueue, popped), func(t *testing.T) {
				var comparing *JobsOrderByQueues
				ssn := &framework.Session{ClusterInfo: &api.ClusterInfo{
					Queues: map[common_info.QueueID]*queue_info.QueueInfo{
						"root":   {UID: "root", ChildQueues: []common_info.QueueID{"branch"}},
						"branch": {UID: "branch", ParentQueue: "root", ChildQueues: []common_info.QueueID{"a", "b"}},
						"a":      {UID: "a", ParentQueue: "branch"},
						"b":      {UID: "b", ParentQueue: "branch"},
					},
				}, JobOrderFns: []common_info.CompareFn{priority.JobOrderFn, elastic.JobOrderFn}}
				ssn.AddQueueOrderFn(func(l, r *queue_info.QueueInfo, _, _ *podgroup_info.PodGroupInfo,
					lv, rv []*podgroup_info.PodGroupInfo, _ *int64) int {
					if comparing != nil && victimQueue {
						require.Len(t, lv, len(comparing.poppedJobsByQueue[l.UID])+1)
						require.Len(t, rv, len(comparing.poppedJobsByQueue[r.UID])+1)
					}
					if order := cmp.Compare(len(lv), len(rv)); order != 0 {
						return -order
					}
					return cmp.Compare(string(l.UID), string(r.UID))
				})
				source := NewJobsOrderByQueues(ssn, JobsOrderInitOptions{
					VictimQueue: victimQueue, MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite,
				})
				for index := range 8 {
					job := podGroupForJobOrderTest(fmt.Sprint(index), common_info.PodGroupID(fmt.Sprint(index)), 1)
					job.PodSets[podgroup_info.DefaultSubGroup].SetMinAvailable(int32(index % 2))
					job.Queue = common_info.QueueID([]string{"a", "b"}[index%2])
					source.PushJob(job)
				}
				for range popped {
					require.NotNil(t, source.PopNextJob())
				}
				clone := source.Clone()
				reference := source.Clone()
				require.Equal(t, source.Len(), clone.Len())
				for uid, node := range source.queueNodes {
					require.NotSame(t, node, clone.queueNodes[uid])
					require.NotSame(t, node.children, clone.queueNodes[uid].children)
					require.Equal(t, node.needsReorder, clone.queueNodes[uid].needsReorder)
					if node.parent != nil {
						require.Same(t, clone.queueNodes[node.parent.queue.UID], clone.queueNodes[uid].parent)
					}
				}
				// Compare the source directly with a copy before mutating membership.
				ordered := source.Clone()
				for !source.IsEmpty() {
					want := source.PopNextJob()
					comparing = ordered
					require.Same(t, want, ordered.PopNextJob())
					comparing = nil
				}
				require.True(t, ordered.IsEmpty())
				extra := podGroupForJobOrderTest("extra", "extra", 100)
				extra.Queue = "a"
				source.PushJob(extra)
				for !reference.IsEmpty() {
					want := reference.PopNextJob()
					comparing = clone
					require.Same(t, want, clone.PopNextJob())
					comparing = nil
				}
				require.True(t, clone.IsEmpty())
				require.False(t, source.IsEmpty())
			})
		}
	}
}

func TestJobsOrderByQueuesCloneEmpty(t *testing.T) {
	var absent *JobsOrderByQueues
	require.Nil(t, absent.Clone())
	source := NewJobsOrderByQueues(nil, JobsOrderInitOptions{})
	clone := source.Clone()
	require.True(t, clone.IsEmpty())
	require.Nil(t, clone.rootNodes)
}
