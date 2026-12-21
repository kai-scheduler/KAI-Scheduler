// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package node_info

import (
	"fmt"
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

// getGpuMemoryFractionalOnNode returns the GPU portion that memory occupies, rounded up to whole hundredths of a GPU.
// The rounding is done in integers: in float64, 14/100*100 is 14.000000000000002 and would round up to 15.
func (ni *NodeInfo) getGpuMemoryFractionalOnNode(memory int64) float64 {
	hundredths := (memory*100 + ni.MemoryOfEveryGpuOnNode - 1) / ni.MemoryOfEveryGpuOnNode
	return float64(hundredths) / 100
}

// SharedGpuEvictions credits the GPUs that evicting tasks frees on their nodes, in the units the nodes charge for them. A
// shared GPU is charged as its allocated memory's portion rounded up to hundredths, so each eviction is credited the drop
// in that rounded portion, not the task's requested fraction: once every task sharing a GPU is evicted, the credits add up
// to exactly what the GPU was charged, and the GPU counts as whole again.
type SharedGpuEvictions struct {
	nodes   map[string]*NodeInfo
	evicted map[string]map[string]int64 // node name -> GPU group -> evicted memory
}

func NewSharedGpuEvictions(nodes map[string]*NodeInfo) *SharedGpuEvictions {
	return &SharedGpuEvictions{nodes: nodes, evicted: map[string]map[string]int64{}}
}

// Credit records the task's eviction and returns the GPUs it frees on its node. Callers credit each task once; a nil
// SharedGpuEvictions has no node data and credits the task's requested GPUs.
func (e *SharedGpuEvictions) Credit(task *pod_info.PodInfo) float64 {
	if e == nil {
		return task.AcceptedGpuRequirement.GetGpusQuota()
	}
	ni := e.nodes[task.NodeName]
	if ni == nil || !task.IsSharedGPUAllocation() || len(task.GPUGroupIDs()) == 0 {
		return task.AcceptedGpuRequirement.GetGpusQuota()
	}
	if e.evicted[task.NodeName] == nil {
		e.evicted[task.NodeName] = map[string]int64{}
	}
	evicted := e.evicted[task.NodeName]
	memory := ni.GetResourceGpuMemory(&task.GpuRequirement)
	freed := 0.0
	for _, gpuGroup := range task.GPUGroupIDs() {
		allocated := ni.AllocatedSharedGPUsMemory[gpuGroup]
		before := ni.allocatedSharedGpuPortion(allocated - evicted[gpuGroup])
		evicted[gpuGroup] += memory
		freed += before - ni.allocatedSharedGpuPortion(allocated-evicted[gpuGroup])
	}
	return freed
}

func (ni *NodeInfo) allocatedSharedGpuPortion(memory int64) float64 {
	if memory <= 0 {
		return 0
	}
	return ni.getGpuMemoryFractionalOnNode(memory)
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
	return ni.UsedSharedGPUsMemory[gpuGroup] != 0 &&
		ni.enoughResourcesOnGpu(&task.GpuRequirement, gpuGroup) &&
		!ni.isAllGpuReleased(gpuGroup) &&
		ni.IsGpuGroupComputeSharingModeCompatible(gpuGroup, task)
}

func (ni *NodeInfo) EnoughIdleResourcesOnGpu(resources *resource_info.GpuResourceRequirement, gpuGroup string) bool {
	if _, foundOnAllocated := ni.AllocatedSharedGPUsMemory[gpuGroup]; !foundOnAllocated {
		// If a gpu group is not found in allocated, it's an indication that this group is pipelined
		return false
	}
	return ni.MemoryOfEveryGpuOnNode-ni.AllocatedSharedGPUsMemory[gpuGroup]-ni.GetResourceGpuMemory(resources) >= 0
}

func (ni *NodeInfo) enoughResourcesOnGpu(resources *resource_info.GpuResourceRequirement, gpuGroup string) bool {
	return (ni.MemoryOfEveryGpuOnNode -
		ni.AllocatedSharedGPUsMemory[gpuGroup] +
		ni.ReleasingSharedGPUsMemory[gpuGroup] -
		ni.GetResourceGpuMemory(resources)) >= 0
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
