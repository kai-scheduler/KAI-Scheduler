// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package actions_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/preempt"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

// The second pod of the gang rejects the running pod in the whole rack, and there is only one rack. While the first
// pod is simulated alone, the running pod can still move. That must not carry over to the simulation of both.
func TestRunningPodIsNotMovedNextToAPodThatRejectsIt(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	for name, test := range map[string]struct {
		action        framework.Action
		runsOn        string
		running, gang pod_status.PodStatus
	}{
		"preempt evicts it for good":      {preempt.New(), "node0", pod_status.Releasing, pod_status.Pipelined},
		"consolidation leaves it running": {consolidation.New(), "node1", pod_status.Running, pod_status.Pending},
	} {
		t.Run(name, func(t *testing.T) {
			labels, rack := map[string]string{"app": "running"}, map[string]string{"rack": "rack0"}
			ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {GPUs: 1, Labels: rack},
					"node1": {GPUs: 2, Labels: rack},
				},
				Queues: []test_utils.TestQueueBasic{{Name: "queue0", GPUOverQuotaWeight: 1}},
				Jobs: []*jobs_fake.TestJobBasic{
					{Name: "running", QueueName: "queue0", Priority: 40, RequiredGPUsPerTask: 1, Tasks: []*tasks_fake.TestTaskBasic{
						{State: pod_status.Running, NodeName: test.runsOn, PodAffinityLabels: labels},
					}},
					{Name: "gang", QueueName: "queue0", Priority: 70, RequiredGPUsPerTask: 1, Tasks: []*tasks_fake.TestTaskBasic{
						{State: pod_status.Pending},
						{State: pod_status.Pending, PodAntiAffinitySelector: labels, PodAntiAffinityTopologyKey: "rack"},
					}},
				},
				Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
					NumberOfCacheEvictions: 1, NumberOfPipelineActions: 3,
				}},
			}, gomock.NewController(t))

			test.action.Execute(ssn)

			for job, expected := range map[string]pod_status.PodStatus{"running": test.running, "gang": test.gang} {
				for _, pod := range ssn.ClusterInfo.PodGroupInfos[common_info.PodGroupID(job)].GetAllPodsMap() {
					assert.Equal(t, expected.String(), pod.Status.String(), pod.Name)
				}
			}
		})
	}
}
