// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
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

const placementCPUFullNode = "node-cpu-full"

func TestReclaimSkipsNodesNoPendingTaskMayRunOn(t *testing.T) {
	defer gock.Off()

	test_utils.InitTestingInfrastructure()
	topology := buildPlacementReclaimTopology(20)
	action := reclaim.New()
	simulatedBefore := reclaimScenarioStateTotals(t, "simulated")["simulated"]

	// The mocked cache expects no eviction: no victim runs on a node the pending pod may run on.
	controller := NewController(t)
	ssn := test_utils.BuildSession(topology, controller)
	action.Execute(ssn)
	controller.Finish()

	// Only the scenario that evicts nothing is left to simulate.
	simulated := reclaimScenarioStateTotals(t, "simulated")["simulated"] - simulatedBefore
	require.LessOrEqual(t, simulated, float64(1))
}

func BenchmarkReclaimVictimsOutsideThePendingPodsNodes_100Node(b *testing.B) {
	defer gock.Off()

	test_utils.InitTestingInfrastructure()
	topology := buildPlacementReclaimTopology(100)
	action := reclaim.New()
	before := reclaimScenarioStateTotals(b, "simulated")

	for b.Loop() {
		controller := NewController(b)
		ssn := test_utils.BuildSession(topology, controller)
		action.Execute(ssn)
		controller.Finish()
	}

	after := reclaimScenarioStateTotals(b, "simulated")
	b.ReportMetric((after["simulated"]-before["simulated"])/float64(b.N), "simulated/op")
}

// buildPlacementReclaimTopology lets the pending one-GPU pod of queue-1 run only on the first half of the nodes,
// which queue-1's own pods fill, so reclaim can evict nothing there. One-GPU victims of queue-0, which has no
// deserved share, fill the other half. One more node in the pod's pool has idle GPUs but no free CPU: it lets the
// accumulated filters pass, so the search starts.
func buildPlacementReclaimTopology(numNodes int) test_utils.TestTopologyBasic {
	const gpusPerNode = 8
	poolSize := numNodes / 2

	nodes := make(map[string]nodes_fake.TestNodeBasic, numNodes+1)
	var jobs []*jobs_fake.TestJobBasic
	var poolNodes []string
	for i := 0; i < numNodes; i++ {
		nodeName := fmt.Sprintf("node%d", i)
		nodes[nodeName] = nodes_fake.TestNodeBasic{GPUs: gpusPerNode}
		if i < poolSize {
			poolNodes = append(poolNodes, nodeName)
			jobs = append(jobs, &jobs_fake.TestJobBasic{
				Name:                fmt.Sprintf("pool-job-%d", i),
				RequiredGPUsPerTask: gpusPerNode,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "queue-1",
				Tasks:               []*tasks_fake.TestTaskBasic{{NodeName: nodeName, State: pod_status.Running}},
			})
			continue
		}
		for gpu := 0; gpu < gpusPerNode; gpu++ {
			jobs = append(jobs, &jobs_fake.TestJobBasic{
				Name:                fmt.Sprintf("victim-job-%d-%d", i, gpu),
				RequiredGPUsPerTask: 1,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "queue-0",
				Tasks:               []*tasks_fake.TestTaskBasic{{NodeName: nodeName, State: pod_status.Running}},
			})
		}
	}

	nodes[placementCPUFullNode] = nodes_fake.TestNodeBasic{GPUs: gpusPerNode, CPUMillis: 1}
	poolNodes = append(poolNodes, placementCPUFullNode)
	jobs = append(jobs,
		&jobs_fake.TestJobBasic{
			Name:                "cpu-only-job",
			RequiredCPUsPerTask: 1,
			Priority:            constants.PriorityTrainNumber,
			QueueName:           "queue-1",
			Tasks:               []*tasks_fake.TestTaskBasic{{NodeName: placementCPUFullNode, State: pod_status.Running}},
		},
		&jobs_fake.TestJobBasic{
			Name:                "pending-job",
			RequiredGPUsPerTask: 1,
			RequiredCPUsPerTask: 1,
			Priority:            constants.PriorityTrainNumber,
			QueueName:           "queue-1",
			Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Pending, NodeAffinityNames: poolNodes}},
		},
	)

	return test_utils.TestTopologyBasic{
		Name:  "victims outside the pending pod's nodes",
		Jobs:  jobs,
		Nodes: nodes,
		Queues: []test_utils.TestQueueBasic{
			{Name: "queue-0", DeservedGPUs: 0, GPUOverQuotaWeight: 0},
			{Name: "queue-1", DeservedGPUs: float64((poolSize + 2) * gpusPerNode), GPUOverQuotaWeight: 0},
		},
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{}},
	}
}
