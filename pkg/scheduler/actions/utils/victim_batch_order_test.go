// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package utils

import (
	"cmp"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/queue_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/elastic"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/priority"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/scheduler_util"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func TestDrainVictimBatchesElasticChronologyAndCloneIsolation(t *testing.T) {
	ssn := victimBatchSession()
	source := NewJobsOrderByQueues(ssn, JobsOrderInitOptions{VictimQueue: true, MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite})
	a := victimBatchJob("a", "leaf", 2, 3)
	b := victimBatchJob("b", "leaf", 2, 3)
	source.PushJob(a)
	source.PushJob(b)
	owned := source.Clone()
	batches := owned.DrainVictimBatches()
	require.True(t, owned.IsEmpty())
	require.Len(t, batches, 4)
	// Both jobs yield surplus before either residual core. Each core stays atomic.
	require.Equal(t, []common_info.PodGroupID{"b", "a", "b", "a"}, batchJobs(batches))
	require.Equal(t, []common_info.PodID{"b-2"}, batches[0].TaskUIDs)
	require.Equal(t, []common_info.PodID{"a-2"}, batches[1].TaskUIDs)
	require.ElementsMatch(t, []common_info.PodID{"b-0", "b-1"}, batches[2].TaskUIDs)
	require.ElementsMatch(t, []common_info.PodID{"a-0", "a-1"}, batches[3].TaskUIDs)
	require.Len(t, source.poppedJobsByQueue, 0)
	require.Equal(t, 2, source.Len())
	require.Equal(t, 3, a.GetActiveAllocatedTasksCount())
	require.Equal(t, 3, b.GetActiveAllocatedTasksCount())
	require.Equal(t, batches[0].JobUID, source.PopNextJob().UID)
	seen := map[common_info.PodID]bool{}
	for _, batch := range batches {
		for _, uid := range batch.TaskUIDs {
			require.False(t, seen[uid])
			seen[uid] = true
		}
	}
	require.Len(t, seen, 6)
}

func TestDrainVictimBatchesPreservesHierarchyAndProtectedCore(t *testing.T) {
	ssn := victimBatchSession()
	ssn.ClusterInfo.Queues = map[common_info.QueueID]*queue_info.QueueInfo{
		"root":   {UID: "root", ChildQueues: []common_info.QueueID{"branch"}},
		"branch": {UID: "branch", ParentQueue: "root", ChildQueues: []common_info.QueueID{"a", "b"}},
		"a":      {UID: "a", ParentQueue: "branch"}, "b": {UID: "b", ParentQueue: "branch"},
	}
	ssn.AddQueueOrderFn(func(l, r *queue_info.QueueInfo, _, _ *podgroup_info.PodGroupInfo,
		_, _ []*podgroup_info.PodGroupInfo, _ *int64) int {
		return cmp.Compare(string(l.UID), string(r.UID))
	})
	queue := NewJobsOrderByQueues(ssn, JobsOrderInitOptions{VictimQueue: true, MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite})
	core := victimBatchJob("core", "b", 2, 2)
	elasticJob := victimBatchJob("elastic", "a", 1, 3)
	elasticJob.Preemptibility = enginev2alpha2.SemiPreemptible
	queue.PushJob(elasticJob)
	queue.PushJob(core)
	batches := queue.DrainVictimBatches()
	// Queue b wins before queue a's elastic surplus: no global elastic override.
	require.Equal(t, []common_info.PodGroupID{"core", "elastic", "elastic"}, batchJobs(batches))
	require.ElementsMatch(t, []common_info.PodID{"core-0", "core-1"}, batches[0].TaskUIDs)
	require.Equal(t, []common_info.PodID{"elastic-2"}, batches[1].TaskUIDs)
	require.Equal(t, []common_info.PodID{"elastic-1"}, batches[2].TaskUIDs)
	require.True(t, queue.IsEmpty())
	require.Equal(t, 3, elasticJob.GetActiveAllocatedTasksCount())
}

func TestDrainVictimBatchesPreservesPluginPrecedence(t *testing.T) {
	ssn := victimBatchSession()
	queue := NewJobsOrderByQueues(ssn, JobsOrderInitOptions{VictimQueue: true, MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite})
	core := victimBatchJob("core", "leaf", 1, 1)
	core.Priority = 0
	surplus := victimBatchJob("surplus", "leaf", 1, 2)
	surplus.Priority = 10
	queue.PushJob(core)
	queue.PushJob(surplus)
	require.Equal(t, []common_info.PodGroupID{"core", "surplus", "surplus"}, batchJobs(queue.DrainVictimBatches()))
	var absent *JobsOrderByQueues
	require.Empty(t, absent.DrainVictimBatches())
	require.Empty(t, queue.DrainVictimBatches())
}

func victimBatchSession() *framework.Session {
	return &framework.Session{
		ClusterInfo: &api.ClusterInfo{Queues: map[common_info.QueueID]*queue_info.QueueInfo{"leaf": {UID: "leaf"}}},
		JobOrderFns: []common_info.CompareFn{priority.JobOrderFn, elastic.JobOrderFn},
	}
}

func TestDrainVictimBatchesStopsAndResumes(t *testing.T) {
	queue := NewJobsOrderByQueues(victimBatchSession(), JobsOrderInitOptions{VictimQueue: true, MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite})
	queue.PushJob(victimBatchJob("a", "leaf", 2, 3))
	queue.PushJob(victimBatchJob("b", "leaf", 2, 3))
	want := queue.Clone().DrainVictimBatches()
	calls := 0
	first, complete := queue.DrainVictimBatchesUntil(func() bool {
		calls++
		return calls > 1
	})
	require.False(t, complete)
	require.Len(t, first, 1)
	rest, complete := queue.DrainVictimBatchesUntil(nil)
	require.True(t, complete)
	require.Equal(t, want, append(first, rest...))
}

func victimBatchJob(name string, queue common_info.QueueID, minimum, count int) *podgroup_info.PodGroupInfo {
	vectorMap := resource_info.NewResourceVectorMap()
	pods := pod_info.PodsMap{}
	for index := range count {
		uid := common_info.PodID(fmt.Sprintf("%s-%d", name, index))
		pods[uid] = &pod_info.PodInfo{UID: uid, Job: common_info.PodGroupID(name), Pod: &v1.Pod{}, Status: pod_status.Running,
			SubGroupName: podgroup_info.DefaultSubGroup, VectorMap: vectorMap,
			ResReqVector: resource_info.NewResourceVector(vectorMap), AcceptedResourceVector: resource_info.NewResourceVector(vectorMap)}
	}
	ps := subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, int32(minimum), nil).WithPodInfos(pods)
	root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	root.AddPodSet(ps)
	return &podgroup_info.PodGroupInfo{
		UID: common_info.PodGroupID(name), Name: name, Queue: queue,
		VectorMap: vectorMap, AllocatedVector: resource_info.NewResourceVector(vectorMap),
		Preemptibility:  enginev2alpha2.Preemptible,
		PodStatusIndex:  map[pod_status.PodStatus]pod_info.PodsMap{pod_status.Running: pods},
		RootSubGroupSet: root, PodSets: map[string]*subgroup_info.PodSet{podgroup_info.DefaultSubGroup: ps},
	}
}

func batchJobs(batches []VictimBatch) []common_info.PodGroupID {
	var jobs []common_info.PodGroupID
	for _, batch := range batches {
		jobs = append(jobs, batch.JobUID)
	}
	return jobs
}
