// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package preempt_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/preempt"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func TestPreemptDoesNotDeletePipelinedPod(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := gomock.NewController(t)
	job := func(name string, gpus float64, priority int32, node string, status pod_status.PodStatus) *jobs_fake.TestJobBasic {
		return &jobs_fake.TestJobBasic{
			Name: name, RequiredGPUsPerTask: gpus, Priority: priority, QueueName: "q",
			Tasks: []*tasks_fake.TestTaskBasic{{NodeName: node, State: status}},
		}
	}
	ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
		Name: "pipelined pod is preempted in the same cycle",
		Jobs: []*jobs_fake.TestJobBasic{
			job("terminating", 1, constants.PriorityTrainNumber, "node0", pod_status.Releasing),
			job("running-low", 1, constants.PriorityTrainNumber, "node0", pod_status.Running),
			job("pending-low", 1, constants.PriorityTrainNumber, "", pod_status.Pending),
			job("pending-high", 2, constants.PriorityBuildNumber, "", pod_status.Pending),
		},
		Nodes:  map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 2}},
		Queues: []test_utils.TestQueueBasic{{Name: "q", DeservedGPUs: 2}},
		// Only running-low should be evicted.
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
			NumberOfCacheEvictions: 1, NumberOfPipelineActions: 2,
		}},
	}, controller)
	task := func(name string) pod_status.PodStatus {
		return ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("", name)].
			GetAllPodsMap()[common_info.PodID(name+"-0")].Status
	}

	allocate.New().Execute(ssn)
	require.Equal(t, pod_status.Pipelined, task("pending-low"))

	preempt.New().Execute(ssn)
	require.Equal(t, pod_status.Pipelined, task("pending-high"))
	require.Equal(t, pod_status.Releasing, task("pending-low"), "the placement is given up for the rest of the cycle")
	require.Nil(t, ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("", "pending-low")].LastEvictionTimestamp)
}

func TestStaleGangEvictionDoesNotDeletePipelinedPod(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := gomock.NewController(t)
	ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
		Name: "pipelined pod of a stale gang",
		Jobs: []*jobs_fake.TestJobBasic{{
			Name: "stale", RequiredGPUsPerTask: 1, Priority: constants.PriorityTrainNumber, QueueName: "q",
			Tasks: []*tasks_fake.TestTaskBasic{{NodeName: "node0", State: pod_status.Pipelined}},
		}},
		Nodes:  map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 1}},
		Queues: []test_utils.TestQueueBasic{{Name: "q", DeservedGPUs: 1}},
		Mocks:  &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{}},
	}, controller)
	task := ssn.ClusterInfo.PodGroupInfos["stale"].GetAllPodsMap()["stale-0"]

	// fails if Cache.Evict is called: the mock expects none.
	require.NoError(t, ssn.Evict(task, "stale", eviction_info.EvictionMetadata{Action: string(framework.StaleGangEviction)}))
	require.Equal(t, pod_status.Releasing, task.Status)
}
