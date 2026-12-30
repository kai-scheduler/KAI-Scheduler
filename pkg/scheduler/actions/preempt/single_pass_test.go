// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package preempt_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/preempt"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func TestPreemptKeepsElasticSiblingOnUnaffectedNode(t *testing.T) {
	test_utils.InitTestingInfrastructure()

	// Only two workers are required. Choosing both workers on the target
	// would move one of them and unnecessarily evict the third worker.
	ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
		Name:   t.Name(),
		Nodes:  map[string]nodes_fake.TestNodeBasic{"other": {GPUs: 2}, "target": {GPUs: 2}},
		Queues: []test_utils.TestQueueBasic{{Name: "q0", DeservedGPUs: 4, GPUOverQuotaWeight: 1}},
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name: "workers", QueueName: "q0", JobAgeInMinutes: 5,
				Priority:            constants.PriorityTrainNumber,
				RequiredGPUsPerTask: 1,
				RootSubGroupSet:     jobs_fake.DefaultSubGroup(2),
				Tasks: []*tasks_fake.TestTaskBasic{
					{NodeName: "target", State: pod_status.Running},
					{NodeName: "target", State: pod_status.Running},
					{NodeName: "other", State: pod_status.Running},
				},
			},
			{
				Name: "pending", QueueName: "q0",
				Priority:            constants.PriorityInferenceNumber,
				RequiredGPUsPerTask: 1,
				Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Pending, NodeAffinityNames: []string{"target"}}},
			},
		},
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
			NumberOfCacheEvictions: 1, NumberOfPipelineActions: 2,
		}},
	}, gomock.NewController(t))

	preempt.New().Execute(ssn)

	p := ssn.ClusterInfo.PodGroupInfos["pending"].GetAllPodsMap()["pending-0"]
	require.Equal(t, pod_status.Pipelined, p.Status)
	require.Equal(t, "target", p.NodeName)
	pods := ssn.ClusterInfo.PodGroupInfos["workers"].GetAllPodsMap()
	require.Equal(t, pod_status.Running, pods["workers-2"].Status)
	require.Equal(t, "other", pods["workers-2"].NodeName)
	kept := 0
	for _, task := range pods {
		if task.Status == pod_status.Running {
			kept++
		}
	}
	require.Equal(t, 2, kept)
}
