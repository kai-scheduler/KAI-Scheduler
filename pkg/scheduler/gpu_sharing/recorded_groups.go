// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package gpu_sharing

import (
	"math"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

// AllocateRecordedGPUGroups places a fractional task on the GPU groups already recorded on it. A group that no pod
// uses on the node stands for a whole GPU, like the group of a new shared GPU.
func AllocateRecordedGPUGroups(ssn *framework.Session, stmt *framework.Statement, task *pod_info.PodInfo,
	node *node_info.NodeInfo, mustPipeline bool) bool {
	newGPUs := 0.0
	canBind := !mustPipeline && node.IsTaskAllocatable(task)
	for _, group := range task.GPUGroupIDs() {
		if node.UsedSharedGPUsMemory[group] == 0 {
			newGPUs++
			continue
		}
		if !node.IsTaskFitOnGpuGroup(task, group) {
			return false
		}
		canBind = canBind && node.EnoughIdleResourcesOnGpu(&task.GpuRequirement, group)
	}
	idleGPUs := math.Floor(node.IdleVector.Get(resource_info.GPUIndex))
	if newGPUs > math.Floor(node.IdleVector.Get(resource_info.GPUIndex)+node.ReleasingVector.Get(resource_info.GPUIndex)) {
		return false
	}
	canBind = canBind && newGPUs <= idleGPUs
	return allocateSharedGPUTask(ssn, stmt, node, task, !canBind, false)
}
