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
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

const (
	trainingPool  = "training-pool"
	inferencePool = "inference-pool"
)

// Whole-node gang jobs come first in the victims order, so every solved scenario holds them, yet
// moving them never frees room for the pending job: only moving an inference pod does.
func TestConsolidationEvictsOnlyTheVictimsItNeeds(t *testing.T) {
	for _, tc := range []struct {
		name string
		// pendingPool limits the pending job to the nodes the gang jobs are not on. Left empty,
		// every node can host it.
		pendingPool []string
		gangPool    []string
		spareNodes  int
	}{
		{
			// kai-scheduler/KAI-Scheduler#2893
			name:        "gang jobs on nodes the pending job cannot use",
			pendingPool: []string{inferencePool},
			gangPool:    []string{trainingPool},
			spareNodes:  1,
		},
		{
			name: "gang jobs on nodes the pending job can use",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			test_utils.InitTestingInfrastructure()
			controller := NewController(t)
			defer controller.Finish()

			ssn := test_utils.BuildSession(
				minimalVictimsTopology(tc.pendingPool, tc.gangPool, tc.spareNodes), controller)
			consolidation.New().Execute(ssn)

			tasksOf := func(jobName string) map[common_info.PodID]pod_status.PodStatus {
				statuses := map[common_info.PodID]pod_status.PodStatus{}
				for id, task := range ssn.ClusterInfo.PodGroupInfos[common_info.PodGroupID(jobName)].GetAllPodsMap() {
					statuses[id] = task.Status
				}
				return statuses
			}

			for task, status := range tasksOf("pending") {
				require.Equal(t, pod_status.Pipelined, status, "pending task %s", task)
			}
			movedInference := 0
			for _, name := range []string{"inference-1", "inference-2"} {
				for _, status := range tasksOf(name) {
					if status == pod_status.Pipelined {
						movedInference++
					}
				}
			}
			require.Equal(t, 1, movedInference, "moving one inference pod makes room for the pending job")
			for _, name := range []string{"gang-1", "gang-2"} {
				for task, status := range tasksOf(name) {
					require.Equal(t, pod_status.Running, status,
						"moving task %s frees nothing the pending job needs", task)
				}
			}
		})
	}
}

// minimalVictimsTopology builds 2-GPU nodes in two pools. The inference pool has one empty node
// and two nodes holding a 1-GPU inference pod each, so the 2x2-GPU pending job fits once one
// inference pod joins the other. The training pool holds two whole-node gang jobs and spareNodes
// empty nodes.
func minimalVictimsTopology(pendingPool, gangPool []string, spareNodes int) test_utils.TestTopologyBasic {
	nodes := map[string]nodes_fake.TestNodeBasic{}
	for i := range 3 {
		nodes[fmt.Sprintf("inference-node-%d", i)] = nodes_fake.TestNodeBasic{
			GPUs:   2,
			Labels: map[string]string{tasks_fake.NodeAffinityKey: inferencePool},
		}
	}
	for i := range 4 + spareNodes {
		nodes[fmt.Sprintf("training-node-%d", i)] = nodes_fake.TestNodeBasic{
			GPUs:   2,
			Labels: map[string]string{tasks_fake.NodeAffinityKey: trainingPool},
		}
	}

	gangJob := func(name string, nodeNames ...string) *jobs_fake.TestJobBasic {
		job := &jobs_fake.TestJobBasic{
			Name:                name,
			RequiredGPUsPerTask: 2,
			Priority:            constants.PriorityTrainNumber,
			QueueName:           "queue0",
			RootSubGroupSet:     jobs_fake.DefaultSubGroup(int32(len(nodeNames))),
		}
		for _, nodeName := range nodeNames {
			job.Tasks = append(job.Tasks, &tasks_fake.TestTaskBasic{
				State:             pod_status.Running,
				NodeName:          nodeName,
				NodeAffinityNames: gangPool,
			})
		}
		return job
	}
	// A higher priority than the gang jobs puts the inference pods after them in the victims order.
	inferenceJob := func(name, nodeName string) *jobs_fake.TestJobBasic {
		return &jobs_fake.TestJobBasic{
			Name:                name,
			RequiredGPUsPerTask: 1,
			Priority:            constants.PriorityInteractivePreemptibleNumber,
			QueueName:           "queue0",
			Tasks: []*tasks_fake.TestTaskBasic{{
				State:             pod_status.Running,
				NodeName:          nodeName,
				NodeAffinityNames: []string{inferencePool},
			}},
		}
	}

	return test_utils.TestTopologyBasic{
		Name: "consolidation with victims it does not need",
		Jobs: []*jobs_fake.TestJobBasic{
			gangJob("gang-1", "training-node-0", "training-node-1"),
			gangJob("gang-2", "training-node-2", "training-node-3"),
			inferenceJob("inference-1", "inference-node-1"),
			inferenceJob("inference-2", "inference-node-2"),
			{
				Name:                "pending",
				RequiredGPUsPerTask: 2,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "queue0",
				RootSubGroupSet:     jobs_fake.DefaultSubGroup(2),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending, NodeAffinityNames: pendingPool},
					{State: pod_status.Pending, NodeAffinityNames: pendingPool},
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
