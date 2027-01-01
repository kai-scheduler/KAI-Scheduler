// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package actions_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/preempt"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

// With a limited queue depth, the waiting jobs with the highest priorities get the GPUs of the victims.
func TestLimitedQueueDepthKeepsHighestPriorities(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	const waiting, depth = 20, 3
	for _, test := range []struct {
		action       framework.Action
		victimsQueue string
	}{
		{preempt.New(), "queue0"},
		{reclaim.New(), "queue1"},
	} {
		t.Run(string(test.action.Name()), func(t *testing.T) {
			controller := gomock.NewController(t)
			defer controller.Finish()
			nodes := map[string]nodes_fake.TestNodeBasic{}
			var jobs []*jobs_fake.TestJobBasic
			for i := range depth {
				node := fmt.Sprintf("node%d", i)
				nodes[node] = nodes_fake.TestNodeBasic{GPUs: 1}
				jobs = append(jobs, &jobs_fake.TestJobBasic{
					Name: "victim-" + node, RequiredGPUsPerTask: 1, Priority: 1, QueueName: test.victimsQueue,
					Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: node}},
				})
			}
			for i := range waiting {
				jobs = append(jobs, &jobs_fake.TestJobBasic{
					Name: fmt.Sprintf("waiting-%d", i), RequiredGPUsPerTask: 1, Priority: int32(10 + i), QueueName: "queue0",
					Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
				})
			}
			ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
				Jobs: jobs, Nodes: nodes,
				Queues: []test_utils.TestQueueBasic{
					{Name: "queue0", DeservedGPUs: depth, GPUOverQuotaWeight: 1},
					{Name: "queue1", GPUOverQuotaWeight: 1},
				},
				Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
					NumberOfCacheEvictions: depth, NumberOfPipelineActions: depth,
				}},
			}, controller)
			ssn.Config.QueueDepthPerAction = map[string]int{string(test.action.Name()): depth}

			test.action.Execute(ssn)

			var placed []string
			for _, job := range ssn.ClusterInfo.PodGroupInfos {
				if job.Queue == "queue0" && job.Priority >= 10 && job.GetNumActiveUsedTasks() > 0 {
					placed = append(placed, job.Name)
				}
			}
			assert.ElementsMatch(t, []string{"waiting-19", "waiting-18", "waiting-17"}, placed)
		})
	}
}
