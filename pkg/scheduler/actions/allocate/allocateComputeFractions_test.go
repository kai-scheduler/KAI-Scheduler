// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package allocate_test

import (
	"strings"
	"testing"

	. "go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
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

func runningComputeJob(name string, annotations map[string]string) *jobs_fake.TestJobBasic {
	return &jobs_fake.TestJobBasic{
		Name:              name,
		RequiredGpuMemory: 10,
		Priority:          constants.PriorityTrainNumber,
		QueueName:         "queue0",
		Tasks: []*tasks_fake.TestTaskBasic{{
			NodeName: "node0", State: pod_status.Running, GPUGroups: []string{"0"}, Annotations: annotations,
		}},
	}
}

func pendingComputeJob(name string, annotations map[string]string) *jobs_fake.TestJobBasic {
	return &jobs_fake.TestJobBasic{
		Name:              name,
		RequiredGpuMemory: 10,
		Priority:          constants.PriorityTrainNumber,
		QueueName:         "queue0",
		Tasks:             []*tasks_fake.TestTaskBasic{{State: pod_status.Pending, Annotations: annotations}},
	}
}

// The running set sums to exactly the capacity of the GPU: eight chunks, or one hundred percent.
func TestComputeFractionAllocationAgainstLedger(t *testing.T) {
	smSet := []*jobs_fake.TestJobBasic{
		runningComputeJob("fixed", tasks_fake.ComputeAnnotations(computeSMSharing, "3", "3")),
		runningComputeJob("burst", tasks_fake.ComputeAnnotations(computeSMSharing, "2", "6")),
		runningComputeJob("unbounded", tasks_fake.ComputeAnnotations(computeSMSharing, "3", "")),
		runningComputeJob("memory-only", tasks_fake.ComputeAnnotations(computeSMSharing, "", "")),
	}
	tsSet := []*jobs_fake.TestJobBasic{
		runningComputeJob("a", tasks_fake.ComputeAnnotations(computeTimeSlicing, "0.29", "")),
		runningComputeJob("b", tasks_fake.ComputeAnnotations(computeTimeSlicing, "0.4", "")),
		runningComputeJob("c", tasks_fake.ComputeAnnotations(computeTimeSlicing, "0.31", "")),
		runningComputeJob("memory-only", tasks_fake.ComputeAnnotations(computeTimeSlicing, "", "")),
	}
	smNode := computeCapableNode(map[string]string{commonconstants.NvidiaGpuComputeChunks: "8"})
	tsNode := computeCapableNode(nil)

	tests := []struct {
		name          string
		node          nodes_fake.TestNodeBasic
		running       []*jobs_fake.TestJobBasic
		withoutJob    string
		pending       *jobs_fake.TestJobBasic
		expectedBind  bool
		expectedError string
	}{
		{
			name: "sm-sharing: a full GPU takes no further compute pod", node: smNode, running: smSet,
			pending:       pendingComputeJob("pending", tasks_fake.ComputeAnnotations(computeSMSharing, "1", "")),
			expectedError: "node node0 has no GPU with 1 free compute chunks",
		},
		{
			name: "sm-sharing: a full GPU takes no further bursting pod", node: smNode, running: smSet,
			pending:       pendingComputeJob("pending", tasks_fake.ComputeAnnotations(computeSMSharing, "1", "8")),
			expectedError: "node node0 has no GPU with 1 free compute chunks",
		},
		{
			name: "sm-sharing: a full GPU still takes a memory-only pod", node: smNode, running: smSet,
			pending:      pendingComputeJob("pending", tasks_fake.ComputeAnnotations(computeSMSharing, "", "")),
			expectedBind: true,
		},
		{
			name: "sm-sharing: the last three free chunks fit a three chunk pod", node: smNode, running: smSet, withoutJob: "unbounded",
			pending:      pendingComputeJob("pending", tasks_fake.ComputeAnnotations(computeSMSharing, "3", "")),
			expectedBind: true,
		},
		{
			name: "sm-sharing: three free chunks, one short", node: smNode, running: smSet, withoutJob: "unbounded",
			pending:       pendingComputeJob("pending", tasks_fake.ComputeAnnotations(computeSMSharing, "4", "")),
			expectedError: "node node0 has no GPU with 4 free compute chunks",
		},
		{
			name: "sm-sharing: a request above the chunk count is a pending reason", node: smNode,
			pending:       pendingComputeJob("pending", tasks_fake.ComputeAnnotations(computeSMSharing, "9", "")),
			expectedError: "node node0 has no GPU with 9 free compute chunks",
		},
		{
			name: "time-slicing: a full GPU takes no further compute pod", node: tsNode, running: tsSet,
			pending:       pendingComputeJob("pending", tasks_fake.ComputeAnnotations(computeTimeSlicing, "0.01", "")),
			expectedError: "node node0 has no GPU with 1% free compute",
		},
		{
			name: "time-slicing: a full GPU still takes a memory-only pod", node: tsNode, running: tsSet,
			pending:      pendingComputeJob("pending", tasks_fake.ComputeAnnotations(computeTimeSlicing, "", "")),
			expectedBind: true,
		},
		{
			name: "time-slicing: the last share fits exactly", node: tsNode, running: tsSet, withoutJob: "c",
			pending:      pendingComputeJob("pending", tasks_fake.ComputeAnnotations(computeTimeSlicing, "0.31", "")),
			expectedBind: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			test_utils.InitTestingInfrastructure()
			controller := NewController(t)
			defer controller.Finish()
			defer gock.Off()

			jobs := []*jobs_fake.TestJobBasic{tt.pending}
			expected := map[string]test_utils.TestExpectedResultBasic{}
			for _, running := range tt.running {
				if running.Name == tt.withoutJob {
					continue
				}
				jobs = append(jobs, running)
				expected[running.Name] = test_utils.TestExpectedResultBasic{
					Status: pod_status.Running, NodeName: "node0", DontValidateGPUGroup: true,
				}
			}
			binds := 0
			expected["pending"] = test_utils.TestExpectedResultBasic{
				Status: pod_status.Pending, ExpectedErrorMessage: expectedJobMessage(tt.expectedError),
			}
			if tt.expectedBind {
				expected["pending"] = test_utils.TestExpectedResultBasic{
					Status: pod_status.Binding, NodeName: "node0", DontValidateGPUGroup: true,
				}
				binds = 1
			}
			topology := test_utils.TestTopologyBasic{
				Name:               tt.name,
				Jobs:               jobs,
				Nodes:              map[string]nodes_fake.TestNodeBasic{"node0": tt.node},
				Queues:             []test_utils.TestQueueBasic{{Name: "queue0", DeservedGPUs: 1}},
				JobExpectedResults: expected,
				Mocks: &test_utils.TestMock{
					SchedulerConf:     &conf.SchedulerConfiguration{Actions: "allocate"},
					CacheRequirements: &test_utils.CacheMocking{NumberOfCacheBinds: binds},
				},
			}

			ssn := test_utils.BuildSession(topology, controller)
			ssn.SchedulerParams.GpuSharingMode = ptr.To(kaiv1common.GpuSharingModeNvFractions)
			allocate.New().Execute(ssn)
			test_utils.MatchExpectedAndRealTasks(t, 0, topology, ssn)

			if tt.expectedError == "" {
				return
			}
			job := ssn.ClusterInfo.PodGroupInfos["pending"]
			podErrors := job.TasksFitErrors["pending-0"]
			if podErrors == nil || !strings.Contains(podErrors.Error(), tt.expectedError) {
				t.Errorf("pod fit errors missing %q: %v", tt.expectedError, podErrors)
			}
			if !strings.Contains(common_info.JobFitErrorsToDetailedMessage(job.JobFitErrors), tt.expectedError) {
				t.Errorf("PodGroup fit errors missing %q: %v", tt.expectedError, job.JobFitErrors)
			}
		})
	}
}

func expectedJobMessage(reason string) string {
	if reason == "" {
		return ""
	}
	return "\nPodSchedulingErrors.\nResources were not found for pod /pending-0 due to: " +
		"no nodes with enough resources were found: 1 " + reason + ".."
}
