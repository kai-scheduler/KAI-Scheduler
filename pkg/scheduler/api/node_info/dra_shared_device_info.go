// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package node_info

import (
	"slices"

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

// AllocatedDRAGPUDeviceKeys returns the keys of all GPU devices allocated to the
// task via DRA ResourceClaims. Non-GPU devices and admin access allocations are
// ignored: they are not part of the GPU accounting that this dedup protects.
func AllocatedDRAGPUDeviceKeys(task *pod_info.PodInfo) []string {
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
	for _, key := range AllocatedDRAGPUDeviceKeys(task) {
		if ni.DRASharedDeviceRefCount[key].hasReferences() {
			discount++
		}
	}
	return discount
}

// DRADeviceRefs counts the pods on a node that reference one physical DRA GPU
// device, split by how each pod's status books it.
type DRADeviceRefs struct {
	Active    int
	Releasing int
	Pipelined int
}

func (r DRADeviceRefs) hasReferences() bool {
	return r.Active > 0 || r.Releasing > 0 || r.Pipelined > 0
}

func (r *DRADeviceRefs) add(status pod_status.PodStatus, delta int) {
	switch status {
	case pod_status.Releasing:
		r.Releasing += delta
	case pod_status.Pipelined:
		r.Pipelined += delta
	default: // active
		r.Active += delta
	}
}

// draGpuDelta is the change in the node's GPU vectors caused by one task's
// DRA GPU devices.
type draGpuDelta struct {
	used, idle, releasing float64
}

// contribution is what one device adds to the node's GPU vectors, given
// the pods that reference it. The device is counted once however many pods
// share it. It is releasing only while every reference is releasing: an active
// or pipelined reference keeps it taken. A device referenced only by pipelined
// pods takes releasing capacity and leaves idle alone, as a pipelined task does.
func (r DRADeviceRefs) contribution() draGpuDelta {
	switch {
	case !r.hasReferences():
		return draGpuDelta{}
	case r.Active > 0 || (r.Releasing > 0 && r.Pipelined > 0):
		return draGpuDelta{used: 1, idle: -1}
	case r.Releasing > 0: // just releasing
		return draGpuDelta{used: 1, idle: -1, releasing: 1}
	default: // just pipelined
		return draGpuDelta{used: 1, releasing: -1}
	}
}

// trackSharedDRAGpus books the task's DRA GPU devices per physical device
// instead of per pod. It removes them from resourcesToTrack and returns the
// change to the node's GPU vectors, so a device referenced by several pods is
// counted once and is releasing only while all of them are.
// delta is +1 when the task is added to the node and -1 when it is removed.
func (ni *NodeInfo) trackSharedDRAGpus(
	task *pod_info.PodInfo, resourcesToTrack resource_info.ResourceVector, delta int,
) draGpuDelta {
	current := resourcesToTrack.Get(resource_info.GPUIndex)
	if current <= 0 {
		// The task contributes no GPUs to the used vector (e.g. a resource
		// reservation task whose GPU index was zeroed). Tracking its devices
		// would mask the references of the real consuming pods.
		return draGpuDelta{}
	}

	deviceKeys := AllocatedDRAGPUDeviceKeys(task)
	if float64(len(deviceKeys)) > current {
		// This case can happen when there is a discrepancy between the device class name
		// detected as a gpu class and the driver name.
		// Never book more devices than the task's own GPU contribution. Sort
		// so that removal books the same devices as the add did.
		slices.Sort(deviceKeys)
		deviceKeys = deviceKeys[:int(current)]
	}

	var change draGpuDelta
	for _, deviceKey := range deviceKeys {
		refs := ni.DRASharedDeviceRefCount[deviceKey]
		before := refs.contribution()
		refs.add(task.Status, delta)
		after := refs.contribution()
		if !refs.hasReferences() {
			delete(ni.DRASharedDeviceRefCount, deviceKey)
		} else {
			ni.DRASharedDeviceRefCount[deviceKey] = refs
		}
		change.used += after.used - before.used
		change.idle += after.idle - before.idle
		change.releasing += after.releasing - before.releasing
	}

	resourcesToTrack.Set(resource_info.GPUIndex, current-float64(len(deviceKeys)))
	return change
}

// applySharedDRAGpus adds the change returned by trackSharedDRAGpus to the
// node's GPU vectors.
func (ni *NodeInfo) applySharedDRAGpus(change draGpuDelta) {
	if ni.AllocatableVector.Get(resource_info.GPUIndex) == 0 {
		// Mirror the zeroing of resources the node does not expose.
		return
	}
	ni.UsedVector.Set(resource_info.GPUIndex, ni.UsedVector.Get(resource_info.GPUIndex)+change.used)
	ni.IdleVector.Set(resource_info.GPUIndex, ni.IdleVector.Get(resource_info.GPUIndex)+change.idle)
	ni.ReleasingVector.Set(resource_info.GPUIndex,
		ni.ReleasingVector.Get(resource_info.GPUIndex)+change.releasing)
}
