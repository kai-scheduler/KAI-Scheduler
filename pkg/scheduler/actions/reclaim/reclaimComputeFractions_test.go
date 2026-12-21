// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim_test

import (
	"testing"

	. "go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	commonconstants "github.com/kai-scheduler/api/constants"
	kaiv1common "github.com/kai-scheduler/api/kai/v1/common"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

const (
	computeSMSharing   = schedulingv1alpha2.GPUComputeSharingModeSMSharing
	computeTimeSlicing = schedulingv1alpha2.GPUComputeSharingModeTimeSlicing
)

func computeCapableNode(labels map[string]string) nodes_fake.TestNodeBasic {
	return nodes_fake.TestNodeBasic{
		GPUs:   1,
		Labels: labels,
		Conditions: &[]v1.NodeCondition{
			{Type: v1.NodeConditionType(commonconstants.NvFractionNodeReadyConditionType), Status: v1.ConditionTrue},
			{Type: v1.NodeConditionType(commonconstants.NvFractionNodeComputeReadyConditionType), Status: v1.ConditionTrue},
		},
	}
}

func runningComputeJob(name, queue string, priority int32, annotations map[string]string) *jobs_fake.TestJobBasic {
	return &jobs_fake.TestJobBasic{
		Name:              name,
		RequiredGpuMemory: 10,
		Priority:          priority,
		QueueName:         queue,
		Tasks: []*tasks_fake.TestTaskBasic{{
			NodeName: "node0", State: pod_status.Running, GPUGroups: []string{"0"}, Annotations: annotations,
		}},
	}
}

// The running set sums to exactly the capacity of the GPU, so a pending compute pod fits only on
// the compute that reclaimed victims release. Memory is not the limit: the set uses 40 percent of it.
func TestReclaimComputeFractions(t *testing.T) {
	smSet := func() []*jobs_fake.TestJobBasic {
		return []*jobs_fake.TestJobBasic{
			runningComputeJob("q0_memory_only", "queue0", constants.PriorityTrainNumber-3, tasks_fake.ComputeAnnotations(computeSMSharing, "", "")),
			runningComputeJob("q0_burst", "queue0", constants.PriorityTrainNumber-2, tasks_fake.ComputeAnnotations(computeSMSharing, "2", "6")),
			runningComputeJob("q0_fixed", "queue0", constants.PriorityTrainNumber-1, tasks_fake.ComputeAnnotations(computeSMSharing, "3", "3")),
			runningComputeJob("q0_unbounded", "queue0", constants.PriorityTrainNumber, tasks_fake.ComputeAnnotations(computeSMSharing, "3", "")),
		}
	}
	tsSet := func() []*jobs_fake.TestJobBasic {
		return []*jobs_fake.TestJobBasic{
			runningComputeJob("q0_memory_only", "queue0", constants.PriorityTrainNumber-3, tasks_fake.ComputeAnnotations(computeTimeSlicing, "", "")),
			runningComputeJob("q0_a", "queue0", constants.PriorityTrainNumber-2, tasks_fake.ComputeAnnotations(computeTimeSlicing, "0.29", "")),
			runningComputeJob("q0_b", "queue0", constants.PriorityTrainNumber-1, tasks_fake.ComputeAnnotations(computeTimeSlicing, "0.4", "")),
			runningComputeJob("q0_c", "queue0", constants.PriorityTrainNumber, tasks_fake.ComputeAnnotations(computeTimeSlicing, "0.31", "")),
		}
	}
	pending := func(annotations map[string]string) *jobs_fake.TestJobBasic {
		return &jobs_fake.TestJobBasic{
			Name:              "q1_pending",
			RequiredGpuMemory: 10,
			Priority:          constants.PriorityTrainNumber,
			QueueName:         "queue1",
			Tasks:             []*tasks_fake.TestTaskBasic{{State: pod_status.Pending, Annotations: annotations}},
		}
	}
	releasing := test_utils.TestExpectedResultBasic{Status: pod_status.Releasing, NodeName: "node0", DontValidateGPUGroup: true}
	running := test_utils.TestExpectedResultBasic{Status: pod_status.Running, NodeName: "node0", DontValidateGPUGroup: true}
	pipelined := test_utils.TestExpectedResultBasic{Status: pod_status.Pipelined, NodeName: "node0", DontValidateGPUGroup: true}
	stillPending := test_utils.TestExpectedResultBasic{Status: pod_status.Pending}

	tests := []struct {
		name     string
		node     nodes_fake.TestNodeBasic
		running  []*jobs_fake.TestJobBasic
		pending  *jobs_fake.TestJobBasic
		expected map[string]test_utils.TestExpectedResultBasic
		evicts   int
	}{
		{
			name: "sm-sharing: only compute-releasing victims are evicted", node: computeCapableNode(map[string]string{commonconstants.NvidiaGpuComputeChunks: "8"}),
			running: smSet(), pending: pending(tasks_fake.ComputeAnnotations(computeSMSharing, "2", "")),
			expected: map[string]test_utils.TestExpectedResultBasic{
				"q0_memory_only": running, "q0_burst": releasing, "q0_fixed": running, "q0_unbounded": running, "q1_pending": pipelined,
			},
			evicts: 1,
		},
		{
			name: "sm-sharing: a request above the chunk count reclaims nothing", node: computeCapableNode(map[string]string{commonconstants.NvidiaGpuComputeChunks: "8"}),
			running: smSet(), pending: pending(tasks_fake.ComputeAnnotations(computeSMSharing, "9", "")),
			expected: map[string]test_utils.TestExpectedResultBasic{
				"q0_memory_only": running, "q0_burst": running, "q0_fixed": running, "q0_unbounded": running, "q1_pending": stillPending,
			},
		},
		{
			name: "time-slicing: only compute-releasing victims are evicted", node: computeCapableNode(nil),
			running: tsSet(), pending: pending(tasks_fake.ComputeAnnotations(computeTimeSlicing, "0.25", "")),
			expected: map[string]test_utils.TestExpectedResultBasic{
				"q0_memory_only": running, "q0_a": releasing, "q0_b": running, "q0_c": running, "q1_pending": pipelined,
			},
			evicts: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			test_utils.InitTestingInfrastructure()
			controller := NewController(t)
			defer controller.Finish()
			defer gock.Off()

			topology := test_utils.TestTopologyBasic{
				Name:  tt.name,
				Jobs:  append(tt.running, tt.pending),
				Nodes: map[string]nodes_fake.TestNodeBasic{"node0": tt.node},
				Queues: []test_utils.TestQueueBasic{
					{Name: "queue0", DeservedGPUs: 0},
					{Name: "queue1", DeservedGPUs: 1},
				},
				JobExpectedResults: tt.expected,
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheEvictions:  tt.evicts,
						NumberOfPipelineActions: tt.evicts,
					},
				},
			}
			ssn := test_utils.BuildSession(topology, controller)
			ssn.SchedulerParams.GpuSharingMode = ptr.To(kaiv1common.GpuSharingModeNvFractions)
			reclaim.New().Execute(ssn)
			test_utils.MatchExpectedAndRealTasks(t, 0, topology, ssn)
		})
	}
}
