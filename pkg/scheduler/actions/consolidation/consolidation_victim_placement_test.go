// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package consolidation_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

// The small pod on node3 has to move to node0. Keeping it on its own node leaves no room for a large pod.
func TestConsolidationMovesVictimThatStillFitsOnItsNode(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	job := func(name string, gpus float64, nodes ...string) *jobs_fake.TestJobBasic {
		tasks := []*tasks_fake.TestTaskBasic{}
		for _, node := range nodes {
			tasks = append(tasks, &tasks_fake.TestTaskBasic{NodeName: node, State: pod_status.Running})
		}
		return &jobs_fake.TestJobBasic{Name: name, QueueName: "q0", RequiredGPUsPerTask: gpus,
			Priority: constants.PriorityTrainNumber, RootSubGroupSet: jobs_fake.DefaultSubGroup(1), Tasks: tasks}
	}
	pending := job("pending", 2)
	pending.Tasks = []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}

	ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
		Name:   t.Name(),
		Nodes:  map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 1}, "node1": {GPUs: 2}, "node2": {GPUs: 1}, "node3": {GPUs: 4}},
		Queues: []test_utils.TestQueueBasic{{Name: "q0", DeservedGPUs: 8}},
		Jobs:   []*jobs_fake.TestJobBasic{job("small", 1, "node3", "node2"), job("large", 2, "node3", "node1"), pending},
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
			NumberOfCacheEvictions: 10, NumberOfPipelineActions: 10,
		}},
	}, gomock.NewController(t))

	consolidation.New().Execute(ssn)

	require.Equal(t, pod_status.Pipelined, ssn.ClusterInfo.PodGroupInfos["pending"].GetAllPodsMap()["pending-0"].Status)
	for _, name := range []common_info.PodGroupID{"small", "large"} {
		for _, task := range ssn.ClusterInfo.PodGroupInfos[name].GetAllPodsMap() {
			require.Contains(t, []pod_status.PodStatus{pod_status.Running, pod_status.Pipelined}, task.Status, task.Name)
		}
	}
}
