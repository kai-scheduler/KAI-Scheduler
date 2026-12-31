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

func TestTaintTolerationAllocation(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	integration_tests_utils.SetSchedulerActions()
	controller := NewController(t)
	defer controller.Finish()

	queues := []test_utils.TestQueueBasic{{Name: "queue-a", DeservedGPUs: 4}}

	// Without the plugin, pods land on node-1; the expected nodes are chosen to differ from that.
	for testNumber, testData := range []integration_tests_utils.TestTopologyMetadata{
		{
			Name: "pod prefers an untainted node when both fit",
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{taintTolerationPendingJob("job-a")},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {GPUs: 2, Taints: preferNoScheduleTaints("a")},
					"node-2": {GPUs: 2},
				},
				Queues: queues,
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-a": {NodeName: "node-2", GPUsRequired: 1, Status: pod_status.Running},
				},
				Mocks: taintTolerationMocks(1),
			},
		},
		{
			Name: "pod prefers the node with fewer intolerable taints",
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{taintTolerationPendingJob("job-a")},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {GPUs: 2, Taints: preferNoScheduleTaints("a", "b")},
					"node-2": {GPUs: 2, Taints: preferNoScheduleTaints("a")},
				},
				Queues: queues,
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"job-a": {NodeName: "node-2", GPUsRequired: 1, Status: pod_status.Running},
				},
				Mocks: taintTolerationMocks(1),
			},
		},
		{
			Name: "pod uses a tainted node when it is the only one that fits",
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running-a",
						RequiredGPUsPerTask: 2,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue-a",
						Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node-1"}},
					},
					taintTolerationPendingJob("job-a"),
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-1": {GPUs: 2},
					"node-2": {GPUs: 2, Taints: preferNoScheduleTaints("a")},
				},
				Queues: queues,
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running-a": {NodeName: "node-1", GPUsRequired: 2, Status: pod_status.Running},
					"job-a":     {NodeName: "node-2", GPUsRequired: 1, Status: pod_status.Running},
				},
				Mocks: taintTolerationMocks(1),
			},
		},
	} {
		t.Run(testData.Name, func(t *testing.T) {
			integration_tests_utils.RunTest(t, testData, testNumber, controller)
		})
	}
}

func taintTolerationPendingJob(name string) *jobs_fake.TestJobBasic {
	return &jobs_fake.TestJobBasic{
		Name:                name,
		RequiredGPUsPerTask: 1,
		Priority:            constants.PriorityTrainNumber,
		QueueName:           "queue-a",
		Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
	}
}

func preferNoScheduleTaints(keys ...string) []v1.Taint {
	taints := make([]v1.Taint, 0, len(keys))
	for _, key := range keys {
		taints = append(taints, v1.Taint{Key: key, Value: "true", Effect: v1.TaintEffectPreferNoSchedule})
	}
	return taints
}

func taintTolerationMocks(binds int) *test_utils.TestMock {
	config, err := conf_util.GetDefaultSchedulerConf()
	if err != nil {
		panic(err)
	}
	config.ScenarioSearchBudgets = nil
	config.Tiers[0].Plugins = append(config.Tiers[0].Plugins, conf.PluginOption{Name: "tainttoleration"})
	return &test_utils.TestMock{
		CacheRequirements: &test_utils.CacheMocking{NumberOfCacheBinds: binds},
		SchedulerConf:     config,
	}
}
