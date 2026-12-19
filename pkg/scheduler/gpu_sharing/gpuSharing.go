// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package gpu_sharing

import (
	"slices"

	"k8s.io/apimachinery/pkg/util/uuid"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

type nodeGpuForSharing struct {
	FractionalGpuGroups []schedulingv1alpha2.FractionalGpuGroup
	IsReleasing         bool
}

func (n *nodeGpuForSharing) GroupIDs() []string {
	if n == nil {
		return nil
	}
	groups := make([]string, 0, len(n.FractionalGpuGroups))
	for _, fractionalGpuGroup := range n.FractionalGpuGroups {
		groups = append(groups, fractionalGpuGroup.ID)
	}
	return groups
}

func AllocateFractionalGPUTaskToNode(ssn *framework.Session, stmt *framework.Statement, pod *pod_info.PodInfo,
	node *node_info.NodeInfo, isSimulation, mustPipeline bool) bool {
	fittingGPUs := ssn.FittingGPUs(node, pod)
	gpuForSharing := GetNodePreferableGpuForSharing(fittingGPUs, node, pod, isSimulation)
	if gpuForSharing == nil {
		return false
	}

	pod.SetFractionalGpuGroups(gpuForSharing.FractionalGpuGroups)

	isPipelineOnly := mustPipeline || gpuForSharing.IsReleasing
	success := allocateSharedGPUTask(ssn, stmt, node, pod, isPipelineOnly, isSimulation)
	if !success {
		pod.FractionalGpuGroups = nil
	}
	return success
}

// CanUnevictFractionalGPUTaskOnOriginalGPUs reports whether a shared-GPU victim still fits on
// all of its pre-eviction GPU groups without mutating node or task state.
func CanUnevictFractionalGPUTaskOnOriginalGPUs(
	pod *pod_info.PodInfo, node *node_info.NodeInfo, originalGPUIDs []string,
) bool {
	if len(originalGPUIDs) == 0 || len(originalGPUIDs) != int(pod.GpuRequirement.GetNumOfGpuDevices()) {
		return false
	}
	wholeGPUCount := int(node.IdleVector.Get(resource_info.GPUIndex)) + int(node.ReleasingVector.Get(resource_info.GPUIndex))
	for i, gpuID := range originalGPUIDs {
		if gpuID == pod_info.WholeGpuIndicator || slices.Contains(originalGPUIDs[:i], gpuID) {
			return false
		}
		if _, exists := node.UsedSharedGPUsMemory[gpuID]; exists && node.IsTaskFitOnGpuGroup(pod, gpuID) {
			continue
		}
		if wholeGPUCount > 0 && canReclaimReleasedOriginalGPU(node, pod, gpuID) {
			wholeGPUCount--
			continue
		}
		return false
	}
	return true
}

func canReclaimReleasedOriginalGPU(node *node_info.NodeInfo, pod *pod_info.PodInfo, gpuID string) bool {
	used := node.UsedSharedGPUsMemory[gpuID]
	if used == 0 {
		return false
	}
	allocated := node.AllocatedSharedGPUsMemory[gpuID]
	releasing := node.ReleasingSharedGPUsMemory[gpuID]
	if allocated != releasing {
		return false
	}
	if node.MemoryOfEveryGpuOnNode-node.GetResourceGpuMemory(&pod.GpuRequirement) < 0 {
		return false
	}
	return node.IsGpuGroupComputeSharingModeCompatible(gpuID, pod)
}

func GetNodePreferableGpuForSharing(fittingGPUsOnNode []string, node *node_info.NodeInfo, pod *pod_info.PodInfo,
	isPipelineOnly bool) *nodeGpuForSharing {

	nodeGpusSharing := &nodeGpuForSharing{
		FractionalGpuGroups: []schedulingv1alpha2.FractionalGpuGroup{},
		IsReleasing:         false,
	}

	deviceCounts := pod.GpuRequirement.GetNumOfGpuDevices()
	for _, gpuIdx := range fittingGPUsOnNode {
		if gpuIdx == pod_info.WholeGpuIndicator {
			if wholeGpuForSharing := findGpuForSharingOnNode(pod, node, isPipelineOnly); wholeGpuForSharing != nil {
				nodeGpusSharing.IsReleasing =
					nodeGpusSharing.IsReleasing || wholeGpuForSharing.IsReleasing
				nodeGpusSharing.FractionalGpuGroups = append(
					nodeGpusSharing.FractionalGpuGroups, wholeGpuForSharing.FractionalGpuGroups...)
			}
		} else {
			nodeGpusSharing.IsReleasing =
				nodeGpusSharing.IsReleasing ||
					!node.EnoughIdleResourcesOnGpu(&pod.GpuRequirement, gpuIdx) ||
					!node.IsTaskAllocatable(pod)
			nodeGpusSharing.FractionalGpuGroups = append(
				nodeGpusSharing.FractionalGpuGroups,
				schedulingv1alpha2.FractionalGpuGroup{
					ID:                 gpuIdx,
					ComputeSharingMode: pod.RequestedGPUComputeSharingMode(),
				},
			)
		}

		if len(nodeGpusSharing.FractionalGpuGroups) == int(deviceCounts) {
			return nodeGpusSharing
		}
	}

	return nil
}

func findGpuForSharingOnNode(task *pod_info.PodInfo, node *node_info.NodeInfo, isPipelineOnly bool) *nodeGpuForSharing {
	isReleasing := true
	if !isPipelineOnly {
		if taskAllocatable := node.IsTaskAllocatable(task); taskAllocatable {
			isReleasing = false
		}
	}
	return &nodeGpuForSharing{
		FractionalGpuGroups: []schedulingv1alpha2.FractionalGpuGroup{
			{
				ID:                 string(uuid.NewUUID()),
				ComputeSharingMode: task.RequestedGPUComputeSharingMode(),
			},
		},
		IsReleasing: isReleasing,
	}
}

func allocateSharedGPUTask(ssn *framework.Session, stmt *framework.Statement, node *node_info.NodeInfo,
	task *pod_info.PodInfo, isPipelineOnly, canUndoEviction bool) bool {
	if isPipelineOnly {
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof(
				"Pipelining Task <%v/%v> to node <%v> gpuGroup: <%v>, requires: <%v, %v mb> GPUs",
				task.Namespace, task.Name, node.Name,
				task.GPUGroupIDs(), task.GpuRequirement.GPUs(), task.GpuRequirement.GpuMemory())
		})
		if err := stmt.Pipeline(task, node.Name, canUndoEviction); err != nil {
			log.InfraLogger.V(6).Do(func() {
				log.InfraLogger.Infof("Failed to pipeline Task: <%s/%s> on Node: <%s>, due to an error: %v",
					task.Namespace, task.Name, node.Name, err)
			})
			return false
		}

		return true
	}

	if err := stmt.Allocate(task, node.Name); err != nil {
		log.InfraLogger.Errorf("Failed to bind Task <%v> on <%v> in Session <%v>, err: <%v>",
			task.UID, node.Name, ssn.ID, err)
		return false
	}

	return true
}
