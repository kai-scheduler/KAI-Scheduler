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
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/scheduler_util"
)

func TestPeekVictimPreservesHierarchicalTraversalAndHistory(t *testing.T) {
	for _, tied := range []bool{false, true} {
		for _, popped := range []int{0, 3, 8} {
			t.Run(fmt.Sprintf("tied=%t/popped=%d", tied, popped), func(t *testing.T) {
				ssn := &framework.Session{ClusterInfo: &api.ClusterInfo{Queues: map[common_info.QueueID]*queue_info.QueueInfo{
					"root":   {UID: "root", ChildQueues: []common_info.QueueID{"branch"}},
					"branch": {UID: "branch", ParentQueue: "root", ChildQueues: []common_info.QueueID{"a", "b"}},
					"a":      {UID: "a", ParentQueue: "branch"}, "b": {UID: "b", ParentQueue: "branch"},
				}}}
				ssn.AddQueueOrderFn(func(l, r *queue_info.QueueInfo, _, _ *podgroup_info.PodGroupInfo, lv, rv []*podgroup_info.PodGroupInfo, _ *int64) int {
					if order := cmp.Compare(len(lv), len(rv)); order != 0 {
						return -order
					}
					if tied {
						return 0
					}
					return cmp.Compare(string(l.UID), string(r.UID))
				})
				source := NewJobsOrderByQueues(ssn, JobsOrderInitOptions{VictimQueue: true, MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite})
				for i := range 8 {
					job := podGroupForJobOrderTest(fmt.Sprint(i), common_info.PodGroupID(fmt.Sprint(i)), 1)
					job.Queue = common_info.QueueID([]string{"a", "b"}[i%2])
					source.PushJob(job)
				}
				for range popped {
					require.NotNil(t, source.PopNextJob())
				}
				direct := source.Clone()
				count := source.Len()
				history := map[common_info.QueueID]int{}
				for uid, jobs := range source.poppedJobsByQueue {
					history[uid] = len(jobs)
				}
				next := source.PeekNextJob()
				require.Same(t, next, source.PeekNextJob())
				require.Equal(t, count, source.Len())
				for uid, jobs := range source.poppedJobsByQueue {
					require.Equal(t, history[uid], len(jobs))
				}
				clone := source.Clone()
				if direct.IsEmpty() {
					require.Nil(t, next)
				} else {
					require.Same(t, next, direct.PeekNextJob())
				}
				for !direct.IsEmpty() {
					want := direct.PopNextJob()
					require.Same(t, want, source.PopNextJob())
					require.Same(t, want, clone.PopNextJob())
				}
				require.True(t, source.IsEmpty())
				require.True(t, clone.IsEmpty())
			})
		}
	}
	var absent *JobsOrderByQueues
	require.Nil(t, absent.PeekNextJob())
}
