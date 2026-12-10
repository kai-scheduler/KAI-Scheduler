// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package consolidation_and_reclaim_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/integration_tests/integration_tests_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func TestConsolidateAndReclaimIntegrationTest(t *testing.T) {
	integration_tests_utils.RunTests(t, getConsolidateAndReclaimTestsMetadata())
}

func TestReclaimProtectsRunningPodWhileConsolidationReplacementIsPipelined(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	topology := getConsolidateAndReclaimTestsMetadata()[0].TestTopologyBasic
	ssn := test_utils.BuildSession(topology, gomock.NewController(t))

	allocate.New().Execute(ssn)
	consolidation.New().Execute(ssn)
	replacement := ssn.ClusterInfo.PodGroupInfos["running_job1"].GetAllPodsMap()["running_job1-0"]
	require.Equal(t, pod_status.Pipelined, replacement.Status)
	require.Equal(t, "node0", replacement.NodeName)

	reclaim.New().Execute(ssn)
	protected := ssn.ClusterInfo.PodGroupInfos["running_job2"].GetAllPodsMap()["running_job2-0"]
	incoming := ssn.ClusterInfo.PodGroupInfos["pending_job1"].GetAllPodsMap()["pending_job1-0"]
	require.Equal(t, pod_status.Running, protected.Status)
	require.Equal(t, "node1", protected.NodeName)
	require.Equal(t, pod_status.Pipelined, replacement.Status)
	require.Equal(t, pod_status.Pending, incoming.Status)
}

func getConsolidateAndReclaimTestsMetadata() []integration_tests_utils.TestTopologyMetadata {
	return []integration_tests_utils.TestTopologyMetadata{
		{
			RoundsUntilMatch: 3,
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "4 jobs of queue0 - 3 running 1 pending will consolidate, 1 pending job from queue1 - reclaim",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 2,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "node0",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "running_job1",
						RequiredGPUsPerTask: 2,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "node1",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "running_job2",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "node1",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "pending_job0",
						RequiredGPUsPerTask: 3,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					}, {
						Name:                "pending_job1",
						RequiredGPUsPerTask: 4,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 4,
					},
					"node1": {
						GPUs: 4,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 4,
					},
					{
						Name:         "queue1",
						DeservedGPUs: 4,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						NodeName:     "node0",
						GPUsRequired: 2,
						Status:       pod_status.Running,
					},
					"running_job1": {
						NodeName:     "node0",
						GPUsRequired: 2,
						Status:       pod_status.Running,
					},
					"running_job2": {
						GPUsRequired: 1,
						Status:       pod_status.Pending,
					},
					"pending_job0": {
						GPUsRequired: 3,
						Status:       pod_status.Pending,
					},
					"pending_job1": {
						NodeName:     "node1",
						GPUsRequired: 4,
						Status:       pod_status.Running,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfPipelineActions: 3,
						NumberOfCacheBinds:      3,
						NumberOfCacheEvictions:  3,
					},
				},
			},
		},
	}
}
