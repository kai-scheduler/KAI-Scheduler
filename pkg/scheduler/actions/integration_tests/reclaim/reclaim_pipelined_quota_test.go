// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf_util"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func TestReclaimPreservesRunningQuotaWithPipelinedPod(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	topology := test_utils.TestTopologyBasic{
		Name: "reclaim preserves a running pod within quota when another pod is pipelined",
		Nodes: map[string]nodes_fake.TestNodeBasic{
			"node-a": {GPUs: 8},
			"node-b": {GPUs: 8},
			// Spare capacity raises inference-a's fair share to 16 GPUs. Neither job can use it.
			"node-c": {GPUs: 8},
		},
		Queues: []test_utils.TestQueueBasic{
			{Name: "inference-a", DeservedGPUs: 8, GPUOverQuotaWeight: 1},
			{Name: "inference-b", DeservedGPUs: 8, GPUOverQuotaWeight: 1},
			{Name: "other"},
		},
		Jobs: []*jobs_fake.TestJobBasic{
			eightGPUJob("inference-a-running", "inference-a", "node-a", pod_status.Running, "node-a", "node-b"),
			eightGPUJob("inference-a-pending", "inference-a", "", pod_status.Pending, "node-a", "node-b"),
			eightGPUJob("inference-b", "inference-b", "", pod_status.Pending, "node-a"),
			eightGPUJob("other-terminating", "other", "node-b", pod_status.Releasing, "node-b"),
		},
		JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
			"other-terminating":   {GPUsRequired: 8, Status: pod_status.Releasing},
			"inference-a-pending": {GPUsRequired: 8, Status: pod_status.Pipelined, NodeName: "node-b"},
			"inference-a-running": {GPUsRequired: 8, Status: pod_status.Running, NodeName: "node-a"},
			"inference-b":         {GPUsRequired: 8, Status: pod_status.Pending},
		},
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
			NumberOfPipelineActions: 1,
		}},
	}
	ssn := test_utils.BuildSession(topology, gomock.NewController(t))

	actions, err := conf_util.GetActionsFromConfig(ssn.Config)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range actions {
		action.Execute(ssn)
		if action.Name() == framework.Allocate {
			test_utils.MatchExpectedAndRealTasks(t, 0, topology, ssn)
			allocated := ssn.QueueAllocatedResources(ssn.ClusterInfo.Queues["inference-a"]).GetGpusQuota()
			if allocated != 16 {
				t.Fatalf("expected allocation planning to count 16 GPUs after pipelining, got %v", allocated)
			}
		}
	}

	test_utils.MatchExpectedAndRealTasks(t, 1, topology, ssn)
}

func TestReclaimPrefersPipelinedVictimFromPreferredQueue(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	for _, tc := range []struct {
		name         string
		allowedNodes []string
		incomingNode string
		q2Status     pod_status.PodStatus
		q3Status     pod_status.PodStatus
	}{
		{
			name:         "uses the preferred queue's pipeline",
			allowedNodes: []string{"node-a", "node-b"},
			incomingNode: "node-a",
			q2Status:     pod_status.Releasing,
			q3Status:     pod_status.Running,
		},
		{
			name:         "falls back when the pipeline cannot help",
			allowedNodes: []string{"node-b"},
			incomingNode: "node-b",
			q2Status:     pod_status.Pipelined,
			q3Status:     pod_status.Releasing,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			topology := test_utils.TestTopologyBasic{
				Name: tc.name,
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-a": {GPUs: 8},
					"node-b": {GPUs: 8},
					// Spare capacity lets q2 and q3 borrow above their quota.
					"node-c": {GPUs: 8},
				},
				Queues: []test_utils.TestQueueBasic{
					{Name: "q1", DeservedGPUs: 8},
					// Both victim queues use 8 GPUs against a quota of 4. In reverse
					// queue order, the lower-priority queue is the preferred victim.
					{Name: "q2", DeservedGPUs: 4, GPUOverQuotaWeight: 1, Priority: ptr.To(10)},
					{Name: "q3", DeservedGPUs: 4, GPUOverQuotaWeight: 1, Priority: ptr.To(20)},
				},
				Jobs: []*jobs_fake.TestJobBasic{
					eightGPUJob("incoming", "q1", "", pod_status.Pending, tc.allowedNodes...),
					eightGPUJob("pipeline-victim", "q2", "", pod_status.Pending, "node-a"),
					eightGPUJob("terminating", "q2", "node-a", pod_status.Releasing),
					eightGPUJob("running-victim", "q3", "node-b", pod_status.Running, "node-b"),
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"incoming":        {GPUsRequired: 8, Status: pod_status.Pipelined, NodeName: tc.incomingNode},
					"pipeline-victim": {GPUsRequired: 8, Status: tc.q2Status, NodeName: "node-a"},
					"running-victim":  {GPUsRequired: 8, Status: tc.q3Status, NodeName: "node-b"},
				},
				Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
					NumberOfCacheEvictions:  1,
					NumberOfPipelineActions: 2,
				}},
			}
			ssn := test_utils.BuildSession(topology, gomock.NewController(t))
			statement := ssn.Statement()
			victim := ssn.ClusterInfo.PodGroupInfos["pipeline-victim"].GetAllPodsMap()["pipeline-victim-0"]
			require.NoError(t, statement.Pipeline(victim, "node-a", false))
			require.NoError(t, statement.Commit())

			reclaim.New().Execute(ssn)

			test_utils.MatchExpectedAndRealTasks(t, 0, topology, ssn)
		})
	}
}

func TestReclaimAcceptsMixedVictimsFromOverQuotaQueue(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	// The victim gang has 8 running GPUs against a quota of 4. The incoming
	// pod needs all 16 GPUs on node-a, so both members of the gang must move.
	incoming := eightGPUJob("incoming", "q1", "", pod_status.Pending, "node-a")
	incoming.RequiredGPUsPerTask = 16
	victim := eightGPUJob("mixed-victim", "q2", "node-a", pod_status.Running, "node-a")
	victim.Tasks = append(victim.Tasks, &tasks_fake.TestTaskBasic{
		State:             pod_status.Pending,
		NodeAffinityNames: []string{"node-a"},
	})
	topology := test_utils.TestTopologyBasic{
		Name: "reclaim accepts a running and a pipelined victim from the same over-quota gang",
		Nodes: map[string]nodes_fake.TestNodeBasic{
			"node-a": {GPUs: 16},
			// Spare capacity lets the victim queue borrow above its quota.
			"node-b": {GPUs: 16},
		},
		Queues: []test_utils.TestQueueBasic{
			{Name: "q1", DeservedGPUs: 16},
			{Name: "q2", DeservedGPUs: 4, GPUOverQuotaWeight: 1},
		},
		Jobs: []*jobs_fake.TestJobBasic{
			incoming,
			victim,
			eightGPUJob("terminating", "q2", "node-a", pod_status.Releasing),
		},
		JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
			"incoming":     {GPUsRequired: 16, Status: pod_status.Pipelined, NodeName: "node-a"},
			"mixed-victim": {GPUsRequired: 16, Status: pod_status.Releasing, NodeName: "node-a"},
		},
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
			NumberOfCacheEvictions:  2,
			NumberOfPipelineActions: 2,
		}},
	}
	ssn := test_utils.BuildSession(topology, gomock.NewController(t))
	statement := ssn.Statement()
	pipelined := ssn.ClusterInfo.PodGroupInfos["mixed-victim"].GetAllPodsMap()["mixed-victim-1"]
	require.NoError(t, statement.Pipeline(pipelined, "node-a", false))
	require.NoError(t, statement.Commit())

	reclaim.New().Execute(ssn)

	test_utils.MatchExpectedAndRealTasks(t, 0, topology, ssn)
}

func eightGPUJob(name, queue, node string, status pod_status.PodStatus, affinity ...string) *jobs_fake.TestJobBasic {
	return &jobs_fake.TestJobBasic{
		Name:                name,
		QueueName:           queue,
		RequiredGPUsPerTask: 8,
		Priority:            constants.PriorityTrainNumber,
		Tasks:               []*tasks_fake.TestTaskBasic{{NodeName: node, State: status, NodeAffinityNames: affinity}},
	}
}
