// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package gpu_sharing

import (
	"k8s.io/apimachinery/pkg/util/uuid"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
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

// AllocateFractionalGPUTaskToOriginalGPUs places a shared-GPU victim back onto its pre-eviction GPU groups
// when all of them still fit, avoiding GPU-order plugins shifting the pod to another GPU on the same node.
func AllocateFractionalGPUTaskToOriginalGPUs(
	ssn *framework.Session, stmt *framework.Statement, pod *pod_info.PodInfo, node *node_info.NodeInfo,
	mustPipeline bool, originalGPUIDs []string,
) bool {
	if len(originalGPUIDs) == 0 {
		return AllocateFractionalGPUTaskToNode(ssn, stmt, pod, node, true, mustPipeline)
	}
	fittingGPUs := ssn.FittingGPUs(node, pod)
	fittingSet := map[string]bool{}
	wholeGPUCount := 0
	for _, gpuID := range fittingGPUs {
		if gpuID == pod_info.WholeGpuIndicator {
			wholeGPUCount++
		} else {
			fittingSet[gpuID] = true
		}
	}

	for _, gpuID := range originalGPUIDs {
		if gpuID == pod_info.WholeGpuIndicator {
			return false
		}
		if fittingSet[gpuID] {
			continue
		}
		// When every pod on gpuID was evicted, FittingGPUs represents it as WholeGpuIndicator instead of its group ID.
		if wholeGPUCount > 0 && canReclaimReleasedOriginalGPU(node, pod, gpuID) {
			wholeGPUCount--
			continue
		}
		return false
	}
	gpuForSharing := GetNodePreferableGpuForSharing(originalGPUIDs, node, pod, true)
	if gpuForSharing == nil {
		return false
	}
	pod.SetFractionalGpuGroups(gpuForSharing.FractionalGpuGroups)
	isPipelineOnly := mustPipeline || gpuForSharing.IsReleasing
	if !allocateSharedGPUTask(ssn, stmt, node, pod, isPipelineOnly, true) {
		pod.FractionalGpuGroups = nil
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
