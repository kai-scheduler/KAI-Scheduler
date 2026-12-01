// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package gpusharingnodevalidation

import (
	"testing"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	kaiv1common "github.com/kai-scheduler/api/kai/v1/common"
)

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

func TestValidateSharedGPUGroupPodSlots(t *testing.T) {
	const groupID = "b70ef580-1f51-420a-8453-bd229949eb22"
	tests := []struct {
		name          string
		existing      bool
		availablePods float64
		releasing     bool
		wantErr       bool
	}{
		{name: "reuse UUID group with last pod slot", existing: true, availablePods: 1},
		{name: "reuse UUID group with releasing resources", existing: true, availablePods: 1, releasing: true},
		{name: "new group needs reservation slot", availablePods: 1, wantErr: true},
		{name: "new group with two slots", availablePods: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			node := newNode("node-a")
			node.VectorMap = vectorMap
			node.MemoryOfEveryGpuOnNode = 100
			node.IdleVector = resource_info.NewResourceVector(vectorMap)
			node.ReleasingVector = resource_info.NewResourceVector(vectorMap)
			node.IdleVector.Set(resource_info.PodsIndex, tt.availablePods)
			node.UsedSharedGPUsMemory = map[string]int64{}
			node.AllocatedSharedGPUsMemory = map[string]int64{}
			node.ReleasingSharedGPUsMemory = map[string]int64{}
			if tt.existing {
				node.UsedSharedGPUsMemory[groupID] = 50
				node.AllocatedSharedGPUsMemory[groupID] = 50
				if tt.releasing {
					node.AllocatedSharedGPUsMemory[groupID] = 100
					node.ReleasingSharedGPUsMemory[groupID] = 50
				}
			} else {
				node.IdleVector.Set(resource_info.GPUIndex, 1)
			}
			task := &pod_info.PodInfo{
				Name: "shared-pod", Namespace: "ns", Pod: &v1.Pod{},
				ResourceRequestType: pod_info.RequestTypeFraction,
				GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(0.25, 0),
				ResReqVector:        resource_info.NewResourceVector(vectorMap),
			}
			task.ResReqVector.Set(resource_info.PodsIndex, 1)
			err := Validate(task, node, &framework.Session{})
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() = %v, want error: %v", err, tt.wantErr)
			}
		})
	}
}
