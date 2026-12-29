// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package dynamicresources

import (
	"fmt"

	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/dynamic-resource-allocation/structured"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/api/utilities/resources"
)

// recordedDevicesFit checks that the devices recorded on the task still exist and are free. The allocate handler
// reuses them without a check. Shared capacity and partitionable device counters are not checked.
func (drap *draPlugin) recordedDevicesFit(
	task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, nodeInfo *node_info.NodeInfo,
) error {
	allocations, err := drap.recordedAllocations(task)
	if err != nil || len(allocations) == 0 {
		return err
	}

	state, err := drap.manager.ResourceClaims().GatherAllocatedState()
	if err != nil {
		return fmt.Errorf("failed to gather allocated device state: %v", err)
	}
	slices, err := drap.manager.ResourceSlices().ListWithDeviceTaintRules()
	if err != nil {
		return fmt.Errorf("failed to list resource slices: %v", err)
	}
	existing := sets.New[structured.DeviceID]()
	for _, slice := range slices {
		for _, device := range slice.Spec.Devices {
			existing.Insert(structured.MakeDeviceID(slice.Spec.Driver, slice.Spec.Pool.Name, device.Name))
		}
	}

	for _, allocation := range allocations {
		if !allocationMatchesNode(allocation, nodeInfo.Node) {
			return fmt.Errorf("recorded devices are not available on node %s", nodeInfo.Name)
		}
		for _, result := range allocation.Devices.Results {
			id := structured.MakeDeviceID(result.Driver, result.Pool, result.Device)
			if !existing.Has(id) {
				return fmt.Errorf("recorded device %s does not exist", id)
			}
			if result.AdminAccess != nil && *result.AdminAccess {
				continue
			}
			if state.AllocatedDevices.Has(id) {
				return fmt.Errorf("recorded device %s is in use", id)
			}
		}
	}
	return nil
}

// recordedAllocations returns the allocations the allocate handler would reuse.
func (drap *draPlugin) recordedAllocations(task *pod_info.PodInfo) ([]*resourceapi.AllocationResult, error) {
	if drap.manager == nil {
		return nil, nil
	}
	var allocations []*resourceapi.AllocationResult
	for _, podClaim := range task.Pod.Spec.ResourceClaims {
		info := task.ResourceClaimInfo[podClaim.Name]
		if info == nil || info.Allocation == nil {
			continue
		}
		claimName, err := resources.GetResourceClaimName(task.Pod, &podClaim)
		if err != nil {
			return nil, err
		}
		claim, err := drap.manager.ResourceClaims().Get(task.Namespace, claimName)
		if err != nil {
			return nil, fmt.Errorf("failed to get resource claim %s/%s: %v", task.Namespace, claimName, err)
		}
		// A live allocation of a shared claim wins over the recorded one.
		if claim.Status.Allocation == nil {
			allocations = append(allocations, info.Allocation)
		}
	}
	if extended := task.ExtendedResourceClaim; extended != nil && extended.Allocation != nil && extended.Allocation.Allocation != nil {
		allocations = append(allocations, extended.Allocation.Allocation)
	}
	return allocations, nil
}
