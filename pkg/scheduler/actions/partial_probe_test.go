// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package actions_test

import (
	"testing"

	"go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/preempt"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

// The first pod of the pending job fits on node0 without evictions, but not on node1, where the second one needs one.
// The victim can move to node2, which the pending job can't use.
func TestOnlySecondPodNeedsVictim(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	for actionName, action := range map[string]struct {
		framework.Action
		victimsQueue string
	}{
		"preempt":       {preempt.New(), "queue0"},
		"reclaim":       {reclaim.New(), "queue1"},
		"consolidation": {consolidation.New(), "queue0"},
	} {
		t.Run(actionName, func(t *testing.T) {
			controller := gomock.NewController(t)
			defer controller.Finish()
			two, one := int64(2), int64(1)
			testMetadata := test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{Name: "victim", RequiredGPUsPerTask: 1, Priority: constants.PriorityTrainNumber, QueueName: action.victimsQueue,
						Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node1"}}},
					{Name: "pending", Priority: constants.PriorityTrainNumber + 1, QueueName: "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{State: pod_status.Pending, RequiredGPUs: &two, NodeAffinityNames: []string{"node0", "node1"}},
							{State: pod_status.Pending, RequiredGPUs: &one, NodeAffinityNames: []string{"node0", "node1"}},
						}},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 2}, "node1": {GPUs: 1}, "node2": {GPUs: 1}},
				Queues: []test_utils.TestQueueBasic{
					{Name: "queue0", DeservedGPUs: 3, GPUOverQuotaWeight: 1},
					{Name: "queue1", GPUOverQuotaWeight: 1},
				},
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"victim-0":  {GPUsRequired: 1, NodeName: "node2", Status: pod_status.Pipelined},
					"pending-0": {GPUsRequired: 2, NodeName: "node0", Status: pod_status.Pipelined},
					"pending-1": {GPUsRequired: 1, NodeName: "node1", Status: pod_status.Pipelined},
				},
				Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
					NumberOfCacheEvictions: 1, NumberOfPipelineActions: 3,
				}},
			}
			ssn := test_utils.BuildSession(testMetadata, controller)
			action.Execute(ssn)
			test_utils.MatchExpectedAndRealTasks(t, 0, testMetadata, ssn)
		})
	}
}
