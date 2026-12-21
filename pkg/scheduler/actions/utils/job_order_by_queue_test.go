// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package utils

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/queue_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	k8splugins "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/plugins"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/elastic"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/priority"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/scheduler_util"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
	"k8s.io/client-go/kubernetes/fake"
)

const (
	testParentQueue = "pq1"
	testQueue       = "q1"
	testPod         = "p1"
)

var testVectorMap = resource_info.NewResourceVectorMap()

func podGroupForJobOrderTest(name string, uid common_info.PodGroupID, priority int32) *podgroup_info.PodGroupInfo {
	ps := subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 0, nil).
		WithPodInfos(pod_info.PodsMap{
			testPod: {UID: testPod},
		})
	root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	root.AddPodSet(ps)
	return &podgroup_info.PodGroupInfo{
		Name:     name,
		UID:      uid,
		Priority: priority,
		Queue:    testQueue,
		PodStatusIndex: map[pod_status.PodStatus]pod_info.PodsMap{
			pod_status.Pending: {testPod: {UID: testPod}},
		},
		RootSubGroupSet: root,
		PodSets: map[string]*subgroup_info.PodSet{
			podgroup_info.DefaultSubGroup: ps,
		},
	}
}

func TestNumericalPriorityWithinSameQueue(t *testing.T) {
	ssn := newPrioritySession(t)

	makePodGroup := func(name string, priority int32) *podgroup_info.PodGroupInfo {
		ps := subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 0, nil).
			WithPodInfos(pod_info.PodsMap{
				testPod: {UID: testPod},
			})
		root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
		root.AddPodSet(ps)
		return &podgroup_info.PodGroupInfo{
			Name:     name,
			Priority: priority,
			Queue:    testQueue,
			PodStatusIndex: map[pod_status.PodStatus]pod_info.PodsMap{
				pod_status.Pending: {testPod: {}},
			},
			RootSubGroupSet: root,
			PodSets: map[string]*subgroup_info.PodSet{
				podgroup_info.DefaultSubGroup: ps,
			},
		}
	}

	ssn.ClusterInfo.Queues = map[common_info.QueueID]*queue_info.QueueInfo{
		testQueue: {
			UID:         testQueue,
			ParentQueue: testParentQueue,
		},
		testParentQueue: {
			UID:         testParentQueue,
			ChildQueues: []common_info.QueueID{testQueue},
		},
	}
	ssn.ClusterInfo.PodGroupInfos = map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
		"0": makePodGroup("p150", 150),
		"1": makePodGroup("p255", 255),
		"2": makePodGroup("p160", 160),
		"3": makePodGroup("p200", 200),
	}

	jobsOrderByQueues := NewJobsOrderByQueues(ssn, JobsOrderInitOptions{
		FilterNonPending:  true,
		FilterUnready:     true,
		MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite,
	})
	jobsOrderByQueues.InitializeWithJobs(ssn.ClusterInfo.PodGroupInfos)

	expectedJobsOrder := []string{"p255", "p200", "p160", "p150"}
	actualJobsOrder := []string{}
	for !jobsOrderByQueues.IsEmpty() {
		job := jobsOrderByQueues.PopNextJob()
		actualJobsOrder = append(actualJobsOrder, job.Name)
	}
	assert.Equal(t, expectedJobsOrder, actualJobsOrder)
}

func TestVictimQueue_PopNextJob(t *testing.T) {
	now := metav1.Time{Time: time.Now()}
	nowMinus1 := metav1.Time{Time: time.Now().Add(-time.Second)}
	tests := []struct {
		name             string
		options          JobsOrderInitOptions
		queues           map[common_info.QueueID]*queue_info.QueueInfo
		initJobs         map[common_info.PodGroupID]*podgroup_info.PodGroupInfo
		expectedJobNames []string
	}{
		{
			name: "single podgroup insert - empty queue",
			options: JobsOrderInitOptions{
				VictimQueue:       true,
				FilterNonPending:  false,
				FilterUnready:     true,
				MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite,
			},
			queues: map[common_info.QueueID]*queue_info.QueueInfo{
				"q1": {ParentQueue: "pq1", UID: "q1", CreationTimestamp: now,
					Resources: queue_info.QueueQuota{
						GPU: queue_info.ResourceQuota{
							Quota:           1,
							Limit:           -1,
							OverQuotaWeight: 1,
						},
						CPU: queue_info.ResourceQuota{
							Quota:           1,
							Limit:           -1,
							OverQuotaWeight: 1,
						},
						Memory: queue_info.ResourceQuota{
							Quota:           1,
							Limit:           -1,
							OverQuotaWeight: 1,
						},
					},
				},
				"q2": {ParentQueue: "pq1", UID: "q2", CreationTimestamp: nowMinus1,
					Resources: queue_info.QueueQuota{
						GPU: queue_info.ResourceQuota{
							Quota:           1,
							Limit:           -1,
							OverQuotaWeight: 1,
						},
						CPU: queue_info.ResourceQuota{
							Quota:           1,
							Limit:           -1,
							OverQuotaWeight: 1,
						},
						Memory: queue_info.ResourceQuota{
							Quota:           1,
							Limit:           -1,
							OverQuotaWeight: 1,
						},
					},
				},
				"pq1": {UID: "pq1", CreationTimestamp: now},
			},
			initJobs: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
				"q1j1": victimQueueTestPodGroup("q1j1", "q1", 100),
				"q1j2": victimQueueTestPodGroup("q1j2", "q1", 99),
				"q1j3": victimQueueTestPodGroup("q1j3", "q1", 98),
				"q2j1": victimQueueTestPodGroup("q2j1", "q2", 100),
				"q2j2": victimQueueTestPodGroup("q2j2", "q2", 99),
				"q2j3": victimQueueTestPodGroup("q2j3", "q2", 98),
			},
			expectedJobNames: []string{"q1j3", "q2j3", "q1j2", "q2j2", "q1j1", "q2j1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ssn := newPrioritySession(t)
			ssn.ClusterInfo.Queues = tt.queues
			ssn.ClusterInfo.PodGroupInfos = tt.initJobs
			proportion.New(map[string]string{}).OnSessionOpen(ssn)

			jobsOrder := NewJobsOrderByQueues(ssn, tt.options)
			jobsOrder.InitializeWithJobs(tt.initJobs)

			for _, expectedJobName := range tt.expectedJobNames {
				actualJob := jobsOrder.PopNextJob()
				assert.Equal(t, expectedJobName, actualJob.Name)
			}
		})
	}
}

func victimQueueTestPodGroup(name string, queue common_info.QueueID, priority int32) *podgroup_info.PodGroupInfo {
	p1 := &pod_info.PodInfo{
		UID:                    testPod,
		VectorMap:              testVectorMap,
		AcceptedGpuRequirement: resource_info.NewResourceRequirements(1, 1000, 1024).GpuResourceRequirement,
		AcceptedResourceVector: resource_info.NewResourceRequirements(1, 1000, 1024).ToVector(testVectorMap),
	}
	ps := subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 0, nil).
		WithPodInfos(pod_info.PodsMap{testPod: p1})
	root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	root.AddPodSet(ps)
	return &podgroup_info.PodGroupInfo{
		Name:     name,
		Priority: priority,
		Queue:    queue,
		PodStatusIndex: map[pod_status.PodStatus]pod_info.PodsMap{
			pod_status.Allocated: {testPod: p1},
		},
		VectorMap:       testVectorMap,
		AllocatedVector: resource_info.NewResourceRequirements(1, 1000, 1024).ToVector(testVectorMap),
		RootSubGroupSet: root,
		PodSets: map[string]*subgroup_info.PodSet{
			podgroup_info.DefaultSubGroup: ps,
		},
	}
}

func TestJobsOrderByQueues_PushJob(t *testing.T) {
	type fields struct {
		options     JobsOrderInitOptions
		Queues      map[common_info.QueueID]*queue_info.QueueInfo
		InsertedJob map[common_info.PodGroupID]*podgroup_info.PodGroupInfo
	}
	type args struct {
		job *podgroup_info.PodGroupInfo
	}
	type expected struct {
		expectedJobsList []*podgroup_info.PodGroupInfo
	}
	tests := []struct {
		name     string
		fields   fields
		args     args
		expected expected
	}{
		{
			name: "single podgroup insert - empty queue",
			fields: fields{
				options: JobsOrderInitOptions{
					VictimQueue:       false,
					FilterNonPending:  true,
					FilterUnready:     true,
					MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite,
				},
				Queues: map[common_info.QueueID]*queue_info.QueueInfo{
					"q1":  {ParentQueue: "pq1", UID: "q1"},
					"pq1": {UID: "pq1"},
				},
				InsertedJob: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{},
			},
			args: args{
				job: podGroupForJobOrderTest("p150", "", 150),
			},
			expected: expected{
				expectedJobsList: []*podgroup_info.PodGroupInfo{
					podGroupForJobOrderTest("p150", "", 150),
				},
			},
		},
		{
			name: "single podgroup insert - one in queue. On pop comes second",
			fields: fields{
				options: JobsOrderInitOptions{
					VictimQueue:       false,
					FilterNonPending:  true,
					FilterUnready:     true,
					MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite,
				},
				Queues: map[common_info.QueueID]*queue_info.QueueInfo{
					"q1":  {ParentQueue: "pq1", UID: "q1"},
					"pq1": {UID: "pq1"},
				},
				InsertedJob: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
					"p140": podGroupForJobOrderTest("p140", "1", 150),
				},
			},
			args: args{
				job: podGroupForJobOrderTest("p150", "2", 150),
			},
			expected: expected{
				expectedJobsList: []*podgroup_info.PodGroupInfo{
					podGroupForJobOrderTest("p140", "1", 150),
					podGroupForJobOrderTest("p150", "2", 150),
				},
			},
		},
		{
			name: "single podgroup insert - one in queue. On pop comes first",
			fields: fields{
				options: JobsOrderInitOptions{
					VictimQueue:       false,
					FilterNonPending:  true,
					FilterUnready:     true,
					MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite,
				},
				Queues: map[common_info.QueueID]*queue_info.QueueInfo{
					"q1":  {ParentQueue: "pq1", UID: "q1"},
					"pq1": {UID: "pq1"},
				},
				InsertedJob: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
					"p140": podGroupForJobOrderTest("p140", "1", 150),
				},
			},
			args: args{
				job: podGroupForJobOrderTest("p150", "2", 160),
			},
			expected: expected{
				expectedJobsList: []*podgroup_info.PodGroupInfo{
					podGroupForJobOrderTest("p150", "2", 160),
					podGroupForJobOrderTest("p140", "1", 150),
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ssn := newPrioritySession(t)
			ssn.ClusterInfo.Queues = tt.fields.Queues

			jobsOrder := NewJobsOrderByQueues(ssn, tt.fields.options)
			jobsOrder.InitializeWithJobs(tt.fields.InsertedJob)
			jobsOrder.PushJob(tt.args.job)

			for _, expectedJob := range tt.expected.expectedJobsList {
				actualJob := jobsOrder.PopNextJob()
				assert.NotNil(t, actualJob)
				assert.Equal(t, expectedJob.Name, actualJob.Name)
				assert.Equal(t, expectedJob.UID, actualJob.UID)
				assert.Equal(t, expectedJob.Priority, actualJob.Priority)
				assert.Equal(t, expectedJob.Queue, actualJob.Queue)
			}
		})
	}
}

func TestJobsOrderByQueues_RequeueJob(t *testing.T) {
	type fields struct {
		options     JobsOrderInitOptions
		Queues      map[common_info.QueueID]*queue_info.QueueInfo
		InsertedJob map[common_info.PodGroupID]*podgroup_info.PodGroupInfo
	}
	type expected struct {
		expectedJobsList []*podgroup_info.PodGroupInfo
	}
	tests := []struct {
		name     string
		fields   fields
		expected expected
	}{
		{
			name: "single job - pop and insert",
			fields: fields{
				options: JobsOrderInitOptions{
					VictimQueue:       false,
					FilterNonPending:  true,
					FilterUnready:     true,
					MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite,
				},
				Queues: map[common_info.QueueID]*queue_info.QueueInfo{
					"q1":  {ParentQueue: "pq1", UID: "q1"},
					"pq1": {UID: "pq1"},
				},
				InsertedJob: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
					"p140": podGroupForJobOrderTest("p140", "1", 150),
				},
			},
			expected: expected{
				expectedJobsList: []*podgroup_info.PodGroupInfo{
					podGroupForJobOrderTest("p140", "1", 150),
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ssn := newPrioritySession(t)
			ssn.ClusterInfo.Queues = tt.fields.Queues

			jobsOrder := NewJobsOrderByQueues(ssn, tt.fields.options)
			jobsOrder.InitializeWithJobs(tt.fields.InsertedJob)

			jobToRequeue := jobsOrder.PopNextJob()
			jobsOrder.PushJob(jobToRequeue)

			for _, expectedJob := range tt.expected.expectedJobsList {
				actualJob := jobsOrder.PopNextJob()
				assert.NotNil(t, actualJob)
				assert.Equal(t, expectedJob.Name, actualJob.Name)
				assert.Equal(t, expectedJob.UID, actualJob.UID)
				assert.Equal(t, expectedJob.Priority, actualJob.Priority)
				assert.Equal(t, expectedJob.Queue, actualJob.Queue)
			}
		})
	}
}

func TestJobsOrderByQueues_OrphanQueue_AddsJobFitError(t *testing.T) {
	// Test that jobs in queues with missing parent queues get an error added
	ssn := newPrioritySession(t)

	// Create a queue with a parent that doesn't exist (orphan queue)
	orphanQueue := &queue_info.QueueInfo{
		UID:         "orphan-queue",
		Name:        "orphan-queue",
		ParentQueue: "missing-parent", // This parent doesn't exist
	}

	ssn.ClusterInfo.Queues = map[common_info.QueueID]*queue_info.QueueInfo{
		"orphan-queue": orphanQueue,
		// Note: "missing-parent" is intentionally NOT in the map
	}

	job := &podgroup_info.PodGroupInfo{
		Name:     "test-job",
		UID:      "test-job-uid",
		Priority: 100,
		Queue:    "orphan-queue",
		PodStatusIndex: map[pod_status.PodStatus]pod_info.PodsMap{
			pod_status.Pending: {
				"pod-1": {UID: "pod-1"},
			},
		},
		PodSets: map[string]*subgroup_info.PodSet{
			podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 0, nil).
				WithPodInfos(pod_info.PodsMap{
					"pod-1": {UID: "pod-1"},
				}),
		},
	}

	ssn.ClusterInfo.PodGroupInfos = map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
		"test-job": job,
	}

	jobsOrder := NewJobsOrderByQueues(ssn, JobsOrderInitOptions{
		FilterNonPending:  true,
		FilterUnready:     false,
		MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite,
	})
	jobsOrder.InitializeWithJobs(ssn.ClusterInfo.PodGroupInfos)

	// The jobs order should be empty because the orphan queue's jobs are skipped
	assert.True(t, jobsOrder.IsEmpty(), "Expected empty jobs order because orphan queue jobs are skipped from scheduling")
}

// TestNLevelQueueHierarchy is a table-driven test for various queue hierarchy configurations.
// It tests single-level, two-level, three-level, four-level, mixed-depth, and multiple root queue hierarchies.
func TestNLevelQueueHierarchy(t *testing.T) {
	testCases := []struct {
		name             string
		queues           map[common_info.QueueID]*queue_info.QueueInfo
		jobs             map[common_info.PodGroupID]*podgroup_info.PodGroupInfo
		pushJobs         []*podgroup_info.PodGroupInfo // optional: for dynamic push tests
		expectedJobOrder []string
	}{
		{
			name: "three level hierarchy",
			queues: map[common_info.QueueID]*queue_info.QueueInfo{
				"root":  {UID: "root", Name: "root", ParentQueue: "", ChildQueues: []common_info.QueueID{"dept1", "dept2"}},
				"dept1": {UID: "dept1", Name: "dept1", ParentQueue: "root", ChildQueues: []common_info.QueueID{"team1", "team2"}},
				"dept2": {UID: "dept2", Name: "dept2", ParentQueue: "root", ChildQueues: []common_info.QueueID{"team3"}},
				"team1": {UID: "team1", Name: "team1", ParentQueue: "dept1"},
				"team2": {UID: "team2", Name: "team2", ParentQueue: "dept1"},
				"team3": {UID: "team3", Name: "team3", ParentQueue: "dept2"},
			},
			jobs: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
				"job1": newHierarchyTestJob("job1-team1-p100", 100, "team1"),
				"job2": newHierarchyTestJob("job2-team2-p200", 200, "team2"),
				"job3": newHierarchyTestJob("job3-team3-p150", 150, "team3"),
				"job4": newHierarchyTestJob("job4-team1-p250", 250, "team1"),
			},
			expectedJobOrder: []string{"job4-team1-p250", "job1-team1-p100", "job2-team2-p200", "job3-team3-p150"},
		},
		{
			name: "four level hierarchy",
			queues: map[common_info.QueueID]*queue_info.QueueInfo{
				"org":   {UID: "org", Name: "org", ParentQueue: ""},
				"div1":  {UID: "div1", Name: "div1", ParentQueue: "org"},
				"dept1": {UID: "dept1", Name: "dept1", ParentQueue: "div1"},
				"team1": {UID: "team1", Name: "team1", ParentQueue: "dept1"},
			},
			jobs: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
				"job1": newHierarchyTestJob("deep-job", 100, "team1"),
			},
			expectedJobOrder: []string{"deep-job"},
		},
		{
			name: "single level hierarchy",
			queues: map[common_info.QueueID]*queue_info.QueueInfo{
				"default": {UID: "default", Name: "default", ParentQueue: ""},
			},
			jobs: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
				"job1": newHierarchyTestJob("job1-default-p100", 100, "default"),
				"job2": newHierarchyTestJob("job2-default-p200", 200, "default"),
			},
			expectedJobOrder: []string{"job2-default-p200", "job1-default-p100"},
		},
		{
			name: "two level hierarchy",
			queues: map[common_info.QueueID]*queue_info.QueueInfo{
				"root":  {UID: "root", Name: "root", ParentQueue: "", ChildQueues: []common_info.QueueID{"leaf1", "leaf2"}},
				"leaf1": {UID: "leaf1", Name: "leaf1", ParentQueue: "root"},
				"leaf2": {UID: "leaf2", Name: "leaf2", ParentQueue: "root"},
			},
			jobs: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
				"job1": newHierarchyTestJob("job1-leaf1-p100", 100, "leaf1"),
				"job2": newHierarchyTestJob("job2-leaf2-p200", 200, "leaf2"),
			},
			expectedJobOrder: []string{"job1-leaf1-p100", "job2-leaf2-p200"},
		},
		{
			name: "mixed depth hierarchy",
			queues: map[common_info.QueueID]*queue_info.QueueInfo{
				"root":  {UID: "root", Name: "root", ParentQueue: "", ChildQueues: []common_info.QueueID{"leaf1", "dept"}},
				"leaf1": {UID: "leaf1", Name: "leaf1", ParentQueue: "root"},
				"dept":  {UID: "dept", Name: "dept", ParentQueue: "root", ChildQueues: []common_info.QueueID{"team"}},
				"team":  {UID: "team", Name: "team", ParentQueue: "dept"},
			},
			jobs: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
				"job1": newHierarchyTestJob("job1-shallow-p150", 150, "leaf1"),
				"job2": newHierarchyTestJob("job2-deep-p200", 200, "team"),
			},
			expectedJobOrder: []string{"job2-deep-p200", "job1-shallow-p150"},
		},
		{
			name: "multiple root queues",
			queues: map[common_info.QueueID]*queue_info.QueueInfo{
				"root1": {UID: "root1", Name: "root1", ParentQueue: "", ChildQueues: []common_info.QueueID{"leaf1"}},
				"leaf1": {UID: "leaf1", Name: "leaf1", ParentQueue: "root1"},
				"root2": {UID: "root2", Name: "root2", ParentQueue: "", ChildQueues: []common_info.QueueID{"leaf2"}},
				"leaf2": {UID: "leaf2", Name: "leaf2", ParentQueue: "root2"},
			},
			jobs: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
				"job1": newHierarchyTestJob("job1-root1-p100", 100, "leaf1"),
				"job2": newHierarchyTestJob("job2-root2-p200", 200, "leaf2"),
			},
			expectedJobOrder: []string{"job1-root1-p100", "job2-root2-p200"},
		},
		{
			name: "multiple single level root queues",
			queues: map[common_info.QueueID]*queue_info.QueueInfo{
				"queue-a": {UID: "queue-a", Name: "queue-a", ParentQueue: ""},
				"queue-b": {UID: "queue-b", Name: "queue-b", ParentQueue: ""},
				"queue-c": {UID: "queue-c", Name: "queue-c", ParentQueue: ""},
			},
			jobs: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
				"job-a": newHierarchyTestJob("job-a-p100", 100, "queue-a"),
				"job-b": newHierarchyTestJob("job-b-p300", 300, "queue-b"),
				"job-c": newHierarchyTestJob("job-c-p200", 200, "queue-c"),
			},
			expectedJobOrder: []string{"job-a-p100", "job-b-p300", "job-c-p200"},
		},
		{
			name: "push job builds n-level tree",
			queues: map[common_info.QueueID]*queue_info.QueueInfo{
				"root": {UID: "root", Name: "root", ParentQueue: "", ChildQueues: []common_info.QueueID{"dept"}},
				"dept": {UID: "dept", Name: "dept", ParentQueue: "root", ChildQueues: []common_info.QueueID{"team"}},
				"team": {UID: "team", Name: "team", ParentQueue: "dept"},
			},
			pushJobs: []*podgroup_info.PodGroupInfo{
				newHierarchyTestJob("job1-p100", 100, "team"),
				newHierarchyTestJob("job2-p200", 200, "team"),
			},
			expectedJobOrder: []string{"job2-p200", "job1-p100"},
		},
		{
			name: "push job to single level queue",
			queues: map[common_info.QueueID]*queue_info.QueueInfo{
				"default": {UID: "default", Name: "default", ParentQueue: ""},
			},
			pushJobs: []*podgroup_info.PodGroupInfo{
				newHierarchyTestJob("pushed-job", 100, "default"),
			},
			expectedJobOrder: []string{"pushed-job"},
		},
		{
			name: "tree cleanup after all jobs popped",
			queues: map[common_info.QueueID]*queue_info.QueueInfo{
				"root":  {UID: "root", Name: "root", ParentQueue: "", ChildQueues: []common_info.QueueID{"dept1", "dept2"}},
				"dept1": {UID: "dept1", Name: "dept1", ParentQueue: "root", ChildQueues: []common_info.QueueID{"team1"}},
				"dept2": {UID: "dept2", Name: "dept2", ParentQueue: "root", ChildQueues: []common_info.QueueID{"team2"}},
				"team1": {UID: "team1", Name: "team1", ParentQueue: "dept1"},
				"team2": {UID: "team2", Name: "team2", ParentQueue: "dept2"},
			},
			jobs: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
				"job1": newHierarchyTestJob("job1-team1", 200, "team1"),
				"job2": newHierarchyTestJob("job2-team2", 100, "team2"),
			},
			expectedJobOrder: []string{"job1-team1", "job2-team2"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ssn := newPrioritySession(t)
			ssn.ClusterInfo.Queues = tc.queues

			jobsOrderByQueues := NewJobsOrderByQueues(ssn, JobsOrderInitOptions{
				FilterNonPending:  true,
				FilterUnready:     true,
				MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite,
			})

			if tc.pushJobs != nil {
				for _, job := range tc.pushJobs {
					jobsOrderByQueues.PushJob(job)
				}
			} else {
				ssn.ClusterInfo.PodGroupInfos = tc.jobs
				jobsOrderByQueues.InitializeWithJobs(ssn.ClusterInfo.PodGroupInfos)
			}

			assert.Equal(t, len(tc.expectedJobOrder), jobsOrderByQueues.Len())

			actualJobsOrder := []string{}
			for !jobsOrderByQueues.IsEmpty() {
				job := jobsOrderByQueues.PopNextJob()
				if job != nil {
					actualJobsOrder = append(actualJobsOrder, job.Name)
				}
			}

			assert.Equal(t, tc.expectedJobOrder, actualJobsOrder)
			assert.True(t, jobsOrderByQueues.IsEmpty())
		})
	}
}

// newHierarchyTestJob creates a test job with a pending pod for hierarchy tests.
func newHierarchyTestJob(name string, priority int32, queue common_info.QueueID) *podgroup_info.PodGroupInfo {
	ps := subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 0, nil).
		WithPodInfos(pod_info.PodsMap{
			testPod: {UID: testPod},
		})
	root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	root.AddPodSet(ps)
	return &podgroup_info.PodGroupInfo{
		Name:     name,
		Priority: priority,
		Queue:    queue,
		PodStatusIndex: map[pod_status.PodStatus]pod_info.PodsMap{
			pod_status.Pending: {testPod: {UID: testPod}},
		},
		RootSubGroupSet: root,
		PodSets: map[string]*subgroup_info.PodSet{
			podgroup_info.DefaultSubGroup: ps,
		},
	}
}

func newPrioritySession(t *testing.T) *framework.Session {
	cacheMock := newCacheMock(t)

	ssn := &framework.Session{
		Cache:       cacheMock,
		ClusterInfo: &api.ClusterInfo{},
		JobOrderFns: []common_info.CompareFn{
			priority.JobOrderFn,
			elastic.JobOrderFn,
		},
		Config: &conf.SchedulerConfiguration{
			Tiers: []conf.Tier{
				{
					Plugins: []conf.PluginOption{
						{Name: "Priority"},
						{Name: "Elastic"},
						{Name: "Proportion"},
					},
				},
			},
			QueueDepthPerAction: map[string]int{},
		},
	}
	ssn.QueueChanges = framework.NewQueueResourceChanges(ssn)
	return ssn
}

func newCacheMock(t *testing.T) *cache.MockCache {
	controller := gomock.NewController(t)
	cacheMock := cache.NewMockCache(controller)

	fakeClient := fake.NewSimpleClientset()
	cacheMock.EXPECT().KubeClient().AnyTimes().Return(fakeClient)

	informerFactory := informers.NewSharedInformerFactory(cacheMock.KubeClient(), 0)

	informerFactory.Resource().V1().ResourceClaims().Informer()
	informerFactory.Resource().V1().ResourceSlices().Informer()
	informerFactory.Resource().V1().DeviceClasses().Informer()

	ctx := context.Background()
	informerFactory.Start(ctx.Done())
	informerFactory.WaitForCacheSync(ctx.Done())

	cacheMock.EXPECT().KubeInformerFactory().AnyTimes().Return(informerFactory)
	cacheMock.EXPECT().SnapshotSharedLister().AnyTimes().Return(cache.NewK8sClusterPodAffinityInfo())

	k8sPlugins := k8splugins.InitializeInternalPlugins(
		cacheMock.KubeClient(), cacheMock.KubeInformerFactory(), cacheMock.SnapshotSharedLister(),
	)
	cacheMock.EXPECT().InternalK8sPlugins().AnyTimes().Return(k8sPlugins)
	return cacheMock
}

func TestVictimQueue_TwoQueuesWithRunningJobs(t *testing.T) {
	// This test simulates what the pod_scenario_builder_test does
	ssn := newPrioritySession(t)

	// Setup similar to initializeSession(2, 2)
	ssn.ClusterInfo.Queues = map[common_info.QueueID]*queue_info.QueueInfo{
		"default": {
			UID:         "default",
			Name:        "default",
			ParentQueue: "",
		},
		"team-0": {
			UID:         "team-0",
			Name:        "team-0",
			ParentQueue: "default",
		},
		"team-1": {
			UID:         "team-1",
			Name:        "team-1",
			ParentQueue: "default",
		},
	}

	// Jobs with Running status (like in initializeSession)
	ssn.ClusterInfo.PodGroupInfos = map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
		"job0": {
			UID:      "job0",
			Name:     "job0",
			Priority: 100,
			Queue:    "team-0",
			PodStatusIndex: map[pod_status.PodStatus]pod_info.PodsMap{
				pod_status.Running: {testPod: {}},
			},
			PodSets: map[string]*subgroup_info.PodSet{
				podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 1, nil).
					WithPodInfos(pod_info.PodsMap{testPod: {UID: testPod}}),
			},
		},
		"job1": {
			UID:      "job1",
			Name:     "job1",
			Priority: 100,
			Queue:    "team-1",
			PodStatusIndex: map[pod_status.PodStatus]pod_info.PodsMap{
				pod_status.Running: {testPod: {}},
			},
			PodSets: map[string]*subgroup_info.PodSet{
				podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 1, nil).
					WithPodInfos(pod_info.PodsMap{testPod: {UID: testPod}}),
			},
		},
	}

	// Create victims queue similar to GetVictimsQueue
	victimsQueue := NewJobsOrderByQueues(ssn, JobsOrderInitOptions{
		VictimQueue:       true,
		MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite,
	})
	victimsQueue.InitializeWithJobs(ssn.ClusterInfo.PodGroupInfos)

	// Should have 2 jobs
	assert.Equal(t, 2, victimsQueue.Len())

	// Pop first job
	job1 := victimsQueue.PopNextJob()
	assert.NotNil(t, job1, "First PopNextJob should return a job")

	// Pop second job
	job2 := victimsQueue.PopNextJob()
	assert.NotNil(t, job2, "Second PopNextJob should return a job")

	// Third pop should return nil
	job3 := victimsQueue.PopNextJob()
	assert.Nil(t, job3, "Third PopNextJob should return nil")
}

func TestInitializeWithJobs_PreemptionDelayFilter(t *testing.T) {
	ssn := newPrioritySession(t)

	ssn.ClusterInfo.Queues = map[common_info.QueueID]*queue_info.QueueInfo{
		testQueue: {
			UID:         testQueue,
			ParentQueue: testParentQueue,
		},
		testParentQueue: {
			UID:         testParentQueue,
			ChildQueues: []common_info.QueueID{testQueue},
		},
	}

	makeJob := func(name string, delay *metav1.Duration) *podgroup_info.PodGroupInfo {
		job := podGroupForJobOrderTest(name, common_info.PodGroupID(name), 100)
		job.CreationTimestamp = metav1.Now()
		job.PodGroup = &enginev2alpha2.PodGroup{
			Spec: enginev2alpha2.PodGroupSpec{PreemptionDelay: delay},
		}
		return job
	}

	delayedJob := makeJob("delayed", &metav1.Duration{Duration: 10 * time.Minute})
	regularJob := makeJob("regular", nil)
	jobs := map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
		"delayed": delayedJob,
		"regular": regularJob,
	}
	ssn.ClusterInfo.PodGroupInfos = jobs

	// Eviction-triggering actions set the filter: delayed job is skipped with a fit error.
	jobsOrder := NewJobsOrderByQueues(ssn, JobsOrderInitOptions{
		FilterNonPending:            true,
		FilterWithinPreemptionDelay: true,
		MaxJobsQueueDepth:           scheduler_util.QueueCapacityInfinite,
	})
	jobsOrder.InitializeWithJobs(jobs)

	assert.Equal(t, "regular", jobsOrder.PopNextJob().Name)
	assert.True(t, jobsOrder.IsEmpty())
	assert.Len(t, delayedJob.JobFitErrors, 1)
	assert.Equal(t, enginev2alpha2.PreemptionDelayNotElapsed, delayedJob.JobFitErrors[0].Reason())

	// A second init in the same session (another action) does not duplicate the fit error.
	jobsOrder = NewJobsOrderByQueues(ssn, JobsOrderInitOptions{
		FilterNonPending:            true,
		FilterWithinPreemptionDelay: true,
		MaxJobsQueueDepth:           scheduler_util.QueueCapacityInfinite,
	})
	jobsOrder.InitializeWithJobs(jobs)
	assert.Len(t, delayedJob.JobFitErrors, 1)

	// Without the filter (allocate path), the delayed job is included.
	jobsOrder = NewJobsOrderByQueues(ssn, JobsOrderInitOptions{
		FilterNonPending:  true,
		MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite,
	})
	jobsOrder.InitializeWithJobs(jobs)
	popped := []string{jobsOrder.PopNextJob().Name, jobsOrder.PopNextJob().Name}
	assert.ElementsMatch(t, []string{"delayed", "regular"}, popped)
}

func TestPushJobPromotesNonTopQueue(t *testing.T) {
	ssn := newPrioritySession(t)
	ssn.AddQueueOrderFn(func(_, _ *queue_info.QueueInfo, l, r *podgroup_info.PodGroupInfo,
		_, _ []*podgroup_info.PodGroupInfo, _ *int64) int {
		return int(r.Priority - l.Priority)
	})
	ssn.ClusterInfo.Queues = map[common_info.QueueID]*queue_info.QueueInfo{
		"a": {UID: "a"}, "b": {UID: "b"},
	}
	order := NewJobsOrderByQueues(ssn, JobsOrderInitOptions{MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite})
	order.PushJob(newHierarchyTestJob("a100", 100, "a"))
	order.PushJob(newHierarchyTestJob("b50", 50, "b"))
	// Settle the initial order before changing only the non-top queue.
	assert.Equal(t, common_info.QueueID("a"), order.traverseToLeaf(order.rootNodes).queue.UID)
	order.PushJob(newHierarchyTestJob("b200", 200, "b"))
	assert.Equal(t, "b200", order.PopNextJob().Name)
}

func TestQueueOrderAfterUsageChange(t *testing.T) {
	for _, operation := range []string{"pop", "push then pop"} {
		t.Run(operation, func(t *testing.T) {
			ssn := newPrioritySession(t)
			ssn.ClusterInfo.Queues = map[common_info.QueueID]*queue_info.QueueInfo{
				"parent": {UID: "parent", ChildQueues: []common_info.QueueID{"a", "b"},
					Resources: queue_info.QueueQuota{GPU: queue_info.ResourceQuota{Quota: 8}}},
				"a": {UID: "a", ParentQueue: "parent", Priority: 100,
					Resources: queue_info.QueueQuota{GPU: queue_info.ResourceQuota{Quota: 4}}},
				"b": {UID: "b", ParentQueue: "parent",
					Resources: queue_info.QueueQuota{GPU: queue_info.ResourceQuota{Quota: 4}}},
				"c": {UID: "c", Resources: queue_info.QueueQuota{GPU: queue_info.ResourceQuota{Quota: 4}}},
			}
			for _, queue := range ssn.ClusterInfo.Queues {
				queue.Resources.GPU.Limit = common_info.NoMaxAllowedResource
				queue.Resources.CPU = queue_info.ResourceQuota{Quota: -1, Limit: -1, OverQuotaWeight: 1}
				queue.Resources.Memory = queue.Resources.CPU
			}
			jobs := []*jobs_fake.TestJobBasic{
				{Name: "a-first", QueueName: "a", Priority: 100,
					RequiredGPUsPerTask: 1, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}},
				{Name: "a-next", QueueName: "a", Priority: 99,
					RequiredGPUsPerTask: 8, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}},
				{Name: "b-next", QueueName: "b", Priority: 99,
					RequiredGPUsPerTask: 1, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}},
				{Name: "c-next", QueueName: "c", Priority: 99,
					RequiredGPUsPerTask: 3, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}},
				{Name: "c-added", QueueName: "c", Priority: 100,
					RequiredGPUsPerTask: 3, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}},
			}
			vectorMap := resource_info.NewResourceVectorMap()
			ssn.ClusterInfo.ResourceVectorMap = vectorMap
			jobInfos, tasksByNode, _ := jobs_fake.BuildJobsAndTasksMaps(jobs, vectorMap)
			ssn.ClusterInfo.PodGroupInfos = jobInfos
			ssn.ClusterInfo.Nodes = nodes_fake.BuildNodesInfoMap(
				map[string]nodes_fake.TestNodeBasic{"node": {GPUs: 16}}, tasksByNode, nil, vectorMap)
			proportion.New(nil).OnSessionOpen(ssn)
			order := NewJobsOrderByQueues(ssn, JobsOrderInitOptions{
				MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite,
			})
			// Keep insertion order stable so the regression does not depend on map iteration.
			for _, name := range []string{"a-first", "a-next", "b-next", "c-next"} {
				order.PushJob(ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("", name)])
			}
			first := order.PopNextJob()
			require.NotNil(t, first)
			require.Equal(t, "a-first", first.Name)

			statement := ssn.Statement()
			defer statement.Discard()
			for _, task := range first.PodStatusIndex[pod_status.Pending] {
				require.NoError(t, statement.Allocate(task, "node"))
			}

			b := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("", "b-next")]
			a := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("", "a-next")]
			c := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("", "c-next")]
			queues := ssn.ClusterInfo.Queues
			// B fits both quotas; A's next job exceeds both A's and Parent's quotas.
			require.True(t, ssn.QueueOrderFn(queues["b"], queues["a"], b, a, nil, nil))
			require.True(t, ssn.QueueOrderFn(queues["parent"], queues["c"], b, c, nil, nil))
			require.False(t, ssn.QueueOrderFn(queues["parent"], queues["c"], a, c, nil, nil))

			if operation == "push then pop" {
				order.PushJob(ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("", "c-added")])
			}
			next := order.PopNextJob()
			require.NotNil(t, next)
			require.Equal(t, "b-next", next.Name)

			if operation != "pop" {
				return
			}

			// Reading from one queue must not consume history needed by another.
			other := NewJobsOrderByQueues(ssn, JobsOrderInitOptions{MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite})
			for _, name := range []string{"a-next", "b-next", "c-next"} {
				other.PushJob(ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("", name)])
			}
			cursor := ssn.QueueChanges.Len()
			statement.Discard()
			require.Equal(t, []common_info.QueueID{"a"}, ssn.QueueChanges.ChangesFrom(cursor))
			require.Equal(t, c, order.PopNextJob())
			require.Equal(t, b, other.PopNextJob())
			require.Equal(t, []common_info.QueueID{"a"}, ssn.QueueChanges.ChangesFrom(cursor))

			// Repeated changes to the same queue must remain visible after a reader advances.
			cursor = ssn.QueueChanges.Len()
			reallocated := ssn.Statement()
			defer reallocated.Discard()
			for _, task := range first.PodStatusIndex[pod_status.Pending] {
				require.NoError(t, reallocated.Allocate(task, "node"))
			}
			require.Equal(t, []common_info.QueueID{"a"}, ssn.QueueChanges.ChangesFrom(cursor))
			require.Equal(t, c, other.PopNextJob())
			cursor = ssn.QueueChanges.Len()
			reallocated.Discard()
			require.Equal(t, []common_info.QueueID{"a"}, ssn.QueueChanges.ChangesFrom(cursor))
		})
	}
}
