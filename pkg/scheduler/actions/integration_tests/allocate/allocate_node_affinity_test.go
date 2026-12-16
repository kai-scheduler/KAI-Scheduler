// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package allocate

import (
	"testing"

	. "go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/integration_tests/integration_tests_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf_util"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

const cachedLabel = "example.com/cached-model"

func TestNodeAffinityAllocation(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	integration_tests_utils.SetSchedulerActions()
	controller := NewController(t)
	defer controller.Finish()

	queues := []test_utils.TestQueueBasic{{Name: "queue-a", DeservedGPUs: 8}}
	warm := map[string]string{cachedLabel: "pinned"}

	// Without the plugin, pods land on node-1 (and node-2 for a gang); expected nodes differ from that.
	for testNumber, testData := range []integration_tests_utils.TestTopologyMetadata{
		{
			Name: "pod prefers the node matching its preferred term",
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{nodeAffinityPendingJob("job-a", 1, 1)},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {GPUs: 2},
					"node-2": {GPUs: 2, Labels: warm},
				},
				Queues: queues,
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-a": {NodeName: "node-2", GPUsRequired: 1, Status: pod_status.Running},
				},
				Mocks: nodeAffinityMocks(1),
			},
		},
		{
			Name: "gang prefers the nodes matching its preferred term",
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{nodeAffinityPendingJob("job-a", 2, 2)},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {GPUs: 2},
					"node-2": {GPUs: 2},
					"node-3": {GPUs: 2, Labels: warm},
					"node-4": {GPUs: 2, Labels: warm},
				},
				Queues: queues,
				TaskExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-a-0": {NodeName: "node-3", GPUsRequired: 2, Status: pod_status.Running},
					"job-a-1": {NodeName: "node-4", GPUsRequired: 2, Status: pod_status.Running},
				},
				Mocks: nodeAffinityMocks(2),
			},
		},
		{
			Name: "pod still schedules when no matching node fits",
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running-a",
						RequiredGPUsPerTask: 2,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue-a",
						Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node-2"}},
					},
					nodeAffinityPendingJob("job-a", 1, 1),
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {GPUs: 2},
					"node-2": {GPUs: 2, Labels: warm},
				},
				Queues: queues,
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running-a": {NodeName: "node-2", GPUsRequired: 2, Status: pod_status.Running},
					"job-a":     {NodeName: "node-1", GPUsRequired: 1, Status: pod_status.Running},
				},
				Mocks: nodeAffinityMocks(1),
			},
		},
	} {
		t.Run(testData.Name, func(t *testing.T) {
			integration_tests_utils.RunTest(t, testData, testNumber, controller)
		})
	}
}

func nodeAffinityPendingJob(name string, tasks int, gpusPerTask float64) *jobs_fake.TestJobBasic {
	term := v1.PreferredSchedulingTerm{
		Weight: 100,
		Preference: v1.NodeSelectorTerm{MatchExpressions: []v1.NodeSelectorRequirement{
			{Key: cachedLabel, Operator: v1.NodeSelectorOpIn, Values: []string{"pinned", "volatile"}},
		}},
	}
	job := &jobs_fake.TestJobBasic{
		Name:                name,
		RequiredGPUsPerTask: gpusPerTask,
		Priority:            constants.PriorityTrainNumber,
		QueueName:           "queue-a",
	}
	for range tasks {
		job.Tasks = append(job.Tasks, &tasks_fake.TestTaskBasic{
			State: pod_status.Pending, PreferredNodeAffinity: []v1.PreferredSchedulingTerm{term},
		})
	}
	return job
}

func nodeAffinityMocks(binds int) *test_utils.TestMock {
	config, err := conf_util.GetDefaultSchedulerConf()
	if err != nil {
		panic(err)
	}
	config.ScenarioSearchBudgets = nil
	config.Tiers[0].Plugins = append(config.Tiers[0].Plugins, conf.PluginOption{Name: "nodeaffinity"})
	return &test_utils.TestMock{
		CacheRequirements: &test_utils.CacheMocking{NumberOfCacheBinds: binds},
		SchedulerConf:     config,
	}
}
