// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package node_info

import (
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/api/utilities/resources"
)

// draDeviceKey uniquely identifies a physical DRA device on the node.
func draDeviceKey(result resourceapi.DeviceRequestAllocationResult) string {
	return result.Driver + "/" + result.Pool + "/" + result.Device
}

// allocatedGPUDeviceKeys returns the keys of all GPU devices allocated to the
// task via DRA ResourceClaims. Non-GPU devices and admin access allocations are
// ignored: they are not part of the GPU accounting that this dedup protects.
func (ni *NodeInfo) allocatedGPUDeviceKeys(task *pod_info.PodInfo) []string {
	var keys []string
	for _, claimAllocation := range task.ResourceClaimInfo {
		if claimAllocation == nil || claimAllocation.Allocation == nil {
			continue
		}
		for _, result := range claimAllocation.Allocation.Devices.Results {
			if !resources.IsGPUDeviceClass(result.Driver) || ptr.Deref(result.AdminAccess, false) {
				continue
			}
			keys = append(keys, draDeviceKey(result))
		}
	}
	return keys
}

// sharedDRAGpuDiscount returns the number of GPU devices the task requests via
// DRA claims that are already counted on this node for other pods. A task that
// shares an allocated device with a running pod does not need additional GPU
// capacity for that device.
func (ni *NodeInfo) sharedDRAGpuDiscount(task *pod_info.PodInfo) float64 {
	discount := 0.0
	for _, key := range ni.allocatedGPUDeviceKeys(task) {
		if ni.DRASharedDeviceRefCount[key] > 0 {
			discount++
		}
	}
	return discount
}

// dedupSharedDRAGpus removes from resourcesToTrack the GPU count that would
// double-count physical DRA devices already referenced by other pods on the
// node. It also updates the node's per-device reference count. It must be
// called once per addTaskResources, before the vector is added to UsedVector.
func (ni *NodeInfo) dedupSharedDRAGpus(task *pod_info.PodInfo, resourcesToTrack resource_info.ResourceVector) {
	current := resourcesToTrack.Get(resource_info.GPUIndex)
	if current <= 0 {
		// The task contributes no GPUs to the used vector (e.g. a resource
		// reservation task whose GPU index was zeroed). Tracking its devices
		// would both risk a negative deduction below and mask the reference
		// count of the real consuming pods, so leave the accounting untouched.
		return
	}

	releasing := 0
	if task.Status == pod_status.Releasing {
		releasing = 1
	}

	alreadyCounted, leftReleasing := 0.0, 0.0
	var firstCounted []string
	for _, key := range ni.allocatedGPUDeviceKeys(task) {
		wasReleasing := ni.isSharedDRADeviceReleasing(key)
		if ni.DRASharedDeviceRefCount[key] > 0 {
			// Another pod on this node already contributed this physical
			// device to the used vector: do not count it again.
			alreadyCounted++
		} else {
			firstCounted = append(firstCounted, key)
		}
		ni.DRASharedDeviceRefCount[key]++
		if _, tracked := ni.DRASharedDeviceReleasingRefCount[key]; tracked {
			ni.DRASharedDeviceReleasingRefCount[key] += releasing
		}
		if wasReleasing && !ni.isSharedDRADeviceReleasing(key) {
			// A pod that keeps the device joined pods that were all releasing it.
			leftReleasing++
		}
	}
	ni.addReleasingSharedDRAGpus(-leftReleasing)

	if alreadyCounted > current {
		// Never deduct more than the task's own GPU contribution.
		alreadyCounted = current
	}
	if alreadyCounted > 0 {
		resourcesToTrack.Set(resource_info.GPUIndex, current-alreadyCounted)
	}
	if current-alreadyCounted == float64(len(firstCounted)) {
		// The devices this task is the first to reference enter the vectors as
		// one GPU each, so each can move between used and releasing on its own.
		for _, key := range firstCounted {
			ni.DRASharedDeviceReleasingRefCount[key] = releasing
		}
	}
}

// releaseSharedDRAGpus is the inverse of dedupSharedDRAGpus: it decrements the
// per-device reference count and adds back the GPU count for devices that
// remain referenced by other pods (and were therefore never subtracted on this
// task's removal path). It must be called once per removeTaskResources.
func (ni *NodeInfo) releaseSharedDRAGpus(task *pod_info.PodInfo, resourcesToTrack resource_info.ResourceVector) {
	current := resourcesToTrack.Get(resource_info.GPUIndex)
	if current <= 0 {
		// Mirror of dedupSharedDRAGpus: a task that contributed no GPUs never
		// incremented the reference count, so it must not decrement it here.
		return
	}

	stillShared, becameReleasing := 0.0, 0.0
	for _, key := range ni.allocatedGPUDeviceKeys(task) {
		wasReleasing := ni.isSharedDRADeviceReleasing(key)
		if ni.DRASharedDeviceRefCount[key] > 1 {
			// The device stays referenced by another pod after this removal:
			// it must remain in the used vector, so this task's removal must
			// not subtract it.
			stillShared++
		}
		if ni.DRASharedDeviceRefCount[key] > 0 {
			ni.DRASharedDeviceRefCount[key]--
		}
		if ni.DRASharedDeviceRefCount[key] == 0 {
			delete(ni.DRASharedDeviceRefCount, key)
			delete(ni.DRASharedDeviceReleasingRefCount, key)
		} else if _, tracked := ni.DRASharedDeviceReleasingRefCount[key]; tracked && task.Status == pod_status.Releasing {
			ni.DRASharedDeviceReleasingRefCount[key]--
		}
		if !wasReleasing && ni.isSharedDRADeviceReleasing(key) {
			// The last pod that kept the device left; the remaining ones all release it.
			becameReleasing++
		}
	}
	ni.addReleasingSharedDRAGpus(becameReleasing)

	if stillShared > current {
		// Never add back more than the task's own GPU contribution.
		stillShared = current
	}
	if stillShared > 0 {
		resourcesToTrack.Set(resource_info.GPUIndex, current-stillShared)
	}
}

// isSharedDRADeviceReleasing reports whether every pod that references the device is Releasing.
// It is false for a device that DRASharedDeviceReleasingRefCount does not track.
func (ni *NodeInfo) isSharedDRADeviceReleasing(key string) bool {
	releasing, tracked := ni.DRASharedDeviceReleasingRefCount[key]
	return tracked && releasing == ni.DRASharedDeviceRefCount[key]
}

// addReleasingSharedDRAGpus moves shared DRA devices into or out of the releasing vector when the
// pods that reference them change between all Releasing and not. A node without allocatable GPUs
// tracks none in its vectors, as in addTaskResources.
func (ni *NodeInfo) addReleasingSharedDRAGpus(gpus float64) {
	if gpus == 0 || ni.AllocatableVector.Get(resource_info.GPUIndex) == 0 {
		return
	}
	ni.ReleasingVector.Set(resource_info.GPUIndex, ni.ReleasingVector.Get(resource_info.GPUIndex)+gpus)
}
