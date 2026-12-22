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

func TestReclaimIgnoresIdleGPUsOnCordonedNodes(t *testing.T) {
	defer gock.Off()

	test_utils.InitTestingInfrastructure()
	const numNodes = 10
	nodes := map[string]nodes_fake.TestNodeBasic{
		"cordoned-node": {GPUs: 8, Unschedulable: true},
	}
	var jobs []*jobs_fake.TestJobBasic
	for i := 0; i < numNodes; i++ {
		nodeName := fmt.Sprintf("node%d", i)
		nodes[nodeName] = nodes_fake.TestNodeBasic{GPUs: 8}
		// Reclaim may evict the one-GPU victim but not the reclaimer queue's own seven GPUs, so no
		// node can free room for the reclaimer.
		jobs = append(jobs,
			&jobs_fake.TestJobBasic{
				Name:                fmt.Sprintf("victim-%d", i),
				RequiredGPUsPerTask: 1,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "queue-0",
				Tasks:               []*tasks_fake.TestTaskBasic{{NodeName: nodeName, State: pod_status.Running}},
			},
			&jobs_fake.TestJobBasic{
				Name:                fmt.Sprintf("reclaimer-queue-job-%d", i),
				RequiredGPUsPerTask: 7,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "queue-1",
				Tasks:               []*tasks_fake.TestTaskBasic{{NodeName: nodeName, State: pod_status.Running}},
			},
		)
	}
	jobs = append(jobs, &jobs_fake.TestJobBasic{
		Name:                "reclaimer",
		RequiredGPUsPerTask: 8,
		Priority:            constants.PriorityTrainNumber,
		QueueName:           "queue-1",
		Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
	})
	topology := test_utils.TestTopologyBasic{
		Name:  "idle GPUs only on a cordoned node",
		Jobs:  jobs,
		Nodes: nodes,
		Queues: []test_utils.TestQueueBasic{
			{Name: "queue-0", DeservedGPUs: 0},
			{Name: "queue-1", DeservedGPUs: numNodes*7 + 8},
		},
		// The mocked cache expects no eviction.
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{}},
	}
	simulatedBefore := reclaimScenarioStateTotals(t, "simulated")["simulated"]

	controller := NewController(t)
	ssn := test_utils.BuildSession(topology, controller)
	reclaim.New().Execute(ssn)
	controller.Finish()

	// With the cordoned node's GPUs counted, the idle GPU filter passed and every victim's
	// scenario was simulated.
	require.Zero(t, reclaimScenarioStateTotals(t, "simulated")["simulated"]-simulatedBefore)
}
