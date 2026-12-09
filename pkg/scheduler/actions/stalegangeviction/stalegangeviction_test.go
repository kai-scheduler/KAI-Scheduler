// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package stalegangeviction_test

import (
	"testing"
	"time"

	. "go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/pointer"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/stalegangeviction"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func TestStaleGangEviction(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	type testMetadata struct {
		name     string
		topology test_utils.TestTopologyBasic
	}

	for i, test := range []testMetadata{
		{
			name: "sanity",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-1",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:     "job-1-0",
								State:    pod_status.Running,
								NodeName: "node-1",
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {
						NodeName: "node-1",
						Status:   pod_status.Running,
					},
				},
				ExpectedNodesResources: nil,
				Mocks:                  nil,
			},
		},
		{
			name: "Don't evict recently stale job",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-1",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:     "job-1-0",
								State:    pod_status.Running,
								NodeName: "node-1",
							},
							{
								Name:     "job-1-1",
								State:    pod_status.Failed,
								NodeName: "node-1",
							},
						},
						StaleDuration: pointer.Duration(1 * time.Second),
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {
						NodeName: "node-1",
						Status:   pod_status.Running,
					},
					"job-1-1": {
						NodeName: "node-1",
						Status:   pod_status.Failed,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      0,
						NumberOfCacheEvictions:  0,
						NumberOfPipelineActions: 0,
					},
				},
			},
		},
		{
			name: "Evict long-ago stale job",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-1",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:     "job-1-0",
								State:    pod_status.Running,
								NodeName: "node-1",
							},
							{
								Name:     "job-1-1",
								State:    pod_status.Failed,
								NodeName: "node-1",
							},
						},
						StaleDuration: pointer.Duration(61 * time.Second),
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {
						NodeName: "node-1",
						Status:   pod_status.Releasing,
					},
					"job-1-1": {
						NodeName: "node-1",
						Status:   pod_status.Failed,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:             0,
						NumberOfCacheEvictions:         1,
						NumberOfPodGroupEvictionEvents: 1,
						NumberOfPipelineActions:        0,
					},
				},
			},
		},
		{
			name: "Don't evict non-stale job (has enough minAvailable, even though it has stale duration)",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:            "job-1",
						QueueName:       "q-1",
						RootSubGroupSet: jobs_fake.DefaultSubGroup(1),
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:     "job-1-0",
								State:    pod_status.Running,
								NodeName: "node-1",
							},
							{
								Name:     "job-1-1",
								State:    pod_status.Failed,
								NodeName: "node-1",
							},
						},
						StaleDuration: pointer.Duration(1 * time.Second),
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {
						NodeName: "node-1",
						Status:   pod_status.Running,
					},
					"job-1-1": {
						NodeName: "node-1",
						Status:   pod_status.Failed,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      0,
						NumberOfCacheEvictions:  0,
						NumberOfPipelineActions: 0,
					},
				},
			},
		},
		{
			name: "Stale job with sub groups - evict",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-1",
						QueueName: "q-1",
						RootSubGroupSet: func() *subgroup_info.SubGroupSet {
							root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
							root.AddPodSet(subgroup_info.NewPodSet("sub-group-0", 2, nil))
							root.AddPodSet(subgroup_info.NewPodSet("sub-group-1", 1, nil))
							return root
						}(),
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:         "job-1-0",
								SubGroupName: "sub-group-0",
								State:        pod_status.Running,
								NodeName:     "node-1",
							},
							{
								Name:         "job-1-1",
								SubGroupName: "sub-group-0",
								State:        pod_status.Running,
								NodeName:     "node-1",
							},
							{
								Name:         "job-1-2",
								SubGroupName: "sub-group-0",
								State:        pod_status.Running,
								NodeName:     "node-1",
							},
							{
								Name:         "job-1-3",
								SubGroupName: "sub-group-1",
								State:        pod_status.Failed,
								NodeName:     "node-1",
							},
						},
						StaleDuration: pointer.Duration(61 * time.Second),
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {
						NodeName: "node-1",
						Status:   pod_status.Releasing,
					},
					"job-1-1": {
						NodeName: "node-1",
						Status:   pod_status.Releasing,
					},
					"job-1-2": {
						NodeName: "node-1",
						Status:   pod_status.Releasing,
					},
					"job-1-3": {
						NodeName: "node-1",
						Status:   pod_status.Failed,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheEvictions:         3,
						NumberOfPodGroupEvictionEvents: 1,
					},
				},
			},
		},
		{
			name: "Job with sub groups - should not evict",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-1",
						QueueName: "q-1",
						RootSubGroupSet: func() *subgroup_info.SubGroupSet {
							root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
							root.AddPodSet(subgroup_info.NewPodSet("sub-group-0", 2, nil))
							root.AddPodSet(subgroup_info.NewPodSet("sub-group-1", 1, nil))
							return root
						}(),
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:         "job-1-0",
								SubGroupName: "sub-group-0",
								State:        pod_status.Running,
								NodeName:     "node-1",
							},
							{
								Name:         "job-1-1",
								SubGroupName: "sub-group-0",
								State:        pod_status.Running,
								NodeName:     "node-1",
							},
							{
								Name:         "job-1-2",
								SubGroupName: "sub-group-0",
								State:        pod_status.Failed,
								NodeName:     "node-1",
							},
							{
								Name:         "job-1-3",
								SubGroupName: "sub-group-1",
								State:        pod_status.Running,
								NodeName:     "node-1",
							},
						},
						StaleDuration: pointer.Duration(61 * time.Second),
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {
						NodeName: "node-1",
						Status:   pod_status.Running,
					},
					"job-1-1": {
						NodeName: "node-1",
						Status:   pod_status.Running,
					},
					"job-1-2": {
						NodeName: "node-1",
						Status:   pod_status.Failed,
					},
					"job-1-3": {
						NodeName: "node-1",
						Status:   pod_status.Running,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheEvictions: 0,
					},
				},
			},
		},
		{
			name: "Per-job grace period shorter than global default - evict",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-1",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:     "job-1-0",
								State:    pod_status.Running,
								NodeName: "node-1",
							},
							{
								Name:     "job-1-1",
								State:    pod_status.Failed,
								NodeName: "node-1",
							},
						},
						StaleDuration:              pointer.Duration(30 * time.Second),
						PerJobStalenessGracePeriod: &metav1.Duration{Duration: 10 * time.Second},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {
						NodeName: "node-1",
						Status:   pod_status.Releasing,
					},
					"job-1-1": {
						NodeName: "node-1",
						Status:   pod_status.Failed,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      0,
						NumberOfCacheEvictions:  1,
						NumberOfPipelineActions: 0,
					},
				},
			},
		},
		{
			name: "Per-job grace period longer than global default - no evict",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-1",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:     "job-1-0",
								State:    pod_status.Running,
								NodeName: "node-1",
							},
							{
								Name:     "job-1-1",
								State:    pod_status.Failed,
								NodeName: "node-1",
							},
						},
						StaleDuration:              pointer.Duration(61 * time.Second),
						PerJobStalenessGracePeriod: &metav1.Duration{Duration: 120 * time.Second},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {
						NodeName: "node-1",
						Status:   pod_status.Running,
					},
					"job-1-1": {
						NodeName: "node-1",
						Status:   pod_status.Failed,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      0,
						NumberOfCacheEvictions:  0,
						NumberOfPipelineActions: 0,
					},
				},
			},
		},
		{
			name: "Negative per-job grace period - no evict",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-1",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:     "job-1-0",
								State:    pod_status.Running,
								NodeName: "node-1",
							},
							{
								Name:     "job-1-1",
								State:    pod_status.Failed,
								NodeName: "node-1",
							},
						},
						StaleDuration:              pointer.Duration(120 * time.Second),
						PerJobStalenessGracePeriod: &metav1.Duration{Duration: -1 * time.Second},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {
						NodeName: "node-1",
						Status:   pod_status.Running,
					},
					"job-1-1": {
						NodeName: "node-1",
						Status:   pod_status.Failed,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      0,
						NumberOfCacheEvictions:  0,
						NumberOfPipelineActions: 0,
					},
				},
			},
		},
		{
			name: "Zero per-job grace period - immediate evict",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-1",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:     "job-1-0",
								State:    pod_status.Running,
								NodeName: "node-1",
							},
							{
								Name:     "job-1-1",
								State:    pod_status.Failed,
								NodeName: "node-1",
							},
						},
						StaleDuration:              pointer.Duration(1 * time.Second),
						PerJobStalenessGracePeriod: &metav1.Duration{Duration: 0},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {
						NodeName: "node-1",
						Status:   pod_status.Releasing,
					},
					"job-1-1": {
						NodeName: "node-1",
						Status:   pod_status.Failed,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      0,
						NumberOfCacheEvictions:  1,
						NumberOfPipelineActions: 0,
					},
				},
			},
		},
		{
			name: "Per-job grace period with subgroups - evict only allocated",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-1",
						QueueName: "q-1",
						RootSubGroupSet: func() *subgroup_info.SubGroupSet {
							root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
							root.AddPodSet(subgroup_info.NewPodSet("sub-group-0", 2, nil))
							root.AddPodSet(subgroup_info.NewPodSet("sub-group-1", 1, nil))
							return root
						}(),
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:         "job-1-0",
								SubGroupName: "sub-group-0",
								State:        pod_status.Running,
								NodeName:     "node-1",
							},
							{
								Name:         "job-1-1",
								SubGroupName: "sub-group-0",
								State:        pod_status.Running,
								NodeName:     "node-1",
							},
							{
								Name:         "job-1-2",
								SubGroupName: "sub-group-0",
								State:        pod_status.Running,
								NodeName:     "node-1",
							},
							{
								Name:         "job-1-3",
								SubGroupName: "sub-group-1",
								State:        pod_status.Failed,
								NodeName:     "node-1",
							},
						},
						StaleDuration:              pointer.Duration(61 * time.Second),
						PerJobStalenessGracePeriod: &metav1.Duration{Duration: 5 * time.Second},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {
						NodeName: "node-1",
						Status:   pod_status.Releasing,
					},
					"job-1-1": {
						NodeName: "node-1",
						Status:   pod_status.Releasing,
					},
					"job-1-2": {
						NodeName: "node-1",
						Status:   pod_status.Releasing,
					},
					"job-1-3": {
						NodeName: "node-1",
						Status:   pod_status.Failed,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      0,
						NumberOfCacheEvictions:  3,
						NumberOfPipelineActions: 0,
					},
				},
			},
		},
		{
			name: "Gang with a succeeded pod - no evict",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:            "job-1",
						QueueName:       "q-1",
						RootSubGroupSet: jobs_fake.DefaultSubGroup(3),
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:  "job-1-0",
								State: pod_status.Succeeded,
							},
							{
								Name:     "job-1-1",
								State:    pod_status.Running,
								NodeName: "node-1",
							},
							{
								Name:     "job-1-2",
								State:    pod_status.Running,
								NodeName: "node-1",
							},
						},
						StaleDuration: pointer.Duration(61 * time.Second),
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {
						Status: pod_status.Succeeded,
					},
					"job-1-1": {
						NodeName: "node-1",
						Status:   pod_status.Running,
					},
					"job-1-2": {
						NodeName: "node-1",
						Status:   pod_status.Running,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      0,
						NumberOfCacheEvictions:  0,
						NumberOfPipelineActions: 0,
					},
				},
			},
		},
		{
			name: "Gang with only one pod left running - no evict",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:            "job-1",
						QueueName:       "q-1",
						RootSubGroupSet: jobs_fake.DefaultSubGroup(3),
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:  "job-1-0",
								State: pod_status.Succeeded,
							},
							{
								Name:  "job-1-1",
								State: pod_status.Succeeded,
							},
							{
								Name:     "job-1-2",
								State:    pod_status.Running,
								NodeName: "node-1",
							},
						},
						StaleDuration: pointer.Duration(61 * time.Second),
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {
						Status: pod_status.Succeeded,
					},
					"job-1-1": {
						Status: pod_status.Succeeded,
					},
					"job-1-2": {
						NodeName: "node-1",
						Status:   pod_status.Running,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      0,
						NumberOfCacheEvictions:  0,
						NumberOfPipelineActions: 0,
					},
				},
			},
		},
		{
			name: "Gang with a succeeded pod in one sub group - no evict",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-1",
						QueueName: "q-1",
						RootSubGroupSet: func() *subgroup_info.SubGroupSet {
							root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
							root.AddPodSet(subgroup_info.NewPodSet("sub-group-0", 2, nil))
							root.AddPodSet(subgroup_info.NewPodSet("sub-group-1", 1, nil))
							return root
						}(),
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:         "job-1-0",
								SubGroupName: "sub-group-0",
								State:        pod_status.Succeeded,
							},
							{
								Name:         "job-1-1",
								SubGroupName: "sub-group-0",
								State:        pod_status.Running,
								NodeName:     "node-1",
							},
							{
								Name:         "job-1-2",
								SubGroupName: "sub-group-1",
								State:        pod_status.Running,
								NodeName:     "node-1",
							},
						},
						StaleDuration: pointer.Duration(61 * time.Second),
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {
						Status: pod_status.Succeeded,
					},
					"job-1-1": {
						NodeName: "node-1",
						Status:   pod_status.Running,
					},
					"job-1-2": {
						NodeName: "node-1",
						Status:   pod_status.Running,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      0,
						NumberOfCacheEvictions:  0,
						NumberOfPipelineActions: 0,
					},
				},
			},
		},
		{
			// minSubGroup 2 of 3: sub-group-2 never reaches its own minMember, but the job meets the
			// requirement it actually has, so it is not stale and nothing may be evicted.
			name: "minSubGroup satisfied with one sub-group short - no eviction",
			topology: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-1",
						QueueName: "q-1",
						RootSubGroupSet: func() *subgroup_info.SubGroupSet {
							root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
							root.SetMinSubGroup(pointer.Int32(2))
							for _, name := range []string{"sub-group-0", "sub-group-1", "sub-group-2"} {
								root.AddPodSet(subgroup_info.NewPodSet(name, 2, nil))
							}
							return root
						}(),
						Tasks: []*tasks_fake.TestTaskBasic{
							{Name: "job-1-0", SubGroupName: "sub-group-0", State: pod_status.Running, NodeName: "node-1"},
							{Name: "job-1-1", SubGroupName: "sub-group-0", State: pod_status.Running, NodeName: "node-1"},
							{Name: "job-1-2", SubGroupName: "sub-group-1", State: pod_status.Running, NodeName: "node-1"},
							{Name: "job-1-3", SubGroupName: "sub-group-1", State: pod_status.Running, NodeName: "node-1"},
							{Name: "job-1-4", SubGroupName: "sub-group-2", State: pod_status.Running, NodeName: "node-1"},
						},
						StaleDuration: pointer.Duration(120 * time.Second),
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:        "q-1",
						ParentQueue: "d-1",
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name: "d-1",
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-1-0": {NodeName: "node-1", Status: pod_status.Running},
					"job-1-1": {NodeName: "node-1", Status: pod_status.Running},
					"job-1-2": {NodeName: "node-1", Status: pod_status.Running},
					"job-1-3": {NodeName: "node-1", Status: pod_status.Running},
					"job-1-4": {NodeName: "node-1", Status: pod_status.Running},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      0,
						NumberOfCacheEvictions:  0,
						NumberOfPipelineActions: 0,
					},
				},
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Logf("Running test number: %v, test name: %v,", i, test.name)
			ssn := test_utils.BuildSession(test.topology, controller)
			ssn.OverrideGlobalDefaultStalenessGracePeriod(60 * time.Second)

			gangEviction := stalegangeviction.New()
			gangEviction.Execute(ssn)

			test_utils.MatchExpectedAndRealTasks(t, i, test.topology, ssn)
		})
	}
}
