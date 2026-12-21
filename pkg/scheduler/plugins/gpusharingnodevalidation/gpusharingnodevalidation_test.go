// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package gpusharingnodevalidation

import (
	"fmt"
	"testing"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/api/constants"
	kaiv1common "github.com/kai-scheduler/api/kai/v1/common"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
	"github.com/kai-scheduler/api/utilities/resources"
)

func TestCheckMaxPodsWithGpuGroupReservation(t *testing.T) {
	podSlotsErr := common_info.NewFitError("shared-pod", "ns", "node-a", api.NodePodNumberExceeded)
	tests := []struct {
		name        string
		gpuDevices  int64
		podSlots    int64
		expectedErr error
	}{
		{
			name:        "single device fraction with 1 free slot fails",
			gpuDevices:  1,
			podSlots:    1,
			expectedErr: podSlotsErr,
		},
		{
			name:       "single device fraction with 2 free slots passes",
			gpuDevices: 1,
			podSlots:   2,
		},
		{
			name:        "two device fraction with 2 free slots fails",
			gpuDevices:  2,
			podSlots:    2,
			expectedErr: podSlotsErr,
		},
		{
			name:       "two device fraction with 3 free slots passes",
			gpuDevices: 2,
			podSlots:   3,
		},
	}

	for _, tt := range tests {
		for _, withSession := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s (session: %v)", tt.name, withSession), func(t *testing.T) {
				vectorMap := resource_info.NewResourceVectorMap()
				node := newGpuNode("node-a", 2, tt.podSlots, vectorMap)
				task := newMultiFractionTask("shared-pod", tt.gpuDevices, 0.5, vectorMap)

				var ssn *framework.Session
				if withSession {
					ssn = &framework.Session{}
				}

				err := checkMaxPodsWithGpuGroupReservation(task, node, ssn)
				if errorString(err) != errorString(tt.expectedErr) {
					t.Fatalf("checkMaxPodsWithGpuGroupReservation() error:\n%q\nExpected:\n%q",
						errorString(err), errorString(tt.expectedErr))
				}
			})
		}
	}
}

func TestCountNewGpuGroups(t *testing.T) {
	tests := []struct {
		name     string
		groups   []string
		expected int
	}{
		{name: "no groups", expected: 0},
		{name: "only existing groups", groups: []string{"0", "1"}, expected: 0},
		{name: "one new and one existing group", groups: []string{"0", "8f6a7b2e-1c3d-4e5f-9a0b-1c2d3e4f5a6b"}, expected: 1},
		{
			name:     "two new groups",
			groups:   []string{"8f6a7b2e-1c3d-4e5f-9a0b-1c2d3e4f5a6b", "1b2c3d4e-5f6a-4b7c-8d9e-0f1a2b3c4d5e"},
			expected: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := countNewGpuGroups(tt.groups); got != tt.expected {
				t.Fatalf("countNewGpuGroups(%v) = %d, want %d", tt.groups, got, tt.expected)
			}
		})
	}
}

func TestCheckNvFractionalGPUReadyCondition(t *testing.T) {
	tests := []struct {
		name        string
		task        *pod_info.PodInfo
		mode        kaiv1common.GpuSharingMode
		conditions  []v1.NodeCondition
		expectedErr error
	}{
		{
			name: "shared gpu task in NvFractions mode with ready condition passes",
			task: &pod_info.PodInfo{
				Name:                "shared-pod",
				Namespace:           "ns",
				ResourceRequestType: pod_info.RequestTypeFraction,
			},
			mode: kaiv1common.GpuSharingModeNvFractions,
			conditions: []v1.NodeCondition{
				newFractionalGPUReadyCondition(v1.ConditionTrue, ""),
			},
		},
		{
			name: "shared gpu task in NvFractions mode with false ready condition fails with condition reason and message",
			task: &pod_info.PodInfo{
				Name:                "shared-pod",
				Namespace:           "ns",
				ResourceRequestType: pod_info.RequestTypeFraction,
			},
			mode: kaiv1common.GpuSharingModeNvFractions,
			conditions: []v1.NodeCondition{
				newFractionalGPUReadyCondition(v1.ConditionFalse, "DevicePluginNotReady", "device plugin is not ready"),
			},
			expectedErr: common_info.NewFitError("shared-pod", "ns", "node-a",
				"node is not ready for fractional GPU scheduling. Condition gpu-fractioning.nvidia.com/Ready is False. Reason: DevicePluginNotReady. Message: device plugin is not ready"),
		},
		{
			name: "shared gpu task in NvFractions mode with false ready condition and no reason fails without condition-not-found reason",
			task: &pod_info.PodInfo{
				Name:                "shared-pod",
				Namespace:           "ns",
				ResourceRequestType: pod_info.RequestTypeFraction,
			},
			mode: kaiv1common.GpuSharingModeNvFractions,
			conditions: []v1.NodeCondition{
				newFractionalGPUReadyCondition(v1.ConditionFalse, ""),
			},
			expectedErr: common_info.NewFitError("shared-pod", "ns", "node-a",
				"node is not ready for fractional GPU scheduling. Condition gpu-fractioning.nvidia.com/Ready is False. Reason: . Message: "),
		},
		{
			name: "shared gpu task in NvFractions mode with missing ready condition fails",
			task: &pod_info.PodInfo{
				Name:                "shared-pod",
				Namespace:           "ns",
				ResourceRequestType: pod_info.RequestTypeFraction,
			},
			mode: kaiv1common.GpuSharingModeNvFractions,
			expectedErr: common_info.NewFitError("shared-pod", "ns", "node-a",
				"node is not ready for fractional GPU scheduling. Condition gpu-fractioning.nvidia.com/Ready is Unknown. Reason: ConditionNotFound. Message: "),
		},
		{
			name: "NvFractions-looking pod ignores false ready condition when config is not NvFractions mode",
			task: &pod_info.PodInfo{
				Name:                "shared-pod",
				Namespace:           "ns",
				ResourceRequestType: pod_info.RequestTypeFraction,
			},
			mode: kaiv1common.GpuSharingModeNonMemoryEnforced,
			conditions: []v1.NodeCondition{
				newFractionalGPUReadyCondition(v1.ConditionFalse, "DevicePluginNotReady"),
			},
		},
		{
			name: "whole gpu task ignores false fractional ready condition",
			mode: kaiv1common.GpuSharingModeNvFractions,
			task: &pod_info.PodInfo{
				Name:                "whole-gpu-pod",
				Namespace:           "ns",
				ResourceRequestType: pod_info.RequestTypeRegular,
				GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(1, 0),
			},
			conditions: []v1.NodeCondition{
				newFractionalGPUReadyCondition(v1.ConditionFalse, "DevicePluginNotReady"),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			node := newNode("node-a", tt.conditions...)

			err := checkNvFractionalGPUReadyCondition(tt.task, node, isNvFractionsMode(newSessionWithMode(tt.mode)))
			if errorString(err) != errorString(tt.expectedErr) {
				t.Fatalf(
					"checkNvFractionalGPUReadyCondition() error:\n%q\nExpected:\n%q",
					errorString(err), errorString(tt.expectedErr),
				)
			}
		})
	}
}

func TestFractionalGPUReadyConditionUnschedulableMessageForTwoNodes(t *testing.T) {
	task := &pod_info.PodInfo{
		Name:                "shared-pod",
		Namespace:           "ns",
		ResourceRequestType: pod_info.RequestTypeFraction,
	}
	nodes := []*node_info.NodeInfo{
		newNode("node0", newFractionalGPUReadyCondition(v1.ConditionFalse, "DevicePluginNotReady")),
		newNode("node1", newFractionalGPUReadyCondition(v1.ConditionFalse, "NoConfigMap")),
	}

	fitErrors := common_info.NewFitErrors()
	var nodeErrors []*common_info.TasksFitError
	for _, node := range nodes {
		err := checkNvFractionalGPUReadyCondition(
			task, node, isNvFractionsMode(newSessionWithMode(kaiv1common.GpuSharingModeNvFractions)),
		)
		if err == nil {
			t.Fatalf("checkNvFractionalGPUReadyCondition() on %s = nil, want error", node.Name)
		}
		fitErrors.AddNodeError(err)
		nodeError, ok := err.(*common_info.TasksFitError)
		if !ok {
			t.Fatalf("checkNvFractionalGPUReadyCondition() on %s = %T, want *TasksFitError", node.Name, err)
		}
		nodeErrors = append(nodeErrors, nodeError)
	}

	expectedMessage := "no nodes with enough resources were found: " +
		"1 node is not ready for fractional GPU scheduling. Condition gpu-fractioning.nvidia.com/Ready is False. Reason: DevicePluginNotReady. Message: . \n" +
		"1 node is not ready for fractional GPU scheduling. Condition gpu-fractioning.nvidia.com/Ready is False. Reason: NoConfigMap. Message: ."
	if fitErrors.Error() != expectedMessage {
		t.Fatalf("fitErrors.Error():\n%q\nExpected:\n%q", fitErrors.Error(), expectedMessage)
	}

	expectedDetailedMessage := "\n<node0>: node is not ready for fractional GPU scheduling. Condition gpu-fractioning.nvidia.com/Ready is False. Reason: DevicePluginNotReady. Message: ." +
		"\n<node1>: node is not ready for fractional GPU scheduling. Condition gpu-fractioning.nvidia.com/Ready is False. Reason: NoConfigMap. Message: ." +
		"\nno nodes with enough resources were found."
	if fitErrors.DetailedError(nodeErrors) != expectedDetailedMessage {
		t.Fatalf("fitErrors.DetailedError():\n%q\nExpected:\n%q", fitErrors.DetailedError(nodeErrors), expectedDetailedMessage)
	}
}

func newSessionWithMode(mode kaiv1common.GpuSharingMode) *framework.Session {
	return &framework.Session{
		SchedulerParams: conf.SchedulerParams{
			GpuSharingMode: ptr.To(mode),
		},
	}
}

func newNode(name string, conditions ...v1.NodeCondition) *node_info.NodeInfo {
	return &node_info.NodeInfo{
		Name: name,
		Node: &v1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Status: v1.NodeStatus{
				Conditions: conditions,
			},
		},
	}
}

func newGpuNode(name string, gpus, pods int64, vectorMap *resource_info.ResourceVectorMap) *node_info.NodeInfo {
	allocatable := v1.ResourceList{
		v1.ResourceCPU:                         resource.MustParse("8"),
		v1.ResourceMemory:                      resource.MustParse("16Gi"),
		v1.ResourceName(constants.GpuResource): *resource.NewQuantity(gpus, resource.DecimalSI),
		v1.ResourcePods:                        *resource.NewQuantity(pods, resource.DecimalSI),
	}
	return node_info.NewNodeInfo(&v1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: v1.NodeStatus{
			Allocatable: allocatable,
			Capacity:    allocatable,
		},
	}, nil, vectorMap)
}

func newMultiFractionTask(
	name string, devices int64, portion float64, vectorMap *resource_info.ResourceVectorMap,
) *pod_info.PodInfo {
	return &pod_info.PodInfo{
		Name:                name,
		Namespace:           "ns",
		ResourceRequestType: pod_info.RequestTypeFraction,
		GpuRequirement:      *resource_info.NewGpuResourceRequirementWithMultiFraction(devices, portion, 0),
		ResReqVector:        resource_info.NewResourceVector(vectorMap),
	}
}

func newFractionalGPUReadyCondition(status v1.ConditionStatus, reason string, message ...string) v1.NodeCondition {
	conditionMessage := ""
	if len(message) > 0 {
		conditionMessage = message[0]
	}
	return v1.NodeCondition{
		Type:    fractionalGPUReadyConditionType,
		Status:  status,
		Reason:  reason,
		Message: conditionMessage,
	}
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestGpuComputeCapabilityFilter(t *testing.T) {
	const chunks = "8"
	nodeStates := []struct {
		name         string
		ready        v1.ConditionStatus
		computeReady v1.ConditionStatus // empty means the condition is missing
	}{
		{"Ready=False, compute=True", v1.ConditionFalse, v1.ConditionTrue},
		{"Ready=False, compute missing", v1.ConditionFalse, ""},
		{"Ready=True, compute missing", v1.ConditionTrue, ""},
		{"Ready=True, compute=False", v1.ConditionTrue, v1.ConditionFalse},
		{"Ready=True, compute=True", v1.ConditionTrue, v1.ConditionTrue},
	}

	for _, state := range nodeStates {
		for _, chunkCount := range []string{"", chunks, "0", "many"} {
			conditionsOk := state.ready == v1.ConditionTrue && state.computeReady == v1.ConditionTrue
			chunksOk := chunkCount == chunks
			pods := []struct {
				name string
				task *pod_info.PodInfo
				// ok is whether the pod fits the node. Memory-only pods fail with the Ready condition's own error.
				ok  bool
				err string
			}{
				{"memory-only", newNvFractionsTask(t, ""), state.ready == v1.ConditionTrue, ""},
				{"sm-sharing compute", newNvFractionsTask(t, schedulingv1alpha2.GPUComputeSharingModeSMSharing),
					conditionsOk && chunksOk, "node n1 does not support GPU compute fractions (sm-sharing)"},
				{"time-slicing compute", newNvFractionsTask(t, schedulingv1alpha2.GPUComputeSharingModeTimeSlicing),
					conditionsOk, "node n1 does not support GPU compute fractions (time-slicing)"},
			}
			for _, pod := range pods {
				name := fmt.Sprintf("%s/%s/chunks=%q", pod.name, state.name, chunkCount)
				t.Run(name, func(t *testing.T) {
					node := newComputeNode("n1", state.ready, state.computeReady, chunkCount)
					ssn := newSessionWithMode(kaiv1common.GpuSharingModeNvFractions)

					computeErr := checkNvFractionalGPUComputeCapability(pod.task, node, isNvFractionsMode(ssn))
					readyErr := checkNvFractionalGPUReadyCondition(pod.task, node, isNvFractionsMode(ssn))
					fits := computeErr == nil && readyErr == nil
					if fits != pod.ok {
						t.Fatalf("fits = %v, want %v (compute error: %v, ready error: %v)",
							fits, pod.ok, computeErr, readyErr)
					}
					if pod.task.GpuCompute != nil && !pod.ok {
						fitErr, isFitErr := computeErr.(*common_info.TasksFitError)
						if !isFitErr || len(fitErr.Reasons) != 1 || fitErr.Reasons[0] != pod.err {
							t.Fatalf("compute error = %v, want fit error %q", computeErr, pod.err)
						}
					}
					if pod.task.GpuCompute == nil && computeErr != nil {
						t.Fatalf("memory-only pod got compute error %q", computeErr)
					}
				})
			}
		}
	}
}

func TestGpuComputeCapabilityFilterIgnoredOutsideNvFractionsMode(t *testing.T) {
	task := newNvFractionsTask(t, schedulingv1alpha2.GPUComputeSharingModeSMSharing)
	node := newComputeNode("n1", v1.ConditionFalse, "", "")
	if err := checkNvFractionalGPUComputeCapability(task, node, false); err != nil {
		t.Fatalf("unexpected error outside NvFractions mode: %v", err)
	}
}

func newComputeNode(
	name string, ready, computeReady v1.ConditionStatus, chunks string,
) *node_info.NodeInfo {
	node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{}}}
	if ready != "" {
		node.Status.Conditions = append(node.Status.Conditions,
			v1.NodeCondition{Type: fractionalGPUReadyConditionType, Status: ready})
	}
	if computeReady != "" {
		node.Status.Conditions = append(node.Status.Conditions,
			v1.NodeCondition{Type: fractionalGPUComputeReadyConditionType, Status: computeReady})
	}
	if chunks != "" {
		node.Labels[constants.NvidiaGpuComputeChunks] = chunks
	}
	return node_info.NewNodeInfo(node, nil, resource_info.NewResourceVectorMap())
}

// newNvFractionsTask builds a task from a real pod so the compute is parsed from its annotations.
// An empty mode means a memory-only pod.
func newNvFractionsTask(t *testing.T, mode schedulingv1alpha2.GPUComputeSharingMode) *pod_info.PodInfo {
	t.Helper()
	annotations := map[string]string{
		resources.CalcGpuFractionAnnotationForContainer("main"): "1Gi",
	}
	if mode != "" {
		annotations[resources.CalcGpuComputeSharingModeAnnotationForContainer("main")] = string(mode)
		annotations[constants.NvFractionsAnnotationPrefix+"main"+constants.GpuComputeRequestSuffix] = "2"
		if mode == schedulingv1alpha2.GPUComputeSharingModeTimeSlicing {
			annotations[constants.NvFractionsAnnotationPrefix+"main"+constants.GpuComputeRequestSuffix] = "0.25"
		}
	}
	task := pod_info.NewTaskInfo(&v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns", Annotations: annotations},
		Spec:       v1.PodSpec{Containers: []v1.Container{{Name: "main"}}},
	}, resource_info.NewResourceVectorMap())
	if !task.IsSharedGPURequest() || (mode != "") != (task.GpuCompute != nil) {
		t.Fatalf("unexpected task: shared=%v compute=%v", task.IsSharedGPURequest(), task.GpuCompute)
	}
	return task
}
