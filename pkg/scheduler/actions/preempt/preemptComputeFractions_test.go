// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package preempt_test

import (
	"testing"

	. "go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/preempt"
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

func runningComputeJob(name string, priority int32, annotations map[string]string) *jobs_fake.TestJobBasic {
	return &jobs_fake.TestJobBasic{
		Name:              name,
		RequiredGpuMemory: 10,
		Priority:          priority,
		QueueName:         "queue0",
		Tasks: []*tasks_fake.TestTaskBasic{{
			NodeName: "node0", State: pod_status.Running, GPUGroups: []string{"0"}, Annotations: annotations,
		}},
	}
}

// The running set sums to exactly the capacity of the GPU, so a pending build pod fits only on
// the compute that preempted victims release. Memory is not the limit: the set uses 40 percent of it.
func TestPreemptComputeFractions(t *testing.T) {
	smSet := func() []*jobs_fake.TestJobBasic {
		return []*jobs_fake.TestJobBasic{
			runningComputeJob("memory_only", constants.PriorityTrainNumber-3, tasks_fake.ComputeAnnotations(computeSMSharing, "", "")),
			runningComputeJob("burst", constants.PriorityTrainNumber-2, tasks_fake.ComputeAnnotations(computeSMSharing, "2", "6")),
			runningComputeJob("fixed", constants.PriorityTrainNumber-1, tasks_fake.ComputeAnnotations(computeSMSharing, "3", "3")),
			runningComputeJob("unbounded", constants.PriorityTrainNumber, tasks_fake.ComputeAnnotations(computeSMSharing, "3", "")),
		}
	}
	tsSet := func() []*jobs_fake.TestJobBasic {
		return []*jobs_fake.TestJobBasic{
			runningComputeJob("memory_only", constants.PriorityTrainNumber-3, tasks_fake.ComputeAnnotations(computeTimeSlicing, "", "")),
			runningComputeJob("a", constants.PriorityTrainNumber-2, tasks_fake.ComputeAnnotations(computeTimeSlicing, "0.29", "")),
			runningComputeJob("b", constants.PriorityTrainNumber-1, tasks_fake.ComputeAnnotations(computeTimeSlicing, "0.4", "")),
			runningComputeJob("c", constants.PriorityTrainNumber, tasks_fake.ComputeAnnotations(computeTimeSlicing, "0.31", "")),
		}
	}
	pending := func(annotations map[string]string) *jobs_fake.TestJobBasic {
		return &jobs_fake.TestJobBasic{
			Name:              "pending_build",
			RequiredGpuMemory: 10,
			Priority:          constants.PriorityBuildNumber,
			QueueName:         "queue0",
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
			name: "sm-sharing: only compute-releasing victims are preempted", node: computeCapableNode(map[string]string{commonconstants.NvidiaGpuComputeChunks: "8"}),
			running: smSet(), pending: pending(tasks_fake.ComputeAnnotations(computeSMSharing, "2", "")),
			expected: map[string]test_utils.TestExpectedResultBasic{
				"memory_only": running, "burst": releasing, "fixed": running, "unbounded": running, "pending_build": pipelined,
			},
			evicts: 1,
		},
		{
			name: "sm-sharing: a request above the chunk count preempts nothing", node: computeCapableNode(map[string]string{commonconstants.NvidiaGpuComputeChunks: "8"}),
			running: smSet(), pending: pending(tasks_fake.ComputeAnnotations(computeSMSharing, "9", "")),
			expected: map[string]test_utils.TestExpectedResultBasic{
				"memory_only": running, "burst": running, "fixed": running, "unbounded": running, "pending_build": stillPending,
			},
		},
		{
			name: "time-slicing: only compute-releasing victims are preempted", node: computeCapableNode(nil),
			running: tsSet(), pending: pending(tasks_fake.ComputeAnnotations(computeTimeSlicing, "0.25", "")),
			expected: map[string]test_utils.TestExpectedResultBasic{
				"memory_only": running, "a": releasing, "b": running, "c": running, "pending_build": pipelined,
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
				Name:               tt.name,
				Jobs:               append(tt.running, tt.pending),
				Nodes:              map[string]nodes_fake.TestNodeBasic{"node0": tt.node},
				Queues:             []test_utils.TestQueueBasic{{Name: "queue0", DeservedGPUs: 1}},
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
			preempt.New().Execute(ssn)
			test_utils.MatchExpectedAndRealTasks(t, 0, topology, ssn)
		})
	}
}
