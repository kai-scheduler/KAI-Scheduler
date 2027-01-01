// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/exp/maps"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

// Queue ordering can cache a victim's tasks before the preemptor is placed. That order must not be reused.
func TestVictimTaskOrderIgnoresTasksCachedBeforePreemptorPlacement(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
		Name:   t.Name(),
		Nodes:  map[string]nodes_fake.TestNodeBasic{"other": {GPUs: 2}, "target": {GPUs: 2}},
		Queues: []test_utils.TestQueueBasic{{Name: "q0", DeservedGPUs: 4, GPUOverQuotaWeight: 1}},
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name: "workers", QueueName: "q0",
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
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{}},
	}, gomock.NewController(t))
	workers := ssn.ClusterInfo.PodGroupInfos["workers"]
	pending := ssn.ClusterInfo.PodGroupInfos["pending"]
	victims := maps.Values(workers.GetAllPodsMap())

	stmt := ssn.Statement()
	defer stmt.Discard()
	require.NoError(t, common.EvictAllPreemptees(ssn, victims, pending, stmt, framework.Preempt))
	cached := podgroup_info.GetTasksToAllocate(
		workers, ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.VictimReallocation)
	require.Len(t, cached, 2)
	require.Equal(t, []string{"target", "target"}, []string{cached[0].NodeName, cached[1].NodeName})

	require.True(t, common.TryToVirtuallyAllocatePreemptor(ssn, stmt, maps.Values(ssn.ClusterInfo.Nodes), pending,
		common.GetJobsToAllocate(ssn, victims, pending), victims, podgroup_info.PartialTaskAllocation,
		framework.Preempt))

	kept := 0
	for _, task := range victims {
		if task.Status == pod_status.Running {
			kept++
		}
	}
	require.Equal(t, 2, kept)
	require.Equal(t, pod_status.Running, workers.GetAllPodsMap()["workers-2"].Status)
}
