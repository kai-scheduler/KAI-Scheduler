// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package allocate_test

import (
	"testing"

	. "go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/integration_tests/integration_tests_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

const hostnameTopologyKey = "kubernetes.io/hostname"

// A pod that is terminating independently in the cluster (Releasing, not evicted by this
// session) stays in the inter-pod affinity index, exactly like upstream kube-scheduler, so
// allocate does not bind beside it while a required anti-affinity involves it. Its resources
// are already counted as releasing, so allocate pipelines onto the node instead, evaluating
// the anti-affinity as it will be once the pod is gone.
func TestAllocateWithRequiredAntiAffinityAgainstReleasingPods(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	for testNumber, testMetadata := range getAllocatePodAntiAffinityTestsMetadata() {
		t.Logf("Running test number: %v, test name: %v,", testNumber, testMetadata.TestTopologyBasic.Name)
		ssn := test_utils.BuildSession(testMetadata.TestTopologyBasic, controller)
		allocateAction := allocate.New()
		allocateAction.Execute(ssn)
		test_utils.MatchExpectedAndRealTasks(t, testNumber, testMetadata.TestTopologyBasic, ssn)
	}
}

func getAllocatePodAntiAffinityTestsMetadata() []integration_tests_utils.TestTopologyMetadata {
	preprocessLabels := map[string]string{"tier": "preprocess"}
	trainLabels := map[string]string{"tier": "train"}
	queues := []test_utils.TestQueueBasic{
		{Name: "queue0", DeservedGPUs: 4, GPUOverQuotaWeight: 1},
	}
	releasingJob := func(task *tasks_fake.TestTaskBasic) *jobs_fake.TestJobBasic {
		task.NodeName = "node0"
		task.State = pod_status.Releasing
		return &jobs_fake.TestJobBasic{
			Name:                "releasing_job0",
			RequiredGPUsPerTask: 1,
			Priority:            constants.PriorityTrainNumber,
			QueueName:           "queue0",
			Tasks:               []*tasks_fake.TestTaskBasic{task},
		}
	}
	pendingJob := func(task *tasks_fake.TestTaskBasic) *jobs_fake.TestJobBasic {
		task.State = pod_status.Pending
		return &jobs_fake.TestJobBasic{
			Name:                "pending_job0",
			RequiredGPUsPerTask: 1,
			Priority:            constants.PriorityTrainNumber,
			QueueName:           "queue0",
			Tasks:               []*tasks_fake.TestTaskBasic{task},
		}
	}
	node := func(gpus int) map[string]nodes_fake.TestNodeBasic {
		return map[string]nodes_fake.TestNodeBasic{
			"node0": {GPUs: gpus, Labels: map[string]string{hostnameTopologyKey: "node0"}},
		}
	}
	antiAffineToPreprocess := func() *tasks_fake.TestTaskBasic {
		return &tasks_fake.TestTaskBasic{
			PodAntiAffinitySelector:    preprocessLabels,
			PodAntiAffinityTopologyKey: hostnameTopologyKey,
		}
	}
	// Labelled tier=preprocess and carrying its own required anti-affinity against
	// tier=train, so the check is the symmetric "existing pod's anti-affinity" one.
	preprocessAntiAffineToTrain := func() *tasks_fake.TestTaskBasic {
		return &tasks_fake.TestTaskBasic{
			PodAffinityLabels:          preprocessLabels,
			PodAntiAffinitySelector:    trainLabels,
			PodAntiAffinityTopologyKey: hostnameTopologyKey,
		}
	}

	return []integration_tests_utils.TestTopologyMetadata{
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Idle GPU next to a releasing pod the pending pod is anti-affine to: pipeline, do not bind",
				Jobs: []*jobs_fake.TestJobBasic{
					releasingJob(&tasks_fake.TestTaskBasic{PodAffinityLabels: preprocessLabels}),
					pendingJob(antiAffineToPreprocess()),
				},
				Nodes:  node(2),
				Queues: queues,
				Mocks:  &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{NumberOfPipelineActions: 1}},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"releasing_job0": {GPUsRequired: 1, Status: pod_status.Releasing, NodeName: "node0"},
					"pending_job0":   {GPUsRequired: 1, Status: pod_status.Pipelined, NodeName: "node0"},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Only an independently terminating anti-affine pod blocks the node: pipeline onto it",
				Jobs: []*jobs_fake.TestJobBasic{
					releasingJob(&tasks_fake.TestTaskBasic{PodAffinityLabels: preprocessLabels}),
					pendingJob(antiAffineToPreprocess()),
				},
				Nodes:  node(1),
				Queues: queues,
				Mocks:  &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{NumberOfPipelineActions: 1}},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"releasing_job0": {GPUsRequired: 1, Status: pod_status.Releasing, NodeName: "node0"},
					"pending_job0":   {GPUsRequired: 1, Status: pod_status.Pipelined, NodeName: "node0"},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Idle GPU next to a releasing pod whose own anti-affinity excludes the pending pod: pipeline, do not bind",
				Jobs: []*jobs_fake.TestJobBasic{
					releasingJob(preprocessAntiAffineToTrain()),
					pendingJob(&tasks_fake.TestTaskBasic{PodAffinityLabels: trainLabels}),
				},
				Nodes:  node(2),
				Queues: queues,
				Mocks:  &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{NumberOfPipelineActions: 1}},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"releasing_job0": {GPUsRequired: 1, Status: pod_status.Releasing, NodeName: "node0"},
					"pending_job0":   {GPUsRequired: 1, Status: pod_status.Pipelined, NodeName: "node0"},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Only an independently terminating pod whose own anti-affinity excludes the pending pod blocks the node: pipeline onto it",
				Jobs: []*jobs_fake.TestJobBasic{
					releasingJob(preprocessAntiAffineToTrain()),
					pendingJob(&tasks_fake.TestTaskBasic{PodAffinityLabels: trainLabels}),
				},
				Nodes:  node(1),
				Queues: queues,
				Mocks:  &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{NumberOfPipelineActions: 1}},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"releasing_job0": {GPUsRequired: 1, Status: pod_status.Releasing, NodeName: "node0"},
					"pending_job0":   {GPUsRequired: 1, Status: pod_status.Pipelined, NodeName: "node0"},
				},
			},
		},
		{
			// Control: without anti-affinity the idle GPU is bound immediately.
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Idle GPU next to a releasing pod with no anti-affinity involved: bind",
				Jobs: []*jobs_fake.TestJobBasic{
					releasingJob(&tasks_fake.TestTaskBasic{PodAffinityLabels: preprocessLabels}),
					pendingJob(&tasks_fake.TestTaskBasic{}),
				},
				Nodes:  node(2),
				Queues: queues,
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{NumberOfCacheBinds: 1},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"releasing_job0": {GPUsRequired: 1, Status: pod_status.Releasing, NodeName: "node0"},
					"pending_job0":   {GPUsRequired: 1, Status: pod_status.Binding, NodeName: "node0"},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name:   "Whole-GPU pod waits while a fractional pod is terminating and the other GPU is reserved",
				Nodes:  node(2),
				Queues: []test_utils.TestQueueBasic{{Name: "queue0", DeservedGPUs: 2, GPUOverQuotaWeight: 1}},
				Mocks:  &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{NumberOfPipelineActions: 4, NumberOfCacheBinds: 1}},
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name: "terminating", RequiredGPUsPerTask: 0.5, QueueName: "queue0", Priority: constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Releasing, NodeName: "node0", GPUGroups: []string{"old"}, PodAffinityLabels: preprocessLabels}},
					},
					{
						Name: "gang", RequiredGPUsPerTask: 0.5, QueueName: "queue0", Priority: constants.PriorityInferenceNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{State: pod_status.Pending},
							{State: pod_status.Pending, PodAntiAffinitySelector: preprocessLabels, PodAntiAffinityTopologyKey: hostnameTopologyKey},
						},
					},
					// The CPU-only pod also waits for the terminating pod and is considered before the whole-GPU pod.
					{
						Name: "cpu", RequiredCPUsPerTask: 0.1, QueueName: "queue0", Priority: constants.PriorityBuildNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{State: pod_status.Pending, PodAntiAffinitySelector: preprocessLabels, PodAntiAffinityTopologyKey: hostnameTopologyKey},
						},
					},
					{
						Name: "whole", RequiredGPUsPerTask: 1, QueueName: "queue0", Priority: constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"whole": {GPUsRequired: 1, Status: pod_status.Pipelined, NodeName: "node0"},
				},
			},
		},
	}
}
