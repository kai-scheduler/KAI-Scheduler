// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package preempt_test

import (
	"testing"

	. "go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/integration_tests/integration_tests_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/preempt"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

// Victims that still fit on their own node after the preemptor is placed must not be evicted.
func TestPreemptDoesNotEvictVictimsOnUnusedNodes(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	for testNumber, testMetadata := range getUnusedNodeVictimTestsMetadata() {
		t.Logf("Running Test %d: %s", testNumber, testMetadata.TestTopologyBasic.Name)

		ssn := test_utils.BuildSession(testMetadata.TestTopologyBasic, controller)
		preempt.New().Execute(ssn)

		test_utils.MatchExpectedAndRealTasks(t, testNumber, testMetadata.TestTopologyBasic, ssn)
	}
}

func getUnusedNodeVictimTestsMetadata() []integration_tests_utils.TestTopologyMetadata {
	return []integration_tests_utils.TestTopologyMetadata{
		// The preemptor only fits on node0, so only victim_gang-1 has to move. The re-placement
		// simulation places victim_gang-0 first and binpack prefers the partly used node2, which pushes
		// victim_gang-1 onto node1 and evicts both tasks.
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "gang victim spans pinned node and unused node - only the pinned-node task moves",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "victim_gang",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RootSubGroupSet:     jobs_fake.DefaultSubGroup(2),
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "node1",
								State:    pod_status.Running,
							},
							{
								NodeName: "node0",
								State:    pod_status.Running,
							},
						},
					},
					{
						Name:                "blocker",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "node2",
								State:    pod_status.Running,
							},
						},
					},
					{
						Name:                "preemptor",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityInferenceNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:             pod_status.Pending,
								NodeAffinityNames: []string{"node0"},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {GPUs: 1},
					"node1": {GPUs: 1},
					"node2": {GPUs: 2},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 4,
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"victim_gang-0": {
						NodeName:     "node1",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"victim_gang-1": {
						NodeName:     "node2",
						GPUsRequired: 1,
						Status:       pod_status.Pipelined,
					},
					"blocker": {
						NodeName:     "node2",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"preemptor": {
						NodeName:     "node0",
						GPUsRequired: 1,
						Status:       pod_status.Pipelined,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheEvictions:  1,
						NumberOfPipelineActions: 2,
					},
				},
			},
		},
		// Chain shuffle guard: victim_gang-0 must leave node0 and is re-placed first. Taking the freed
		// slot on node1 would push victim_gang-1 to node2 and victim_gang-2 to node3. nodeavailability
		// prefers the idle node3, so only victim_gang-0 moves.
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "gang victim chain - displaced task must not push the others off their nodes",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "victim_gang",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RootSubGroupSet:     jobs_fake.DefaultSubGroup(3),
						Tasks: []*tasks_fake.TestTaskBasic{
							{NodeName: "node0", State: pod_status.Running},
							{NodeName: "node1", State: pod_status.Running},
							{NodeName: "node2", State: pod_status.Running},
						},
					},
					{
						Name:                "blocker1",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks:               []*tasks_fake.TestTaskBasic{{NodeName: "node1", State: pod_status.Running}},
					},
					{
						Name:                "blocker2",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks:               []*tasks_fake.TestTaskBasic{{NodeName: "node2", State: pod_status.Running}},
					},
					{
						Name:                "preemptor",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityInferenceNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{State: pod_status.Pending, NodeAffinityNames: []string{"node0"}},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {GPUs: 1},
					"node1": {GPUs: 2},
					"node2": {GPUs: 2},
					"node3": {GPUs: 1},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 6,
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"victim_gang-0": {NodeName: "node3", GPUsRequired: 1, Status: pod_status.Pipelined},
					"victim_gang-1": {NodeName: "node1", GPUsRequired: 1, Status: pod_status.Running},
					"victim_gang-2": {NodeName: "node2", GPUsRequired: 1, Status: pod_status.Running},
					"preemptor":     {NodeName: "node0", GPUsRequired: 1, Status: pod_status.Pipelined},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheEvictions:  1,
						NumberOfPipelineActions: 2,
					},
				},
			},
		},
		// The preemptor is placed one task at a time. A gang task that goes back to node2 in one step must
		// still be evicted when a later step takes the rest of the gang.
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "gang victim loses its minimum - the task on the unused node is evicted too",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "victim_gang",
						RequiredGPUsPerTask: 2,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RootSubGroupSet:     jobs_fake.DefaultSubGroup(2),
						Tasks: []*tasks_fake.TestTaskBasic{
							{NodeName: "node0", State: pod_status.Running},
							{NodeName: "node0", State: pod_status.Running},
							{NodeName: "node2", State: pod_status.Running},
						},
					},
					{
						Name:                "preemptor",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityInferenceNumber,
						QueueName:           "queue0",
						RootSubGroupSet:     jobs_fake.DefaultSubGroup(3),
						Tasks: []*tasks_fake.TestTaskBasic{
							{State: pod_status.Pending, NodeAffinityNames: []string{"node0"}},
							{State: pod_status.Pending, NodeAffinityNames: []string{"node0"}},
							{State: pod_status.Pending, NodeAffinityNames: []string{"node0"}},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {GPUs: 4},
					"node2": {GPUs: 2},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 6,
					},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"victim_gang-0": {NodeName: "node0", GPUsRequired: 2, Status: pod_status.Releasing},
					"victim_gang-1": {NodeName: "node0", GPUsRequired: 2, Status: pod_status.Releasing},
					"victim_gang-2": {NodeName: "node2", GPUsRequired: 2, Status: pod_status.Releasing},
					"preemptor-0":   {NodeName: "node0", GPUsRequired: 1, Status: pod_status.Pipelined},
					"preemptor-1":   {NodeName: "node0", GPUsRequired: 1, Status: pod_status.Pipelined},
					"preemptor-2":   {NodeName: "node0", GPUsRequired: 1, Status: pod_status.Pipelined},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheEvictions:  3,
						NumberOfPipelineActions: 3,
					},
				},
			},
		},
	}
}
