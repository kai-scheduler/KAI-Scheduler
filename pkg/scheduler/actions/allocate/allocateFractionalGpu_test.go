// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package allocate_test

import (
	"strings"
	"testing"

	. "go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/integration_tests/integration_tests_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	commonconstants "github.com/kai-scheduler/api/constants"
	kaiv1common "github.com/kai-scheduler/api/kai/v1/common"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
	"github.com/kai-scheduler/api/utilities/resources"
)

func TestHandleFractionalGPUAllocation(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	testsMetadata := getFractionalGPUTestsMetadata()
	for testNumber, testMetadata := range testsMetadata {
		t.Logf("Running test %d: %s", testNumber, testMetadata.TestTopologyBasic.Name)

		ssn := test_utils.BuildSession(testMetadata.TestTopologyBasic, controller)
		allocateAction := allocate.New()
		allocateAction.Execute(ssn)

		test_utils.MatchExpectedAndRealTasks(t, testNumber, testMetadata.TestTopologyBasic, ssn)
	}
}

func TestFractionalGPUAllocationDoesNotUseGpuGroupWithDifferentComputeMode(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	const gpuGroup = "time-slicing-group"
	topology := test_utils.TestTopologyBasic{
		Name: "sm-sharing pod does not allocate on time-slicing gpu group",
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:                "running_job0",
				RequiredGPUsPerTask: 0.5,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "queue0",
				Tasks: []*tasks_fake.TestTaskBasic{
					{
						NodeName:  "node0",
						GPUGroups: []string{gpuGroup},
						State:     pod_status.Running,
					},
				},
			},
			{
				Name:                "pending_job0",
				RequiredGPUsPerTask: 0.5,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "queue0",
				Tasks: []*tasks_fake.TestTaskBasic{
					{
						State: pod_status.Pending,
						Annotations: map[string]string{
							resources.CalcGpuComputeSharingModeAnnotationForContainer("main"): string(schedulingv1alpha2.GPUComputeSharingModeSMSharing),
						},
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
	}

	ssn := test_utils.BuildSession(topology, controller)
	addReservationPodToNodeForTest(ssn.ClusterInfo.Nodes["node0"], gpuGroup, schedulingv1alpha2.GPUComputeSharingModeTimeSlicing)

	allocate.New().Execute(ssn)

	pendingTask := ssn.ClusterInfo.PodGroupInfos["pending_job0"].GetAllPodsMap()[common_info.PodID("pending_job0-0")]
	if pendingTask.Status != pod_status.Pending {
		t.Fatalf("expected sm-sharing task to stay pending, got status %s on node %s with groups %v",
			pendingTask.Status, pendingTask.NodeName, pendingTask.GPUGroupIDs())
	}
}

func TestFractionalGPUAllocationDefaultsToTimeSlicingAndDoesNotUseSmSharingGpuGroup(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	const gpuGroup = "sm-sharing-group"
	topology := test_utils.TestTopologyBasic{
		Name: "unannotated pod does not allocate on sm-sharing gpu group",
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:                "running_job0",
				RequiredGPUsPerTask: 0.5,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "queue0",
				Tasks: []*tasks_fake.TestTaskBasic{
					{
						NodeName:  "node0",
						GPUGroups: []string{gpuGroup},
						State:     pod_status.Running,
						Annotations: map[string]string{
							resources.CalcGpuComputeSharingModeAnnotationForContainer("main"): string(schedulingv1alpha2.GPUComputeSharingModeSMSharing),
						},
					},
				},
			},
			{
				Name:                "pending_job0",
				RequiredGPUsPerTask: 0.5,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "queue0",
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
	}

	ssn := test_utils.BuildSession(topology, controller)
	addReservationPodToNodeForTest(ssn.ClusterInfo.Nodes["node0"], gpuGroup, schedulingv1alpha2.GPUComputeSharingModeSMSharing)

	allocate.New().Execute(ssn)

	pendingTask := ssn.ClusterInfo.PodGroupInfos["pending_job0"].GetAllPodsMap()[common_info.PodID("pending_job0-0")]
	if pendingTask.Status != pod_status.Pending {
		t.Fatalf("expected unannotated time-slicing task to stay pending, got status %s on node %s with groups %v",
			pendingTask.Status, pendingTask.NodeName, pendingTask.GPUGroupIDs())
	}
}

func TestFractionalGPUAllocationUsesNodeConditionOverride(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	notReadyConditions := []v1.NodeCondition{
		{
			Type:   v1.NodeConditionType(commonconstants.NvFractionNodeReadyConditionType),
			Status: v1.ConditionFalse,
			Reason: "DevicePluginNotReady",
		},
	}
	topology := test_utils.TestTopologyBasic{
		Name: "fractional pod cannot allocate on gpu sharing unready node",
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:              "pending_job0",
				RequiredGpuMemory: 50,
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
				GPUs:       1,
				Conditions: ptr.To(notReadyConditions),
			},
			"node1": {
				GPUs:       1,
				Conditions: ptr.To(notReadyConditions),
			},
		},
		Queues: []test_utils.TestQueueBasic{
			{
				Name:         "queue0",
				DeservedGPUs: 1,
			},
		},
		JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
			"pending_job0": {
				Status: pod_status.Pending,
				ExpectedErrorMessage: "\nPodSchedulingErrors.\nResources were not found for pod /pending_job0-0 due to: " +
					"no nodes with enough resources were found: 2 node is not ready for fractional GPU scheduling. " +
					"Condition gpu-fractioning.nvidia.com/Ready is False. Reason: DevicePluginNotReady. Message: ..",
			},
		},
		Mocks: &test_utils.TestMock{
			SchedulerConf: &conf.SchedulerConfiguration{
				Actions: "allocate, consolidation, reclaim, preempt, stalegangeviction",
			},
			CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheBinds: 0,
			},
		},
	}

	ssn := test_utils.BuildSession(topology, controller)
	ssn.SchedulerParams.GpuSharingMode = ptr.To(kaiv1common.GpuSharingModeNvFractions)
	allocate.New().Execute(ssn)

	test_utils.MatchExpectedAndRealTasks(t, 0, topology, ssn)
}

func TestComputeFractionAllocationRequiresCapableNode(t *testing.T) {
	const (
		smSharing   = schedulingv1alpha2.GPUComputeSharingModeSMSharing
		timeSlicing = schedulingv1alpha2.GPUComputeSharingModeTimeSlicing
	)
	condition := func(conditionType string, status v1.ConditionStatus) v1.NodeCondition {
		return v1.NodeCondition{Type: v1.NodeConditionType(conditionType), Status: status}
	}
	ready := condition(commonconstants.NvFractionNodeReadyConditionType, v1.ConditionTrue)
	notReady := condition(commonconstants.NvFractionNodeReadyConditionType, v1.ConditionFalse)
	computeReady := condition(commonconstants.NvFractionNodeComputeReadyConditionType, v1.ConditionTrue)
	chunks := map[string]string{commonconstants.NvidiaGpuComputeChunks: "8"}

	computeTask := func(mode schedulingv1alpha2.GPUComputeSharingMode, request string) *tasks_fake.TestTaskBasic {
		return &tasks_fake.TestTaskBasic{
			State: pod_status.Pending,
			Annotations: map[string]string{
				resources.CalcGpuComputeSharingModeAnnotationForContainer("main"):                              string(mode),
				commonconstants.NvFractionsAnnotationPrefix + "main" + commonconstants.GpuComputeRequestSuffix: request,
			},
		}
	}
	incapableNodes := map[string]nodes_fake.TestNodeBasic{
		"not-ready":      {GPUs: 1, Labels: chunks, Conditions: &[]v1.NodeCondition{notReady, computeReady}},
		"no-compute":     {GPUs: 1, Labels: chunks, Conditions: &[]v1.NodeCondition{ready}},
		"no-chunk-count": {GPUs: 1, Conditions: &[]v1.NodeCondition{ready, computeReady}},
	}
	capableNode := nodes_fake.TestNodeBasic{GPUs: 1, Labels: chunks, Conditions: &[]v1.NodeCondition{ready, computeReady}}
	withCapableNode := func() map[string]nodes_fake.TestNodeBasic {
		nodes := map[string]nodes_fake.TestNodeBasic{"capable": capableNode}
		for name, node := range incapableNodes {
			nodes[name] = node
		}
		return nodes
	}

	tests := []struct {
		name          string
		nodes         map[string]nodes_fake.TestNodeBasic
		task          *tasks_fake.TestTaskBasic
		expectedNode  string
		expectedError string
	}{
		{
			name:  "sm-sharing compute pod on incapable nodes only",
			nodes: incapableNodes,
			task:  computeTask(smSharing, "2"),
			expectedError: "\nPodSchedulingErrors.\nResources were not found for pod /pending_job0-0 due to: " +
				"no nodes with enough resources were found: " +
				"1 node no-chunk-count does not support GPU compute fractions (sm-sharing). \n" +
				"1 node no-compute does not support GPU compute fractions (sm-sharing). \n" +
				"1 node not-ready does not support GPU compute fractions (sm-sharing)..",
		},
		{
			name:         "time-slicing compute pod needs no chunk count",
			nodes:        map[string]nodes_fake.TestNodeBasic{"no-chunk-count": incapableNodes["no-chunk-count"]},
			task:         computeTask(timeSlicing, "0.25"),
			expectedNode: "no-chunk-count",
		},
		{
			name:         "sm-sharing compute pod lands on the capable node",
			nodes:        withCapableNode(),
			task:         computeTask(smSharing, "2"),
			expectedNode: "capable",
		},
		{
			name:         "memory-only pod ignores the compute condition",
			nodes:        map[string]nodes_fake.TestNodeBasic{"no-compute": incapableNodes["no-compute"]},
			task:         &tasks_fake.TestTaskBasic{State: pod_status.Pending},
			expectedNode: "no-compute",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			test_utils.InitTestingInfrastructure()
			controller := NewController(t)
			defer controller.Finish()
			defer gock.Off()

			expected := test_utils.TestExpectedResultBasic{Status: pod_status.Pending, ExpectedErrorMessage: tt.expectedError}
			binds := 0
			if tt.expectedNode != "" {
				expected = test_utils.TestExpectedResultBasic{
					Status: pod_status.Binding, NodeName: tt.expectedNode}
				binds = 1
			}
			topology := test_utils.TestTopologyBasic{
				Name: tt.name,
				Jobs: []*jobs_fake.TestJobBasic{{
					Name:              "pending_job0",
					RequiredGpuMemory: 50,
					Priority:          constants.PriorityTrainNumber,
					QueueName:         "queue0",
					Tasks:             []*tasks_fake.TestTaskBasic{tt.task},
				}},
				Nodes:              tt.nodes,
				Queues:             []test_utils.TestQueueBasic{{Name: "queue0", DeservedGPUs: 1}},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{"pending_job0": expected},
				Mocks: &test_utils.TestMock{
					SchedulerConf:     &conf.SchedulerConfiguration{Actions: "allocate"},
					CacheRequirements: &test_utils.CacheMocking{NumberOfCacheBinds: binds},
				},
			}

			ssn := test_utils.BuildSession(topology, controller)
			ssn.SchedulerParams.GpuSharingMode = ptr.To(kaiv1common.GpuSharingModeNvFractions)
			allocate.New().Execute(ssn)

			test_utils.MatchExpectedAndRealTasks(t, 0, topology, ssn)

			if tt.expectedError != "" {
				job := ssn.ClusterInfo.PodGroupInfos["pending_job0"]
				podErrors := job.TasksFitErrors["pending_job0-0"]
				if podErrors == nil || !strings.Contains(podErrors.Error(), "does not support GPU compute fractions (sm-sharing)") {
					t.Errorf("pod fit errors missing the compute capability reason: %v", podErrors)
				}
				if !strings.Contains(common_info.JobFitErrorsToDetailedMessage(job.JobFitErrors),
					"does not support GPU compute fractions (sm-sharing)") {
					t.Errorf("PodGroup fit errors missing the compute capability reason: %v", job.JobFitErrors)
				}
			}
		})
	}
}

func addReservationPodToNodeForTest(
	node *node_info.NodeInfo, gpuGroup string, mode schedulingv1alpha2.GPUComputeSharingMode,
) {
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			UID:       types.UID("reservation-" + gpuGroup),
			Name:      commonconstants.GPUReservationPodPrefix + "-node0-test",
			Namespace: commonconstants.DefaultResourceReservationName,
			Labels: map[string]string{
				commonconstants.GPUGroup: gpuGroup,
			},
			Annotations: map[string]string{
				commonconstants.PodGroupAnnotationForPod:                                 "reservation",
				resources.CalcGpuComputeSharingModeAnnotationForContainer("reservation"): string(mode),
			},
		},
		Spec: v1.PodSpec{
			NodeName: node.Name,
			Containers: []v1.Container{
				{Name: "reservation"},
			},
		},
		Status: v1.PodStatus{Phase: v1.PodRunning},
	}
	task := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap())
	task.Status = pod_status.Running
	node.PodInfos[task.UID] = task
}

func getFractionalGPUTestsMetadata() []integration_tests_utils.TestTopologyMetadata {
	return []integration_tests_utils.TestTopologyMetadata{
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "allocate job with multiple pods but does not allow it because project goes over allowance",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "pending_job0",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
							{
								State: pod_status.Pending,
							},
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 4,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:               "queue0",
						ParentQueue:        "department-a",
						DeservedGPUs:       1,
						GPUOverQuotaWeight: 1,
						MaxAllowedGPUs:     1,
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name:           "department-a",
						DeservedGPUs:   1,
						MaxAllowedGPUs: 1,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"pending_job0": {
						GPUsRequired: 1.5,
						Status:       pod_status.Pending,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 2,
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "allocate job with multiple pods but does not allow it because department to go over allowance",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "pending_job0",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
							{
								State: pod_status.Pending,
							},
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 4,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:               "queue0",
						ParentQueue:        "department-a",
						DeservedGPUs:       1,
						GPUOverQuotaWeight: 1,
					},
				},
				Departments: []test_utils.TestDepartmentBasic{
					{
						Name:           "department-a",
						DeservedGPUs:   1,
						MaxAllowedGPUs: 1,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"pending_job0": {
						GPUsRequired: 1.5,
						Status:       pod_status.Pending,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 2,
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "1 shared gpu job running, 1 pending interactive shared gpu job, allocate to same gpu",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_shared_gpu_job0",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"1"},
								NodeName:  "node0",
								State:     pod_status.Running,
							},
						},
					},
					{
						Name:                "pending_shared_gpu_job1",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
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
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_shared_gpu_job0": {
						NodeName:     "node0",
						GPUsRequired: 0.5,
						GPUGroups:    []string{"1"},
						Status:       pod_status.Running,
					},
					"pending_shared_gpu_job1": {
						NodeName:     "node0",
						GPUGroups:    []string{"1"},
						GPUsRequired: 0.5,
						Status:       pod_status.Binding,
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
				Name: "1 shared gpu job running, 1 pending interactive shared gpu job, allocate to same gpu - even if multiple nodes, to check gpusharingorder plugin",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_shared_gpu_job0",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"1"},
								NodeName:  "node1",
								State:     pod_status.Running,
							},
						},
					},
					{
						Name:                "pending_shared_gpu_job1",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
					"node1": {
						GPUs: 2,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_shared_gpu_job0": {
						NodeName:     "node1",
						GPUsRequired: 0.5,
						GPUGroups:    []string{"1"},
						Status:       pod_status.Running,
					},
					"pending_shared_gpu_job1": {
						NodeName:     "node1",
						GPUGroups:    []string{"1"},
						GPUsRequired: 0.5,
						Status:       pod_status.Binding,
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
				Name: "1 shared gpu job running, 1 pending interactive shared gpu job - allocate to new gpu",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_shared_gpu_job0",
						RequiredGPUsPerTask: 0.6,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								NodeName:  "node0",
								State:     pod_status.Running,
							},
						},
					},
					{
						Name:                "pending_shared_gpu_job1",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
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
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_shared_gpu_job0": {
						NodeName:     "node0",
						GPUsRequired: 0.6,
						GPUGroups:    []string{"0"},
						Status:       pod_status.Running,
					},
					"pending_shared_gpu_job1": {
						NodeName:     "node0",
						GPUGroups:    []string{"1"},
						GPUsRequired: 0.5,
						Status:       pod_status.Binding,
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
				Name: "1 shared gpu job running, 1 pending interactive shared gpu job - queue will be overused, don't allocate",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_shared_gpu_job0",
						RequiredGPUsPerTask: 0.6,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								NodeName:  "node0",
								State:     pod_status.Running,
							},
						},
					},
					{
						Name:                "pending_shared_gpu_job1",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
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
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_shared_gpu_job0": {
						NodeName:     "node0",
						GPUsRequired: 0.6,
						GPUGroups:    []string{"0"},
						Status:       pod_status.Running,
					},
					"pending_shared_gpu_job1": {
						GPUsRequired: 0.5,
						Status:       pod_status.Pending,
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
				Name: "1 shared gpu job running, 1 pending interactive shared gpu job - queue will be overused, don't allocate",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_shared_gpu_job0",
						RequiredGPUsPerTask: 0.6,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                "pending_shared_gpu_job1",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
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
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_shared_gpu_job0": {
						NodeName:     "node0",
						GPUsRequired: 0.6,
						GPUGroups:    []string{"0"},
						Status:       pod_status.Running,
					},
					"pending_shared_gpu_job1": {
						GPUsRequired: 0.5,
						Status:       pod_status.Pending,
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
				Name: "1 whole gpu job running, 1 pending interactive shared gpu job - allocate",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "node0",
								State:    pod_status.Running,
							},
						},
					},
					{
						Name:                "pending_shared_gpu_job1",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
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
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						NodeName:     "node0",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"pending_shared_gpu_job1": {
						GPUsRequired:         0.5,
						NodeName:             "node0",
						Status:               pod_status.Binding,
						DontValidateGPUGroup: true,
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
				Name: "1 shared gpu interactive job running, 1 pending whole gpu job - allocate",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_shared_gpu_job0",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"1"},
								NodeName:  "node0",
								State:     pod_status.Running,
							},
						},
					},
					{
						Name:                "pending_whole_gpu_job1",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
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
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_shared_gpu_job0": {
						NodeName:     "node0",
						GPUsRequired: 0.5,
						GPUGroups:    []string{"1"},
						Status:       pod_status.Running,
					},
					"pending_whole_gpu_job1": {
						GPUsRequired: 1,
						NodeName:     "node0",
						Status:       pod_status.Binding,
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
				Name: "1 interactive shared gpu job running, 4 pending interactive shared gpus pending - allocate 3 of the shared GPUs jobs",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_shared_gpu_job0",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								NodeName:  "node0",
								State:     pod_status.Running,
							},
						},
					},
					{
						Name:                "pending_shared_gpu_job0",
						RequiredGPUsPerTask: 0.6,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
					{
						Name:                "pending_shared_gpu_job1",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
					{
						Name:                "pending_shared_gpu_job2",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
					{
						Name:                "pending_shared_gpu_job3",
						RequiredGPUsPerTask: 0.3,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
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
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_shared_gpu_job0": {
						NodeName:     "node0",
						GPUsRequired: 0.5,
						GPUGroups:    []string{"0"},
						Status:       pod_status.Running,
					},
					"pending_shared_gpu_job0": {
						GPUsRequired: 0.6,
						GPUGroups:    []string{"1"},
						NodeName:     "node0",
						Status:       pod_status.Binding,
					},
					"pending_shared_gpu_job1": {
						GPUsRequired: 0.5,
						GPUGroups:    []string{"0"},
						NodeName:     "node0",
						Status:       pod_status.Binding,
					},
					"pending_shared_gpu_job2": {
						GPUsRequired: 0.5,
						Status:       pod_status.Pending,
					},
					"pending_shared_gpu_job3": {
						GPUsRequired: 0.3,
						GPUGroups:    []string{"1"},
						NodeName:     "node0",
						Status:       pod_status.Binding,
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
				Name: "Verify allocated fractional GPU jobs are counted in the overall number of GPUs the default department will have",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"1"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					}, {
						Name:                "pending_job0",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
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
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						NodeName:     "node0",
						GPUsRequired: 0.5,
						GPUGroups:    []string{"1"},
						Status:       pod_status.Running,
					},
					"pending_job0": {
						NodeName:     "node0",
						GPUsRequired: 1,
						Status:       pod_status.Binding,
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
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Pipeline fractional interactive gpu task when a task is evicting - dont allocate a new gpu",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					}, {
						Name:                "releasing_job0",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								State:     pod_status.Releasing,
								NodeName:  "node0",
							},
						},
					}, {
						Name:                "pending_job0",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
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
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						NodeName:     "node0",
						GPUsRequired: 0.5,
						GPUGroups:    []string{"0"},
						Status:       pod_status.Running,
					},
					"releasing_job0": {
						NodeName:     "node0",
						GPUsRequired: 0.5,
						GPUGroups:    []string{"0"},
						Status:       pod_status.Releasing,
					},
					"pending_job0": {
						NodeName:     "node0",
						GPUsRequired: 0.5,
						GPUGroups:    []string{"0"},
						Status:       pod_status.Pipelined,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfPipelineActions: 1,
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Allow allocation of fractional training when over quota with fractional jobs",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					}, {
						Name:                "running_job1",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					}, {
						Name:                "pending_job0",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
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
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						NodeName:     "node0",
						GPUsRequired: 0.5,
						GPUGroups:    []string{"0"},
						Status:       pod_status.Running,
					},
					"running_job1": {
						NodeName:     "node0",
						GPUsRequired: 0.5,
						GPUGroups:    []string{"0"},
						Status:       pod_status.Running,
					},
					"pending_job0": {
						NodeName:     "node0",
						GPUsRequired: 0.5,
						GPUGroups:    []string{"1"},
						Status:       pod_status.Binding,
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
				Name: "Allow allocation of fractional training when over quota with fractional jobs",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:    pod_status.Running,
								NodeName: "node0",
							},
						},
					}, {
						Name:                "pending_job0",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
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
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						NodeName:     "node0",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"pending_job0": {
						NodeName:     "node0",
						GPUsRequired: 0.5,
						GPUGroups:    []string{"1"},
						Status:       pod_status.Binding,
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
				Name: "test gpuSharingOrder for a node that has a gpu reservation pod pending - two pods",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "pipelined_shared_gpu_job0",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"1"},
								NodeName:  "node1",
								State:     pod_status.Pipelined,
							},
						},
					},
					{
						Name:                "pending_shared_gpu_job1",
						RequiredGPUsPerTask: 0.5,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
					"node1": {
						GPUs: 2,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"pipelined_shared_gpu_job0": {
						NodeName:     "node1",
						GPUsRequired: 0.5,
						GPUGroups:    []string{"1"},
						Status:       pod_status.Pipelined,
					},
					"pending_shared_gpu_job1": {
						NodeName:     "node1",
						GPUsRequired: 0.5,
						GPUGroups:    []string{"1"},
						Status:       pod_status.Pipelined,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      5,
						NumberOfPipelineActions: 1,
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Spread across nodes, when 1 node has shared GPU",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.5,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                "pending_job0",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.2,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
					"node1": {
						GPUs: 2,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						GPUsRequired: 0.5,
						Status:       pod_status.Running,
						GPUGroups:    []string{"0"},
						NodeName:     "node0",
					},
					"pending_job0": {
						GPUsRequired: 0.2,
						GPUGroups:    []string{"0"},
						Status:       pod_status.Binding,
						NodeName:     "node1",
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 1,
					},
					SchedulerConf: &conf.SchedulerConfiguration{
						Actions: "allocate",
						Tiers: []conf.Tier{
							{
								Plugins: []conf.PluginOption{
									{
										Name: "nodeplacement",
										Arguments: map[string]string{
											constants.GPUResource: constants.SpreadStrategy,
											constants.CPUResource: constants.SpreadStrategy,
										},
									},
									{
										Name: "gpuspread",
									},
									{
										Name: "proportion",
									},
									{
										Name: "priority",
									},
									{
										Name: "nodeavailability",
									},
									{
										Name: "resourcetype",
									},
								},
							},
						},
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Pack jobs on nodes",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.5,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                "pending_job0",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.2,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
					"node1": {
						GPUs: 2,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 4,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						GPUsRequired: 0.5,
						Status:       pod_status.Running,
						NodeName:     "node0",
						GPUGroups:    []string{"0"},
					},
					"pending_job0": {
						GPUsRequired: 0.2,
						Status:       pod_status.Binding,
						NodeName:     "node0",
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
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Pack jobs on GPUs",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.5,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"1"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                "running_job1",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.7,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                "pending_job0",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.2,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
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
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						GPUsRequired: 0.5,
						Status:       pod_status.Running,
						NodeName:     "node0",
						GPUGroups:    []string{"1"},
					},
					"running_job1": {
						GPUsRequired: 0.7,
						Status:       pod_status.Running,
						NodeName:     "node0",
						GPUGroups:    []string{"0"},
					},
					"pending_job0": {
						GPUsRequired: 0.2,
						Status:       pod_status.Binding,
						NodeName:     "node0",
						GPUGroups:    []string{"0"},
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 1,
					},
					SchedulerConf: &conf.SchedulerConfiguration{
						Actions: "allocate",
						Tiers: []conf.Tier{
							{
								Plugins: []conf.PluginOption{
									{
										Name: "gpupack",
									},
								},
							},
						},
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Spread jobs across GPUs",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.5,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"1"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                "running_job1",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.7,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                "pending_job0",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.2,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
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
						DeservedGPUs: 2,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						GPUsRequired: 0.5,
						Status:       pod_status.Running,
						NodeName:     "node0",
						GPUGroups:    []string{"1"},
					},
					"running_job1": {
						GPUsRequired: 0.7,
						Status:       pod_status.Running,
						NodeName:     "node0",
						GPUGroups:    []string{"0"},
					},
					"pending_job0": {
						GPUsRequired: 0.2,
						Status:       pod_status.Binding,
						NodeName:     "node0",
						GPUGroups:    []string{"1"},
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 1,
					},
					SchedulerConf: &conf.SchedulerConfiguration{
						Actions: "allocate",
						Tiers: []conf.Tier{
							{
								Plugins: []conf.PluginOption{
									{
										Name: "gpuspread",
									},
								},
							},
						},
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Spread jobs across free GPUs",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.5,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"1"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                "running_job1",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.7,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                "pending_job0",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.2,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 8,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 8,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						GPUsRequired: 0.5,
						Status:       pod_status.Running,
						NodeName:     "node0",
						GPUGroups:    []string{"1"},
					},
					"running_job1": {
						GPUsRequired: 0.7,
						Status:       pod_status.Running,
						NodeName:     "node0",
						GPUGroups:    []string{"0"},
					},
					"pending_job0": {
						GPUsRequired: 0.2,
						Status:       pod_status.Binding,
						NodeName:     "node0",
						GPUGroups:    []string{"2"},
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 1,
					},
					SchedulerConf: &conf.SchedulerConfiguration{
						Actions: "allocate",
						Tiers: []conf.Tier{
							{
								Plugins: []conf.PluginOption{
									{
										Name: "gpuspread",
									},
								},
							},
						},
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Pack nodes, spread GPUs",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.5,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                "pending_job0",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.5,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
					"node1": {
						GPUs: 2,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 4,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						GPUsRequired: 0.5,
						Status:       pod_status.Running,
						NodeName:     "node0",
						GPUGroups:    []string{"0"},
					},
					"pending_job0": {
						GPUsRequired: 0.5,
						Status:       pod_status.Binding,
						NodeName:     "node0",
						GPUGroups:    []string{"1"},
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 2,
					},
					SchedulerConf: &conf.SchedulerConfiguration{
						Actions: "allocate",
						Tiers: []conf.Tier{
							{
								Plugins: []conf.PluginOption{
									{
										Name: "gpuspread",
									},
									{
										Name: "nodeplacement",
										Arguments: map[string]string{
											constants.GPUResource: constants.BinpackStrategy,
											constants.CPUResource: constants.BinpackStrategy,
										},
									},
								},
							},
						},
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "Spread nodes, pack GPUs",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.5,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								GPUGroups: []string{"0"},
								State:     pod_status.Running,
								NodeName:  "node0",
							},
						},
					},
					{
						Name:                "pending_job0",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.5,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
					{
						Name:                "pending_job1",
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						RequiredGPUsPerTask: 0.5,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
					"node1": {
						GPUs: 3,
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 4,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						GPUsRequired: 0.5,
						Status:       pod_status.Running,
						NodeName:     "node0",
						GPUGroups:    []string{"0"},
					},
					"pending_job0": {
						GPUsRequired: 0.5,
						Status:       pod_status.Binding,
						NodeName:     "node1",
						GPUGroups:    []string{"0"},
					},
					"pending_job1": {
						GPUsRequired: 0.5,
						Status:       pod_status.Binding,
						NodeName:     "node1",
						GPUGroups:    []string{"0"},
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds: 2,
					},
					SchedulerConf: &conf.SchedulerConfiguration{
						Actions: "allocate",
						Tiers: []conf.Tier{
							{
								Plugins: []conf.PluginOption{
									{
										Name: "nodeplacement",
										Arguments: map[string]string{
											constants.GPUResource: constants.SpreadStrategy,
											constants.CPUResource: constants.SpreadStrategy,
										},
									},
									{
										Name: "gpupack",
									},
								},
							},
						},
					},
				},
			},
		},
	}
}
