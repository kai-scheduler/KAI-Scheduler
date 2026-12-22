// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim_test

import (
	"fmt"
	"testing"

	. "go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

// A single-pod reclaimer needs reclaimerGPUs on one node. The only victim is a
// single elastic PodGroup (minAvailable=1, e.g. a Deployment grouped into one
// PodGroup) whose 1-GPU pods fill every node. Freeing room on one node takes
// exactly reclaimerGPUs evictions on that node; evicting or relocating any other
// victim pod frees GPUs the reclaimer never uses.
func TestReclaimElasticVictimEvictsOnlyNodeLocalPods(t *testing.T) {
	tests := []struct {
		numNodes      int
		gpusPerNode   int
		reclaimerGPUs int
	}{
		{numNodes: 4, gpusPerNode: 2, reclaimerGPUs: 2},
		{numNodes: 16, gpusPerNode: 4, reclaimerGPUs: 2},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%d nodes x %d GPUs, reclaimer %d GPUs", tt.numNodes, tt.gpusPerNode, tt.reclaimerGPUs),
			func(t *testing.T) {
				runElasticNodeLocalReclaim(t, tt.numNodes, tt.gpusPerNode, tt.reclaimerGPUs)
			})
	}
}

func runElasticNodeLocalReclaim(t *testing.T, numNodes, gpusPerNode, reclaimerGPUs int) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	nodes := map[string]nodes_fake.TestNodeBasic{}
	for i := 0; i < numNodes; i++ {
		nodes[fmt.Sprintf("node%d", i)] = nodes_fake.TestNodeBasic{GPUs: gpusPerNode}
	}

	numVictims := numNodes * gpusPerNode
	var victimTasks []*tasks_fake.TestTaskBasic
	for i := 0; i < numVictims; i++ {
		victimTasks = append(victimTasks, &tasks_fake.TestTaskBasic{
			NodeName: fmt.Sprintf("node%d", i%numNodes),
			State:    pod_status.Running,
		})
	}

	topology := test_utils.TestTopologyBasic{
		Name: "single-pod reclaim from a cluster-wide elastic PodGroup evicts only node-local pods",
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:                "elastic-victim",
				RequiredGPUsPerTask: 1,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "victim-queue",
				RootSubGroupSet:     jobs_fake.DefaultSubGroup(1),
				Tasks:               victimTasks,
			},
			{
				Name:                "reclaimer",
				RequiredGPUsPerTask: float64(reclaimerGPUs),
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "reclaimer-queue",
				Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
			},
		},
		Nodes: nodes,
		Queues: []test_utils.TestQueueBasic{
			{Name: "victim-queue", DeservedGPUs: 0, GPUOverQuotaWeight: 1},
			{Name: "reclaimer-queue", DeservedGPUs: float64(reclaimerGPUs), GPUOverQuotaWeight: 1},
		},
		Mocks: &test_utils.TestMock{
			CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheBinds:      numVictims,
				NumberOfCacheEvictions:  numVictims,
				NumberOfPipelineActions: numVictims,
			},
		},
	}

	ssn := test_utils.BuildSession(topology, controller)
	reclaim.New().Execute(ssn)

	reclaimerStatus := pod_status.Pending
	reclaimerNode := ""
	evictedOnReclaimerNode := 0
	var disrupted []string
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		for _, task := range job.GetAllPodsMap() {
			if job.Name == "reclaimer" {
				reclaimerStatus = task.Status
				reclaimerNode = task.NodeName
			}
		}
	}
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		if job.Name != "elastic-victim" {
			continue
		}
		for _, task := range job.GetAllPodsMap() {
			switch task.Status {
			case pod_status.Releasing:
				disrupted = append(disrupted, fmt.Sprintf("%s evicted on %s", task.Name, task.NodeName))
				if task.NodeName == reclaimerNode {
					evictedOnReclaimerNode++
				}
			case pod_status.Pipelined:
				disrupted = append(disrupted, fmt.Sprintf("%s evicted and moved to %s", task.Name, task.NodeName))
			}
		}
	}

	if reclaimerStatus != pod_status.Pipelined {
		t.Fatalf("reclaimer status = %v, want %v", reclaimerStatus, pod_status.Pipelined)
	}
	if len(disrupted) != reclaimerGPUs || evictedOnReclaimerNode != reclaimerGPUs {
		t.Fatalf("reclaimer on %s needs %d GPUs: want %d victim pods evicted on %s, "+
			"got %d disrupted (%d on %s): %v",
			reclaimerNode, reclaimerGPUs, reclaimerGPUs, reclaimerNode,
			len(disrupted), evictedOnReclaimerNode, reclaimerNode, disrupted)
	}
}
