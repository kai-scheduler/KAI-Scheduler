// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package gpusharingnodevalidation

import (
	"fmt"
	"slices"
	"strconv"

	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/gpu_sharing"
	"github.com/kai-scheduler/api/constants"
	kaiv1common "github.com/kai-scheduler/api/kai/v1/common"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

const (
	fractionalGPUReadyConditionType        = v1.NodeConditionType(constants.NvFractionNodeReadyConditionType)
	fractionalGPUComputeReadyConditionType = v1.NodeConditionType(constants.NvFractionNodeComputeReadyConditionType)
	fractionalGPUReadyReasonMissing        = "ConditionNotFound"
)

func Validate(task *pod_info.PodInfo, node *node_info.NodeInfo, ssn *framework.Session) error {
	if err := checkMaxPodsWithGpuGroupReservation(task, node, ssn); err != nil {
		return err
	}

	if err := checkNvFractionalGPUComputeCapability(task, node, isNvFractionsMode(ssn)); err != nil {
		return err
	}

	if err := checkNvFractionalGPUReadyCondition(task, node, isNvFractionsMode(ssn)); err != nil {
		return err
	}

	return nil
}

// Check if gpu-fractioning set this node as ready. This is relevant only for NvFractions mode.
func checkNvFractionalGPUReadyCondition(task *pod_info.PodInfo, node *node_info.NodeInfo, nvFractionsMode bool) error {
	if !nvFractionsMode || !task.IsSharedGPURequest() {
		return nil
	}

	conditionStatus := v1.ConditionUnknown
	conditionReason := fractionalGPUReadyReasonMissing
	conditionMessage := ""
	for _, condition := range node.Node.Status.Conditions {
		if condition.Type != fractionalGPUReadyConditionType {
			continue
		}
		if condition.Status == v1.ConditionTrue {
			return nil
		}
		conditionStatus = condition.Status
		conditionReason = condition.Reason
		conditionMessage = condition.Message
		break
	}

	failureMessage := fmt.Sprintf(
		"node is not ready for fractional GPU scheduling. Condition %s is %s. Reason: %s. Message: %s",
		fractionalGPUReadyConditionType, conditionStatus, conditionReason, conditionMessage,
	)

	return common_info.NewFitError(task.Name, task.Namespace, node.Name, failureMessage)
}

// Compute implies memory support, so a compute pod needs both conditions. A missing condition means not capable.
// sm-sharing is accounted in chunks, so it also needs the node's chunk count.
func checkNvFractionalGPUComputeCapability(task *pod_info.PodInfo, node *node_info.NodeInfo, nvFractionsMode bool) error {
	if !nvFractionsMode || task.GpuCompute == nil {
		return nil
	}

	mode := task.GpuCompute.Mode
	_, hasChunks := node.GpuComputeChunks()
	if isNodeConditionTrue(node, fractionalGPUReadyConditionType) &&
		isNodeConditionTrue(node, fractionalGPUComputeReadyConditionType) &&
		(mode != schedulingv1alpha2.GPUComputeSharingModeSMSharing || hasChunks) {
		return nil
	}

	return common_info.NewFitError(task.Name, task.Namespace, node.Name,
		fmt.Sprintf("node %s does not support GPU compute fractions (%s)", node.Name, mode))
}

func isNodeConditionTrue(node *node_info.NodeInfo, conditionType v1.NodeConditionType) bool {
	return slices.ContainsFunc(node.Node.Status.Conditions, func(condition v1.NodeCondition) bool {
		return condition.Type == conditionType && condition.Status == v1.ConditionTrue
	})
}

func isNvFractionsMode(ssn *framework.Session) bool {
	return ssn != nil && ssn.SchedulerParams.GpuSharingMode != nil &&
		*ssn.SchedulerParams.GpuSharingMode == kaiv1common.GpuSharingModeNvFractions
}

func checkMaxPodsWithGpuGroupReservation(
	task *pod_info.PodInfo, node *node_info.NodeInfo, ssn *framework.Session) error {
	availablePods := node.IdleVector.Get(resource_info.PodsIndex) + node.ReleasingVector.Get(resource_info.PodsIndex)

	if !task.IsSharedGPURequest() {
		if availablePods > 0 {
			return nil
		}
		return common_info.NewFitError(task.Name, task.Namespace, node.Name, api.NodePodNumberExceeded)
	}

	newGpuGroups := newGpuGroupsCount(task, node, ssn)
	if newGpuGroups == 0 {
		return nil
	}

	// The binder creates one reservation pod per new GPU group, on top of the task pod itself.
	if availablePods < float64(1+newGpuGroups) {
		return common_info.NewFitError(task.Name, task.Namespace, node.Name, api.NodePodNumberExceeded)
	}

	return nil
}

// newGpuGroupsCount returns how many new GPU groups, and thus new reservation pods,
// allocating this task on the node would create.
func newGpuGroupsCount(task *pod_info.PodInfo, node *node_info.NodeInfo, ssn *framework.Session) int {
	// Without a concrete assignment, assume every requested device opens a new group.
	upperBound := int(task.GpuRequirement.GetNumOfGpuDevices())
	if upperBound < 1 {
		upperBound = 1
	}

	if ssn == nil {
		return upperBound
	}

	fittingGPUs := ssn.FittingGPUs(node, task)
	gpuForSharingImmediate := gpu_sharing.GetNodePreferableGpuForSharing(fittingGPUs, node, task, false)

	if gpuForSharingImmediate != nil && !gpuForSharingImmediate.IsReleasing {
		return countNewGpuGroups(gpuForSharingImmediate.GroupIDs())
	}

	gpuForSharingPipelined := gpu_sharing.GetNodePreferableGpuForSharing(fittingGPUs, node, task, true)

	if gpuForSharingPipelined != nil {
		return countNewGpuGroups(gpuForSharingPipelined.GroupIDs())
	}

	return upperBound
}

func countNewGpuGroups(groups []string) int {
	count := 0
	for _, gpuGroup := range groups {
		if isNewGpuGroup(gpuGroup) {
			count++
		}
	}
	return count
}

// isNewGpuGroup determines if a GPU group ID represents a new group (UUID) vs an existing one (numeric).
func isNewGpuGroup(gpuGroup string) bool {
	// New GPU groups are UUIDs (e.g., "xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx")
	// Existing GPU groups are numeric strings ("0", "1", "2", etc.)
	_, err := strconv.Atoi(gpuGroup)
	return err != nil // If not a number, it's a UUID = new group
}
