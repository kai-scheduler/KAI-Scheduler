// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package allocate_test

import (
	"testing"

	. "go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/integration_tests/integration_tests_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	kaiv1common "github.com/kai-scheduler/api/kai/v1/common"
)

func TestHandleMemoryGPUAllocation(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	testsMetadata := getMemoryGPUTestsMetadata()
	for testNumber, testMetadata := range testsMetadata {
		t.Logf("Running test %d: %s", testNumber, testMetadata.TestTopologyBasic.Name)

		ssn := test_utils.BuildSession(testMetadata.TestTopologyBasic, controller)
		allocateAction := allocate.New()
		allocateAction.Execute(ssn)

		test_utils.MatchExpectedAndRealTasks(t, testNumber, testMetadata.TestTopologyBasic, ssn)
	}
}

func getMemoryGPUTestsMetadata() []integration_tests_utils.TestTopologyMetadata {
	return []integration_tests_utils.TestTopologyMetadata{
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Non preemptible job requests gpu memory over deserved quota",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:              "pending_job-0",
						RequiredGpuMemory: 40,
						Priority:          constants.PriorityBuildNumber,
						QueueName:         "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Pending,
								GPUGroups: []string{"0"},
							},
							{
								State:     pod_status.Pending,
								GPUGroups: []string{"0"},
							},
							{
								State:     pod_status.Pending,
								GPUGroups: []string{"0"},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 1,
					},
				},
				// 3 tasks × 40 MiB ≈ 120 MiB, each gpu in the unitests is 100 MiB,
				// so the required 1.2 GPU-equivalents exceeds the queue's deserved quota of 1.
				// A non-preemptible job must not exceed deserved quota, so the
				// job-level capacity check blocks it (same as for fraction requests).
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"pending_job-0": {
						Status:       pod_status.Pending,
						GPUsAccepted: 0,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 0,
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Preemptible job requests gpu memory over queue limit",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:              "pending_job-0",
						RequiredGpuMemory: 40,
						Priority:          constants.PriorityTrainNumber,
						QueueName:         "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Pending,
								GPUGroups: []string{"0"},
							},
							{
								State:     pod_status.Pending,
								GPUGroups: []string{"0"},
							},
							{
								State:     pod_status.Pending,
								GPUGroups: []string{"0"},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:           "queue0",
						DeservedGPUs:   1,
						MaxAllowedGPUs: 1,
					},
				},
				// 3 tasks × 40 MiB ≈ 120 MiB, each gpu in the unitests is 100 MiB,
				// so the required 1.2 GPU-equivalents exceeds the queue's hard limit (MaxAllowed) of 1.
				// Even a preemptible job cannot exceed the limit, so the
				// job-level capacity check blocks it (same as for fraction requests).
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"pending_job-0": {
						Status:       pod_status.Pending,
						GPUsAccepted: 0,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 0,
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Basic request gpu by memory when cluster is empty",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:              "pending_job-0",
						RequiredGpuMemory: 50,
						Priority:          constants.PriorityBuildNumber,
						QueueName:         "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 1,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 1,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"pending_job-0": {
						NodeName:     "node0",
						GPUsAccepted: 0.5,
						Status:       pod_status.Binding,
						GPUGroups:    []string{"0"},
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 5,
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Pending job requests gpu memory while other job terminates",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                  "pending_job-0",
						RequiredGpuMemory:     50,
						RequiredMemoryPerTask: 1500,
						Priority:              constants.PriorityBuildNumber,
						QueueName:             "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Pending,
								GPUGroups: []string{"0"},
							},
						},
					},
					{
						Name:                  "running_job-0",
						RequiredMemoryPerTask: 1000,
						Priority:              constants.PriorityBuildNumber,
						QueueName:             "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Releasing,
								GPUGroups: []string{"0"},
								NodeName:  "node0",
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs:      1,
						CPUMemory: 2000,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 1,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"pending_job-0": {
						Status:         pod_status.Pipelined,
						MemoryRequired: 1500,
						GPUGroups:      []string{"0"},
					},
					"running_job-0": {
						Status:         pod_status.Releasing,
						GPUGroups:      []string{"0"},
						MemoryRequired: 1000,
						NodeName:       "node0",
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      0,
						NumberOfPipelineActions: 1,
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Pending job requests GPU memory, assigned to an already shared GPU device, memory resource cannot be allocated",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                  "pending_job-0",
						RequiredGpuMemory:     50,
						RequiredMemoryPerTask: 750,
						Priority:              constants.PriorityBuildNumber,
						QueueName:             "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Pending,
								GPUGroups: []string{"0"},
							},
						},
					},
					{
						Name:                  "running_job-0",
						RequiredMemoryPerTask: 1000,
						RequiredGpuMemory:     25,
						Priority:              constants.PriorityBuildNumber,
						QueueName:             "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Running,
								GPUGroups: []string{"0"},
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                  "running_job-1",
						RequiredMemoryPerTask: 500,
						Priority:              constants.PriorityBuildNumber,
						QueueName:             "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Releasing,
								GPUGroups: []string{"0"},
								NodeName:  "node0",
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs:      1,
						CPUMemory: 2000,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 1,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"pending_job-0": {
						Status:         pod_status.Pipelined,
						MemoryRequired: 750,
						GPUGroups:      []string{"0"},
					},
					"running_job-0": {
						Status:         pod_status.Running,
						GPUGroups:      []string{"0"},
						MemoryRequired: 1000,
						NodeName:       "node0",
					},
					"running_job-1": {
						Status:         pod_status.Releasing,
						GPUGroups:      []string{"0"},
						MemoryRequired: 500,
						NodeName:       "node0",
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      0,
						NumberOfPipelineActions: 1,
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Pending job requests gpu memory, new shared GPU device selected, memory cannot be allocated",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                  "pending_job-0",
						RequiredGpuMemory:     50,
						RequiredMemoryPerTask: 750,
						Priority:              constants.PriorityBuildNumber,
						QueueName:             "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Pending,
								GPUGroups: []string{"0"},
							},
						},
					},
					{
						Name:                  "running_job-0",
						RequiredMemoryPerTask: 1000,
						Priority:              constants.PriorityBuildNumber,
						QueueName:             "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Running,
								GPUGroups: []string{"0"},
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                  "running_job-1",
						RequiredMemoryPerTask: 500,
						Priority:              constants.PriorityBuildNumber,
						QueueName:             "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Releasing,
								GPUGroups: []string{"0"},
								NodeName:  "node0",
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs:      1,
						CPUMemory: 2000,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 1,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"pending_job-0": {
						Status:         pod_status.Pipelined,
						MemoryRequired: 750,
						GPUGroups:      []string{"0"},
					},
					"running_job-0": {
						Status:         pod_status.Running,
						GPUGroups:      []string{"0"},
						MemoryRequired: 1000,
						NodeName:       "node0",
					},
					"running_job-1": {
						Status:         pod_status.Releasing,
						GPUGroups:      []string{"0"},
						MemoryRequired: 500,
						NodeName:       "node0",
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      0,
						NumberOfPipelineActions: 1,
					},
				},
			},
		},
		{
			// 3 nodes with different GPU memory sizes per GPU.
			// running-job takes all 2 GPUs of node-large (2000 MiB/GPU, the largest).
			// pending-job requests 350 MiB and cannot be scheduled:
			//   - node-small (400 MiB): 350/400 = 0.875 > 0.5 deserved → overlimit
			//   - node-medium (600 MiB): 350/600 ≈ 0.583 > 0.5 → overlimit
			//   - node-large (2000 MiB): 350/2000 = 0.175 < 0.5 → NOT overlimit, but full
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "pending job requests gpu memory - overlimit on available nodes, not overlimit on full largest-memory node",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running-job",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "node-large",
								State:    pod_status.Running,
							},
							{
								NodeName: "node-large",
								State:    pod_status.Running,
							},
						},
					},
					{
						Name:              "pending-job",
						RequiredGpuMemory: 350,
						Priority:          constants.PriorityBuildNumber,
						QueueName:         "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node-small": {
						GPUs:      1,
						GPUMemory: 400,
					},
					"node-medium": {
						GPUs:      1,
						GPUMemory: 600,
					},
					"node-large": {
						GPUs:      2,
						GPUMemory: 2000,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 0.5,
					},
					{
						Name:         "queue1",
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running-job": {
						NodeName:     "node-large",
						GPUsRequired: 2,
						Status:       pod_status.Running,
					},
					"pending-job": {
						Status: pod_status.Pending,
						ExpectedErrorMessage: "\nPodSchedulingErrors.\nResources were not found for pod /pending-job-0 due to: " +
							"no nodes with enough resources were found: " +
							"1 node does not have enough capacity. Reason: NonPreemptibleOverQuota, Details: " +
							"Non-preemptible workload is over quota. Workload requested 0.59 GPUs, but queue0 quota is 0.5 GPUs, " +
							"while 0 GPUs are already allocated for non-preemptible pods. Use a preemptible workload to go over quota.. \n" +
							"1 node does not have enough capacity. Reason: NonPreemptibleOverQuota, Details: " +
							"Non-preemptible workload is over quota. Workload requested 0.88 GPUs, but queue0 quota is 0.5 GPUs, " +
							"while 0 GPUs are already allocated for non-preemptible pods. Use a preemptible workload to go over quota...",
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 0,
					},
				},
			},
		},
		{
			// A task requesting 2 GPU-memory devices (2×60 MiB) needs 1.2 GPU-fraction units
			// (2 × 60/100). With DeservedGPUs=1 the job must stay pending.
			//
			// IsJobOverQueueCapacity always passes (ResReqVector[GPU]=0 for memory requests).
			// IsTaskAllocationOnNodeOverCapacity is the only gate, via GetRequiredInitQuota.
			//
			// Bug: GetRequiredInitQuota returns per-device fraction (0.6) instead of total
			// (1.2 = 2 × 0.6), so the check sees 0+0.6=0.6 < 1 → wrongly schedulable.
			// The node has 2 GPUs so the physical fit check would also pass (each device gets
			// its own GPU), meaning only the quota check can block this job.
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "2-device GPU memory job blocked by non-preemptible quota",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                                "pending_job",
						RequiredGpuMemory:                   60,
						RequiredMultiFractionDevicesPerTask: ptr.To(uint64(2)),
						Priority:                            constants.PriorityBuildNumber,
						QueueName:                           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs:      2,
						GPUMemory: 100,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 1,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"pending_job": {
						GPUsAccepted: 0,
						Status:       pod_status.Pending,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 0,
					},
				},
			},
		},
		{
			// The binder gives these pods 74760 (52%) + 8626 (6%) + 61821 (43%) = 145207 MiB. Rounding up only
			// the running pods or only the pending one would still let them share the device.
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "pending job requests gpu memory - does not fit on the shared gpu when requests are rounded up",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:              "running_job-0",
						RequiredGpuMemory: 73728,
						Priority:          constants.PriorityTrainNumber,
						QueueName:         "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Running,
								GPUGroups: []string{"0"},
								NodeName:  "node0",
							},
						},
					},
					{
						Name:              "running_job-1",
						RequiredGpuMemory: 8192,
						Priority:          constants.PriorityTrainNumber,
						QueueName:         "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Running,
								GPUGroups: []string{"0"},
								NodeName:  "node0",
							},
						},
					},
					{
						Name:              "pending_job-0",
						RequiredGpuMemory: 60385,
						Priority:          constants.PriorityTrainNumber,
						QueueName:         "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs:      1,
						GPUMemory: 143771,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"pending_job-0": {
						Status: pod_status.Pending,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 0,
					},
				},
			},
		},
		{
			// 2 MiB less is 42%, which brings the total to 143769 MiB.
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "pending job requests gpu memory - fits on the shared gpu when requests are rounded up",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:              "running_job-0",
						RequiredGpuMemory: 73728,
						Priority:          constants.PriorityTrainNumber,
						QueueName:         "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Running,
								GPUGroups: []string{"0"},
								NodeName:  "node0",
							},
						},
					},
					{
						Name:              "running_job-1",
						RequiredGpuMemory: 8192,
						Priority:          constants.PriorityTrainNumber,
						QueueName:         "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Running,
								GPUGroups: []string{"0"},
								NodeName:  "node0",
							},
						},
					},
					{
						Name:              "pending_job-0",
						RequiredGpuMemory: 60383,
						Priority:          constants.PriorityTrainNumber,
						QueueName:         "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs:      1,
						GPUMemory: 143771,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job-0": {
						NodeName:  "node0",
						Status:    pod_status.Running,
						GPUGroups: []string{"0"},
					},
					"pending_job-0": {
						NodeName:     "node0",
						GPUsAccepted: 0.42,
						Status:       pod_status.Binding,
						GPUGroups:    []string{"0"},
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 1,
					},
				},
			},
		},
		{
			// The binder keeps both requests, which add up to exactly one device.
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name:           "pending job requests gpu memory - fits on the shared gpu in NvFractions mode",
				GpuSharingMode: ptr.To(kaiv1common.GpuSharingModeNvFractions),
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:              "running_job-0",
						RequiredGpuMemory: 45000,
						Priority:          constants.PriorityTrainNumber,
						QueueName:         "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Running,
								GPUGroups: []string{"0"},
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                "running_job-1",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:    pod_status.Running,
								NodeName: "node0",
							},
						},
					},
					{
						Name:              "pending_job-0",
						RequiredGpuMemory: 36920,
						Priority:          constants.PriorityTrainNumber,
						QueueName:         "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs:      2,
						GPUMemory: 81920,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 3,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job-0": {
						NodeName:  "node0",
						Status:    pod_status.Running,
						GPUGroups: []string{"0"},
					},
					"pending_job-0": {
						NodeName:     "node0",
						GPUsAccepted: 0.46,
						Status:       pod_status.Binding,
						GPUGroups:    []string{"0"},
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 1,
					},
				},
			},
		},
		{
			// HAMi-core limits the same pods to 45056 (55%) + 37683 (46%) = 82739 MiB.
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name:           "pending job requests gpu memory - does not fit on the shared gpu in HamiCore mode",
				GpuSharingMode: ptr.To(kaiv1common.GpuSharingModeHamiCore),
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:              "running_job-0",
						RequiredGpuMemory: 45000,
						Priority:          constants.PriorityTrainNumber,
						QueueName:         "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Running,
								GPUGroups: []string{"0"},
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                "running_job-1",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:    pod_status.Running,
								NodeName: "node0",
							},
						},
					},
					{
						Name:              "pending_job-0",
						RequiredGpuMemory: 36920,
						Priority:          constants.PriorityTrainNumber,
						QueueName:         "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs:      2,
						GPUMemory: 81920,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 3,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"pending_job-0": {
						Status: pod_status.Pending,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 0,
					},
				},
			},
		},
	}
}

func TestGpuMemoryPerDeviceCapacity(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	tests := []struct {
		name      string
		devices   uint64
		memoryMiB uint64
		expected  test_utils.TestExpectedResultBasic
		binds     int
	}{
		{
			name: "one device requesting 80 GiB", devices: 1, memoryMiB: 80 * 1024,
			expected: test_utils.TestExpectedResultBasic{Status: pod_status.Pending},
		},
		{
			name: "two devices requesting 80 GiB each", devices: 2, memoryMiB: 80 * 1024,
			expected: test_utils.TestExpectedResultBasic{Status: pod_status.Pending},
		},
		{
			name: "two devices requesting 40 GiB each", devices: 2, memoryMiB: 40 * 1024,
			expected: test_utils.TestExpectedResultBasic{
				NodeName: "node0", Status: pod_status.Binding, GPUsAccepted: 2, DontValidateGPUGroup: true,
			},
			binds: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			controller := NewController(t)
			defer controller.Finish()
			defer gock.Off()

			topology := test_utils.TestTopologyBasic{
				Name: t.Name(),
				Jobs: []*jobs_fake.TestJobBasic{{
					Name:                                "pending_job",
					RequiredGpuMemory:                   tc.memoryMiB,
					RequiredMultiFractionDevicesPerTask: ptr.To(tc.devices),
					Priority:                            constants.PriorityBuildNumber,
					QueueName:                           "queue0",
					Tasks:                               []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
				}},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {GPUs: 4, GPUMemory: 40 * 1024},
				},
				Queues:             []test_utils.TestQueueBasic{{Name: "queue0", DeservedGPUs: 8}},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{"pending_job": tc.expected},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{NumberOfCacheBinds: tc.binds},
				},
			}
			ssn := test_utils.BuildSession(topology, controller)
			allocate.New().Execute(ssn)
			test_utils.MatchExpectedAndRealTasks(t, 0, topology, ssn)
		})
	}
}
