// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package node_info

import (
	"fmt"
	"maps"
	"math"
	"strings"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	commonconstants "github.com/kai-scheduler/api/constants"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
	"github.com/kai-scheduler/api/utilities/resources"
)

type GpuSharingNodeInfo struct {
	// All
	ReleasingSharedGPUs map[string]bool

	// Fractional
	UsedSharedGPUsMemory      map[string]int64
	ReleasingSharedGPUsMemory map[string]int64
	AllocatedSharedGPUsMemory map[string]int64

	// Compute ledger, keyed by GPU group. The unit follows the group's mode: chunks under
	// sm-sharing, whole percents under time-slicing. Only the request is charged. Zero entries
	// are not stored, so a series for a GPU with no compute charge does not exist.
	UsedSharedGPUsCompute      map[string]int64
	ReleasingSharedGPUsCompute map[string]int64
	AllocatedSharedGPUsCompute map[string]int64

	// DRASharedDeviceRefCount counts, by pod status, the pods on the node that
	// reference each physical DRA GPU device (keyed by driver/pool/device). A
	// device shared by several pods through one ResourceClaim
	// (status.reservedFor with more than one entry) contributes to the node's
	// GPU vectors only once, and is releasing only while all of its pods are.
	DRASharedDeviceRefCount map[string]DRADeviceRefs
}

func newGpuSharingNodeInfo() *GpuSharingNodeInfo {
	return &GpuSharingNodeInfo{
		ReleasingSharedGPUs: make(map[string]bool),

		UsedSharedGPUsMemory:      make(map[string]int64),
		ReleasingSharedGPUsMemory: make(map[string]int64),
		AllocatedSharedGPUsMemory: make(map[string]int64),

		UsedSharedGPUsCompute:      make(map[string]int64),
		ReleasingSharedGPUsCompute: make(map[string]int64),
		AllocatedSharedGPUsCompute: make(map[string]int64),

		DRASharedDeviceRefCount: make(map[string]DRADeviceRefs),
	}
}

func (g *GpuSharingNodeInfo) Clone() *GpuSharingNodeInfo {
	gpuSharingNodeInfo := newGpuSharingNodeInfo()

	for k, v := range g.ReleasingSharedGPUs {
		gpuSharingNodeInfo.ReleasingSharedGPUs[k] = v
	}
	for k, v := range g.UsedSharedGPUsMemory {
		gpuSharingNodeInfo.UsedSharedGPUsMemory[k] = v
	}
	for k, v := range g.ReleasingSharedGPUsMemory {
		gpuSharingNodeInfo.ReleasingSharedGPUsMemory[k] = v
	}
	for k, v := range g.AllocatedSharedGPUsMemory {
		gpuSharingNodeInfo.AllocatedSharedGPUsMemory[k] = v
	}
	maps.Copy(gpuSharingNodeInfo.UsedSharedGPUsCompute, g.UsedSharedGPUsCompute)
	maps.Copy(gpuSharingNodeInfo.ReleasingSharedGPUsCompute, g.ReleasingSharedGPUsCompute)
	maps.Copy(gpuSharingNodeInfo.AllocatedSharedGPUsCompute, g.AllocatedSharedGPUsCompute)
	for k, v := range g.DRASharedDeviceRefCount {
		gpuSharingNodeInfo.DRASharedDeviceRefCount[k] = v
	}

	return gpuSharingNodeInfo
}

func (ni *NodeInfo) IsGpuGroupComputeSharingModeCompatible(gpuGroup string, task *pod_info.PodInfo) bool {
	requestedMode := task.RequestedGPUComputeSharingMode()
	if mode, found := ni.getReservationPodGpuGroupComputeSharingMode(gpuGroup); found {
		return mode == requestedMode
	}
	if mode, found := ni.getGpuGroupComputeSharingMode(gpuGroup); found {
		return mode == requestedMode
	}
	for _, fractionalGpuGroup := range task.FractionalGpuGroupsOrDefault() {
		fractionalGpuGroup = fractionalGpuGroup.WithDefaults()
		if fractionalGpuGroup.ID == gpuGroup {
			return fractionalGpuGroup.ComputeSharingMode == requestedMode
		}
	}
	return requestedMode == schedulingv1alpha2.GPUComputeSharingModeTimeSlicing
}

func (ni *NodeInfo) getReservationPodGpuGroupComputeSharingMode(
	gpuGroup string,
) (schedulingv1alpha2.GPUComputeSharingMode, bool) {
	for _, task := range ni.PodInfos {
		if task.Pod == nil ||
			!strings.HasPrefix(task.Pod.Name, commonconstants.GPUReservationPodPrefix) ||
			task.Pod.Labels[commonconstants.GPUGroup] != gpuGroup {
			continue
		}
		if task.Pod.Annotations == nil {
			return schedulingv1alpha2.GPUComputeSharingModeTimeSlicing, true
		}
		_, rawMode, _ := resources.ExtractGpuComputeSharingModeAnnotation(task.Pod)
		return schedulingv1alpha2.DefaultGPUComputeSharingMode(schedulingv1alpha2.GPUComputeSharingMode(rawMode)), true
	}
	return "", false
}

func (ni *NodeInfo) getGpuGroupComputeSharingMode(gpuGroup string) (schedulingv1alpha2.GPUComputeSharingMode, bool) {
	for _, task := range ni.PodInfos {
		for _, fractionalGpuGroup := range task.FractionalGpuGroupsOrDefault() {
			if fractionalGpuGroup.ID == gpuGroup {
				return fractionalGpuGroup.WithDefaults().ComputeSharingMode, true
			}
		}
	}
	return "", false
}

/************* All - Shared Tasks *************/

func getAcceptedTaskResourceVectorWithoutSharedGPU(task *pod_info.PodInfo, vectorMap *resource_info.ResourceVectorMap) resource_info.ResourceVector {
	vec := task.AcceptedResourceVector.Clone()
	if task.IsSharedGPUAllocation() {
		vec.Set(resource_info.GPUIndex, 0)
	}
	return vec
}

func (ni *NodeInfo) addSharedGPUTaskResources(task *pod_info.PodInfo) {
	if !task.IsSharedGPUAllocation() {
		return
	}

	log.InfraLogger.V(7).Do(func() {
		log.InfraLogger.Infof("About to add shared podsInfo: <%v/%v>, status: <%v>, node: <%+v>",
			task.Namespace, task.Name, task.Status, ni)
	})

	for _, gpuGroup := range task.GPUGroupIDs() {
		ni.addSharedGPUTaskResourcesPerPodGroup(task, gpuGroup)
	}

	log.InfraLogger.V(8).Do(func() {
		log.InfraLogger.Infof("Added shared podsInfo: <%v/%v>, status: <%v>, node: <%+v>",
			task.Namespace, task.Name, task.Status, ni)
	})
}

func (ni *NodeInfo) addSharedGPUTaskResourcesPerPodGroup(task *pod_info.PodInfo, gpuGroup string) {
	log.InfraLogger.V(7).Do(func() {
		log.InfraLogger.Infof(
			"About to add shared podsInfo: <%v/%v>, gpuGroup: <%v> "+
				"releasingSharedGPU: <%v> AllocatedSharedGPUsMemory <%v>, UsedSharedGPUsMemory: <%v>",
			task.Namespace, task.Name, task.GPUGroupIDs(),
			ni.ReleasingSharedGPUsMemory[gpuGroup], ni.AllocatedSharedGPUsMemory[gpuGroup],
			ni.UsedSharedGPUsMemory[gpuGroup])
	})

	ni.UsedSharedGPUsMemory[gpuGroup] += ni.GetResourceGpuMemory(&task.GpuRequirement)
	ni.chargeCompute(task, gpuGroup, 1)
	singleGpu := resource_info.NewSingleGpuVector(ni.VectorMap)

	switch task.Status {
	case pod_status.Releasing:
		ni.ReleasingSharedGPUsMemory[gpuGroup] += ni.GetResourceGpuMemory(&task.GpuRequirement)
		ni.AllocatedSharedGPUsMemory[gpuGroup] += ni.GetResourceGpuMemory(&task.GpuRequirement)

		if ni.UsedSharedGPUsMemory[gpuGroup] == ni.ReleasingSharedGPUsMemory[gpuGroup] {
			// is this the last releasing task for this gpu
			if !ni.isSharedGpuMarkedAsReleasing(gpuGroup) {
				ni.ReleasingVector.Add(singleGpu)
				ni.markSharedGpuAsReleasing(gpuGroup)
			}
			if int(ni.GetNumberOfGPUsInNode()) < int(ni.IdleVector.Get(resource_info.GPUIndex))+ni.getNumberOfUsedGPUs() {
				ni.IdleVector.Sub(singleGpu)
			}
		}
	case pod_status.Pipelined:
		ni.ReleasingSharedGPUsMemory[gpuGroup] -= ni.GetResourceGpuMemory(&task.GpuRequirement)

		if ni.UsedSharedGPUsMemory[gpuGroup]-ni.GetResourceGpuMemory(&task.GpuRequirement) ==
			ni.ReleasingSharedGPUsMemory[gpuGroup]+ni.GetResourceGpuMemory(&task.GpuRequirement) {
			ni.ReleasingVector.Sub(singleGpu)
		}
	default:
		ni.AllocatedSharedGPUsMemory[gpuGroup] += ni.GetResourceGpuMemory(&task.GpuRequirement)

		if ni.UsedSharedGPUsMemory[gpuGroup] <= ni.GetResourceGpuMemory(&task.GpuRequirement) {
			// no other fractional was allocated here yet
			if int(ni.GetNumberOfGPUsInNode()) < int(ni.IdleVector.Get(resource_info.GPUIndex))+ni.getNumberOfUsedGPUs() {
				ni.IdleVector.Sub(singleGpu)
			}
		}

		if ni.isSharedGpuMarkedAsReleasing(gpuGroup) {
			ni.ReleasingVector.Sub(singleGpu)
			ni.unmarkSharedGpuAsReleasing(gpuGroup)
		}
	}

	log.InfraLogger.V(8).Do(func() {
		log.InfraLogger.Infof(
			"Added shared podsInfo: <%v/%v>, gpuGroup: <%v> "+
				"releasingSharedGPU: <%v> AllocatedSharedGPUsMemory <%v>, UsedSharedGPUsMemory: <%v>",
			task.Namespace, task.Name, task.GPUGroupIDs(),
			ni.ReleasingSharedGPUsMemory[gpuGroup], ni.AllocatedSharedGPUsMemory[gpuGroup],
			ni.UsedSharedGPUsMemory[gpuGroup])
	})
}

func (ni *NodeInfo) removeSharedTaskResources(task *pod_info.PodInfo) {
	if !task.IsSharedGPUAllocation() {
		return
	}

	log.InfraLogger.V(7).Do(func() {
		log.InfraLogger.Infof(
			"About to remove shared podsInfo: <%v/%v>, status: <%v>, node: <%+v>",
			task.Namespace, task.Name, task.GPUGroupIDs(), ni)
	})

	for _, gpuGroup := range task.GPUGroupIDs() {
		ni.removeSharedTaskResourcesPerPodGroup(task, gpuGroup)
	}

	log.InfraLogger.V(8).Do(func() {
		log.InfraLogger.Infof(
			"Removed shared podsInfo: <%v/%v>, status: <%v>, node: <%+v>",
			task.Namespace, task.Name, task.Status, ni)
	})
}

func (ni *NodeInfo) removeSharedTaskResourcesPerPodGroup(task *pod_info.PodInfo, gpuGroup string) {
	log.InfraLogger.V(7).Do(func() {
		log.InfraLogger.Infof(
			"About to remove shared podsInfo: <%v/%v>, gpuGroup: <%v> "+
				"releasingSharedGPU: <%v> AllocatedSharedGPUsMemory <%v>, UsedSharedGPUsMemory: <%v>",
			task.Namespace, task.Name, task.GPUGroupIDs(),
			ni.ReleasingSharedGPUsMemory[gpuGroup], ni.AllocatedSharedGPUsMemory[gpuGroup],
			ni.UsedSharedGPUsMemory[gpuGroup])
	})

	ni.UsedSharedGPUsMemory[gpuGroup] -= ni.GetResourceGpuMemory(&task.GpuRequirement)
	ni.chargeCompute(task, gpuGroup, -1)
	singleGpu := resource_info.NewSingleGpuVector(ni.VectorMap)

	switch task.Status {
	case pod_status.Releasing:
		ni.ReleasingSharedGPUsMemory[gpuGroup] -= ni.GetResourceGpuMemory(&task.GpuRequirement)
		ni.AllocatedSharedGPUsMemory[gpuGroup] -= ni.GetResourceGpuMemory(&task.GpuRequirement)
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof(
				"Releasing gpuGroup: <%v> releasingSharedGPU: <%v> "+
					"AllocatedSharedGPUsMemory <%v>, UsedSharedGPUsMemory: <%v>",
				gpuGroup, ni.ReleasingSharedGPUsMemory[gpuGroup],
				ni.AllocatedSharedGPUsMemory[gpuGroup], ni.UsedSharedGPUsMemory[gpuGroup])
		})

		if ni.UsedSharedGPUsMemory[gpuGroup] <= 0 {
			// is this the last releasing task for this gpu
			if int(ni.GetNumberOfGPUsInNode()) >= int(ni.IdleVector.Get(resource_info.GPUIndex))+ni.getNumberOfUsedGPUs() {
				ni.IdleVector.Add(singleGpu)
			}
			if ni.isSharedGpuMarkedAsReleasing(gpuGroup) {
				ni.ReleasingVector.Sub(singleGpu)
				ni.unmarkSharedGpuAsReleasing(gpuGroup)
			}
		}
	case pod_status.Pipelined:
		ni.ReleasingSharedGPUsMemory[gpuGroup] += ni.GetResourceGpuMemory(&task.GpuRequirement)
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof(
				"Pipelined gpuGroup: <%v> releasingSharedGPU: <%v> "+
					"AllocatedSharedGPUsMemory <%v>, UsedSharedGPUsMemory: <%v>",
				gpuGroup, ni.ReleasingSharedGPUsMemory[gpuGroup],
				ni.AllocatedSharedGPUsMemory[gpuGroup], ni.UsedSharedGPUsMemory[gpuGroup])
		})

		if ni.isPipelinedToReleasingGpu(task, gpuGroup) {
			// no other fractional was pipelined here yet
			ni.ReleasingVector.Add(singleGpu)
		}
	default:
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof(
				"other gpuGroup: <%v> releasingSharedGPU: <%v> "+
					"AllocatedSharedGPUsMemory <%v>, UsedSharedGPUsMemory: <%v>",
				gpuGroup, ni.ReleasingSharedGPUsMemory[gpuGroup],
				ni.AllocatedSharedGPUsMemory[gpuGroup], ni.UsedSharedGPUsMemory[gpuGroup])
		})
		ni.AllocatedSharedGPUsMemory[gpuGroup] -= ni.GetResourceGpuMemory(&task.GpuRequirement)

		if ni.UsedSharedGPUsMemory[gpuGroup] <= 0 {
			// no other fractional was allocated here yet
			if int(ni.GetNumberOfGPUsInNode()) >= int(ni.IdleVector.Get(resource_info.GPUIndex))+ni.getNumberOfUsedGPUs() {
				ni.IdleVector.Add(singleGpu)
			}
		}

		if ni.isGpuReleasingFromSharedTasks(gpuGroup) && !ni.isSharedGpuMarkedAsReleasing(gpuGroup) {
			ni.ReleasingVector.Add(singleGpu)
			ni.markSharedGpuAsReleasing(gpuGroup)
		}
	}

	log.InfraLogger.V(8).Do(func() {
		log.InfraLogger.Infof(
			"Removed shared podsInfo: <%v/%v>, gpuGroup: <%v> "+
				"releasingSharedGPU: <%v> AllocatedSharedGPUsMemory <%v>, UsedSharedGPUsMemory: <%v>",
			task.Namespace, task.Name, task.GPUGroupIDs(),
			ni.ReleasingSharedGPUsMemory[gpuGroup], ni.AllocatedSharedGPUsMemory[gpuGroup],
			ni.UsedSharedGPUsMemory[gpuGroup])
	})
}

func (ni *NodeInfo) isPipelinedToReleasingGpu(task *pod_info.PodInfo, gpuGroup string) bool {
	usedMemoryBeforeRemoval := ni.UsedSharedGPUsMemory[gpuGroup] + ni.GetResourceGpuMemory(&task.GpuRequirement)
	releasingMemoryBeforeRemoval := ni.ReleasingSharedGPUsMemory[gpuGroup] - ni.GetResourceGpuMemory(&task.GpuRequirement)
	usedOriginally0 := ni.UsedSharedGPUsMemory[gpuGroup] == 0
	releasingOriginally0 := ni.ReleasingSharedGPUsMemory[gpuGroup] == 0

	return (usedMemoryBeforeRemoval == releasingMemoryBeforeRemoval) || (usedOriginally0 && releasingOriginally0)
}

func (ni *NodeInfo) ConsolidateSharedPodInfoToDifferentGPU(ti *pod_info.PodInfo) error {
	return ni.addTask(ti, true)
}

func (ni *NodeInfo) isGpuReleasingFromSharedTasks(gpuGroup string) bool {
	usedSharedGPUsMemory, found := ni.UsedSharedGPUsMemory[gpuGroup]
	if !found || usedSharedGPUsMemory == 0 {
		// the GPU is free - not Releasing
		return false
	}

	releasingSharedGPUsMemory, found := ni.ReleasingSharedGPUsMemory[gpuGroup]
	if found && releasingSharedGPUsMemory == usedSharedGPUsMemory {
		// all used fractional memory on this GPU is actually releasing
		return true
	}

	return false
}

func (ni *NodeInfo) getNumberOfUsedSharedGPUs() int {
	numberOfSharedGPUs := 0
	for _, sharedGPUs := range ni.UsedSharedGPUsMemory {
		if sharedGPUs > 0 {
			numberOfSharedGPUs++
		}
	}

	return numberOfSharedGPUs
}

func (ni *NodeInfo) getNumberOfUsedGPUs() int {
	return int(ni.UsedVector.Get(resource_info.GPUIndex)) + ni.getNumberOfUsedSharedGPUs()
}

func (ni *NodeInfo) GetNumberOfAllocatedSharedGPUs() int {
	numberOfAllocatedSharedGPUs := 0
	for _, sharedGPUs := range ni.AllocatedSharedGPUsMemory {
		if sharedGPUs > 0 {
			numberOfAllocatedSharedGPUs++
		}
	}

	return numberOfAllocatedSharedGPUs
}

func (ni *NodeInfo) isSharedGpuMarkedAsReleasing(gpuGroup string) bool {
	isReleasing, found := ni.ReleasingSharedGPUs[gpuGroup]
	return found && isReleasing
}

// AvailableSharedGPUFractions returns the total available GPU capacity from partially-used
// shared GPU devices, expressed as a fraction of whole GPUs. Each device's remaining memory
// is converted to a fraction of the device's total memory.
func (ni *NodeInfo) AvailableSharedGPUFractions() float64 {
	if ni.MemoryOfEveryGpuOnNode <= 0 {
		return 0
	}
	total := 0.0
	for gpuGroup, usedMemory := range ni.UsedSharedGPUsMemory {
		if usedMemory <= 0 {
			continue
		}
		allocated := ni.AllocatedSharedGPUsMemory[gpuGroup]
		releasing := ni.ReleasingSharedGPUsMemory[gpuGroup]
		availableMemory := ni.MemoryOfEveryGpuOnNode - allocated + releasing
		if availableMemory > 0 {
			total += float64(availableMemory) / float64(ni.MemoryOfEveryGpuOnNode)
		}
	}
	return total
}

func (ni *NodeInfo) markSharedGpuAsReleasing(gpuGroup string) {
	ni.ReleasingSharedGPUs[gpuGroup] = true
}

func (ni *NodeInfo) unmarkSharedGpuAsReleasing(gpuGroup string) {
	delete(ni.ReleasingSharedGPUs, gpuGroup)
}

/************* Fractions *************/

func (ni *NodeInfo) getSumOfAvailableSharedGPUs() (float64, int64) {
	sumOfSharedGPUs := float64(0)
	sumOfSharedGPUsMemory := int64(0)
	for _, allocatedSharedGPUs := range ni.AllocatedSharedGPUsMemory {
		if allocatedSharedGPUs > 0 {
			sumOfSharedGPUs += 1 - ni.getGpuMemoryFractionalOnNode(allocatedSharedGPUs)
			sumOfSharedGPUsMemory += ni.MemoryOfEveryGpuOnNode - allocatedSharedGPUs
		}
	}
	return sumOfSharedGPUs, sumOfSharedGPUsMemory
}

func (ni *NodeInfo) getSumOfReleasingSharedGPUs() (float64, int64) {
	sumOfSharedGPUs := float64(0)
	sumOfSharedGPUsMemory := int64(0)
	for gpuGroup, releasingSharedGPUs := range ni.ReleasingSharedGPUsMemory {
		if releasingSharedGPUs > 0 && !ni.isGpuReleasingFromSharedTasks(gpuGroup) {
			sumOfSharedGPUs += ni.getGpuMemoryFractionalOnNode(releasingSharedGPUs)
			sumOfSharedGPUsMemory += releasingSharedGPUs
		}
	}
	return sumOfSharedGPUs, sumOfSharedGPUsMemory
}

func (ni *NodeInfo) getGpuMemoryFractionalOnNode(memory int64) float64 {
	exactFraction := float64(memory) / float64(ni.MemoryOfEveryGpuOnNode)
	return math.Ceil(exactFraction*100) / 100
}

func (ni *NodeInfo) fractionTaskGpusAllocatableDeviceCount(pod *pod_info.PodInfo) int64 {
	matchingGpuGroupsCount := int64(0)
	for gpuGroup := range ni.UsedSharedGPUsMemory {
		if ni.IsTaskFitOnGpuGroup(pod, gpuGroup) {
			matchingGpuGroupsCount += 1
			if matchingGpuGroupsCount >= pod.GpuRequirement.GetNumOfGpuDevices() {
				return matchingGpuGroupsCount
			}
		}
	}

	return matchingGpuGroupsCount
}

func (ni *NodeInfo) IsTaskFitOnGpuGroup(task *pod_info.PodInfo, gpuGroup string) bool {
	return ni.isTaskFitOnGpuGroupIgnoringCompute(task, gpuGroup) && ni.enoughComputeOnGpu(task, gpuGroup, true)
}

func (ni *NodeInfo) isTaskFitOnGpuGroupIgnoringCompute(task *pod_info.PodInfo, gpuGroup string) bool {
	return ni.UsedSharedGPUsMemory[gpuGroup] != 0 &&
		ni.enoughResourcesOnGpu(&task.GpuRequirement, gpuGroup) &&
		!ni.isAllGpuReleased(gpuGroup) &&
		ni.IsGpuGroupComputeSharingModeCompatible(gpuGroup, task)
}

func (ni *NodeInfo) EnoughIdleResourcesOnGpu(task *pod_info.PodInfo, gpuGroup string) bool {
	if _, foundOnAllocated := ni.AllocatedSharedGPUsMemory[gpuGroup]; !foundOnAllocated {
		// If a gpu group is not found in allocated, it's an indication that this group is pipelined
		return false
	}
	return ni.MemoryOfEveryGpuOnNode-ni.AllocatedSharedGPUsMemory[gpuGroup]-ni.GetResourceGpuMemory(&task.GpuRequirement) >= 0 &&
		ni.enoughComputeOnGpu(task, gpuGroup, false)
}

func (ni *NodeInfo) enoughResourcesOnGpu(resources *resource_info.GpuResourceRequirement, gpuGroup string) bool {
	return (ni.MemoryOfEveryGpuOnNode -
		ni.AllocatedSharedGPUsMemory[gpuGroup] +
		ni.ReleasingSharedGPUsMemory[gpuGroup] -
		ni.GetResourceGpuMemory(resources)) >= 0
}

// computeCharge is the task's compute request per GPU. The limit is never charged: burst is
// opportunistic and reclaimable.
func computeCharge(task *pod_info.PodInfo) int64 {
	if task.GpuCompute == nil {
		return 0
	}
	return task.GpuCompute.Request
}

// GpuComputeCapacity is the compute of one GPU in the unit of the mode: the node's chunk count
// under sm-sharing, whole percents under time-slicing.
func (ni *NodeInfo) GpuComputeCapacity(mode schedulingv1alpha2.GPUComputeSharingMode) int64 {
	if mode == schedulingv1alpha2.GPUComputeSharingModeSMSharing {
		return ni.gpuComputeChunks
	}
	return resources.GPUComputeShareScale
}

// IsComputeWithinGpuCapacity reports whether the task's compute request fits an empty GPU of the node.
// A node without a capacity is not judged here: gpusharingnodevalidation rejects it with a clearer reason.
func (ni *NodeInfo) IsComputeWithinGpuCapacity(task *pod_info.PodInfo) bool {
	if task.GpuCompute == nil {
		return true
	}
	capacity := ni.GpuComputeCapacity(task.GpuCompute.Mode)
	return capacity <= 0 || computeCharge(task) <= capacity
}

// enoughComputeOnGpu mirrors the memory check; releasing compute counts as free only for placement.
func (ni *NodeInfo) enoughComputeOnGpu(task *pod_info.PodInfo, gpuGroup string, withReleasing bool) bool {
	charge := computeCharge(task)
	if charge == 0 {
		return true
	}
	capacity := ni.GpuComputeCapacity(task.GpuCompute.Mode)
	if capacity <= 0 {
		return true
	}
	free := capacity - ni.AllocatedSharedGPUsCompute[gpuGroup]
	if withReleasing {
		free += ni.ReleasingSharedGPUsCompute[gpuGroup]
	}
	return free-charge >= 0
}

// chargeCompute applies (sign 1) or reverts (sign -1) the task's compute charge, following the
// memory ledger: a pipelined task consumes releasing capacity instead of allocating.
func (ni *NodeInfo) chargeCompute(task *pod_info.PodInfo, gpuGroup string, sign int64) {
	charge := sign * computeCharge(task)
	if charge == 0 {
		return
	}
	addCompute(ni.UsedSharedGPUsCompute, gpuGroup, charge)
	switch task.Status {
	case pod_status.Releasing:
		addCompute(ni.ReleasingSharedGPUsCompute, gpuGroup, charge)
		addCompute(ni.AllocatedSharedGPUsCompute, gpuGroup, charge)
	case pod_status.Pipelined:
		addCompute(ni.ReleasingSharedGPUsCompute, gpuGroup, -charge)
	default:
		addCompute(ni.AllocatedSharedGPUsCompute, gpuGroup, charge)
	}
}

func addCompute(ledger map[string]int64, gpuGroup string, delta int64) {
	if ledger[gpuGroup]+delta == 0 {
		delete(ledger, gpuGroup)
		return
	}
	ledger[gpuGroup] += delta
}

// GpuGroupComputeSharingMode returns the mode a GPU group runs, as set by its reservation pod or workloads.
func (ni *NodeInfo) GpuGroupComputeSharingMode(gpuGroup string) (schedulingv1alpha2.GPUComputeSharingMode, bool) {
	if mode, found := ni.getReservationPodGpuGroupComputeSharingMode(gpuGroup); found {
		return mode, true
	}
	return ni.getGpuGroupComputeSharingMode(gpuGroup)
}

// computeFitErrorReason is set when a compute pod would fit the node on memory alone. GPUs differ,
// so the reason carries no per-device detail: other GPUs may have the memory or the compute, none both.
func (ni *NodeInfo) computeFitErrorReason(task *pod_info.PodInfo) string {
	if task.GpuCompute == nil || !task.IsSharedGPURequest() ||
		!ni.lessEqualVectorsExcludingGPU(task.ResReqVector, ni.IdleVector) ||
		ni.getResourceGpuPortion(&task.GpuRequirement) > 1 {
		return ""
	}

	// Compute is the reason only if the GPUs fit on memory alone and not with compute too.
	idleWholeGpus := int64(math.Floor(ni.IdleVector.Get(resource_info.GPUIndex)))
	fittingIgnoringCompute, fitting := idleWholeGpus, int64(0)
	if ni.IsComputeWithinGpuCapacity(task) {
		fitting = idleWholeGpus
	}
	for gpuGroup := range ni.UsedSharedGPUsMemory {
		if ni.isTaskFitOnGpuGroupIgnoringCompute(task, gpuGroup) {
			fittingIgnoringCompute++
			if ni.enoughComputeOnGpu(task, gpuGroup, true) {
				fitting++
			}
		}
	}
	devices := task.GpuRequirement.GetNumOfGpuDevices()
	if fittingIgnoringCompute < devices || fitting >= devices {
		return ""
	}

	if task.GpuCompute.Mode == schedulingv1alpha2.GPUComputeSharingModeSMSharing {
		return fmt.Sprintf("node %s has no GPU with %d free compute chunks", ni.Name, task.GpuCompute.Request)
	}
	return fmt.Sprintf("node %s has no GPU with %d%% free compute", ni.Name, task.GpuCompute.Request)
}

func (ni *NodeInfo) isAllGpuReleased(gpuGroup string) bool {
	return ni.AllocatedSharedGPUsMemory[gpuGroup] == ni.ReleasingSharedGPUsMemory[gpuGroup]
}

func (ni *NodeInfo) GetUsedGpuPortion(gpuIdx string) (float64, error) {
	if ni.MemoryOfEveryGpuOnNode < DefaultGpuMemory || ni.MemoryOfEveryGpuOnNode == 0 {
		return 0, fmt.Errorf("node <%s> has invalid GPU memory", ni.Name)
	}

	return float64(ni.UsedSharedGPUsMemory[gpuIdx]) / float64(ni.MemoryOfEveryGpuOnNode), nil
}
