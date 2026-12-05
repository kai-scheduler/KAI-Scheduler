// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package consolidation_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	. "go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

const (
	zoneA = "zone-a"
	zoneB = "zone-b"
)

// Mirrors kai-scheduler/KAI-Scheduler#2893: whole-node gang jobs on nodes the preemptor cannot
// use must not be evicted, even though the solver could re-place them among their own nodes.
func TestConsolidationDoesNotEvictVictimsOnNodesThePreemptorCannotUse(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()

	ssn := test_utils.BuildSession(zoneTopology(), controller)
	consolidation.New().Execute(ssn)

	for _, task := range podGroup(ssn, "preemptor").GetAllPodsMap() {
		require.Equal(t, pod_status.Pipelined, task.Status, "preemptor task %s", task.Name)
		require.Contains(t, []string{"a0", "a1", "a2"}, task.NodeName)
	}
	movedInference := 0
	for _, name := range []string{"inference-1", "inference-2"} {
		for _, task := range podGroup(ssn, name).GetAllPodsMap() {
			if task.Status == pod_status.Pipelined {
				movedInference++
			}
		}
	}
	require.Positive(t, movedInference, "an inference pod in zone a must move to make room for the preemptor")
	for _, name := range []string{"victim-1", "victim-2"} {
		for _, task := range podGroup(ssn, name).GetAllPodsMap() {
			require.Equal(t, pod_status.Running, task.Status,
				"task %s sits on a node the preemptor cannot use and must not be evicted", task.Name)
		}
	}
}

func podGroup(ssn *framework.Session, name string) *podgroup_info.PodGroupInfo {
	return ssn.ClusterInfo.PodGroupInfos[common_info.PodGroupID(name)]
}

// zoneTopology builds 3 zone-a and 5 zone-b nodes of 2 GPUs each. Zone a has room for one of the
// preemptor's 2-GPU pods; the second needs a 1-GPU inference pod moved. Zone b holds two whole-node
// gang jobs and an empty node, so the solver could shuffle them without freeing anything in zone a.
// The gang jobs have the lowest priority, which puts them first in the victims order.
func zoneTopology() test_utils.TestTopologyBasic {
	nodes := map[string]nodes_fake.TestNodeBasic{}
	for i := range 3 {
		nodes[fmt.Sprintf("a%d", i)] = nodes_fake.TestNodeBasic{
			GPUs:   2,
			Labels: map[string]string{tasks_fake.NodeAffinityKey: zoneA},
		}
	}
	for i := range 5 {
		nodes[fmt.Sprintf("b%d", i)] = nodes_fake.TestNodeBasic{
			GPUs:   2,
			Labels: map[string]string{tasks_fake.NodeAffinityKey: zoneB},
		}
	}

	victimTasks := func(nodeNames ...string) []*tasks_fake.TestTaskBasic {
		var tasks []*tasks_fake.TestTaskBasic
		for _, nodeName := range nodeNames {
			tasks = append(tasks, &tasks_fake.TestTaskBasic{
				State:             pod_status.Running,
				NodeName:          nodeName,
				NodeAffinityNames: []string{zoneB},
			})
		}
		return tasks
	}

	return test_utils.TestTopologyBasic{
		Name: "consolidation with victims outside the preemptor's nodes",
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:                "victim-1",
				RequiredGPUsPerTask: 2,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "queue0",
				RootSubGroupSet:     jobs_fake.DefaultSubGroup(2),
				Tasks:               victimTasks("b0", "b1"),
			},
			{
				Name:                "victim-2",
				RequiredGPUsPerTask: 2,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "queue0",
				RootSubGroupSet:     jobs_fake.DefaultSubGroup(2),
				Tasks:               victimTasks("b2", "b3"),
			},
			{
				Name:                "inference-1",
				RequiredGPUsPerTask: 1,
				Priority:            constants.PriorityInteractivePreemptibleNumber,
				QueueName:           "queue0",
				Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "a1"}},
			},
			{
				Name:                "inference-2",
				RequiredGPUsPerTask: 1,
				Priority:            constants.PriorityInteractivePreemptibleNumber,
				QueueName:           "queue0",
				Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "a2"}},
			},
			{
				Name:                "preemptor",
				RequiredGPUsPerTask: 2,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "queue0",
				RootSubGroupSet:     jobs_fake.DefaultSubGroup(2),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending, NodeAffinityNames: []string{zoneA}},
					{State: pod_status.Pending, NodeAffinityNames: []string{zoneA}},
				},
			},
		},
		Nodes: nodes,
		Queues: []test_utils.TestQueueBasic{{
			Name:         "queue0",
			DeservedGPUs: 16,
		}},
		Mocks: &test_utils.TestMock{
			CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheBinds:      20,
				NumberOfCacheEvictions:  20,
				NumberOfPipelineActions: 20,
			},
		},
	}
}
