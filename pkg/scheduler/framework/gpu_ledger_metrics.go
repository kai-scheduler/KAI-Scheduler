// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
	commonconstants "github.com/kai-scheduler/api/constants"
)

const reservationGpuIndexAnnotation = "run.ai/reserve_for_gpu_index"

// publishGPULedger sets the GPU ledger gauges from the session's node snapshot.
func publishGPULedger(ssn *Session) {
	metrics.ResetGPULedger()

	nodePool := ssn.NodePoolName()
	for _, node := range ssn.ClusterInfo.Nodes {
		allocatable := node.AllocatableVector.Get(resource_info.GPUIndex)
		whole := node.UsedVector.Get(resource_info.GPUIndex)
		fractional := float64(node.GetNumberOfAllocatedSharedGPUs())
		metrics.UpdateNodeGPUs(node.Name, nodePool, allocatable, whole, fractional)

		if !node.GpuMemorySynced || node.MemoryOfEveryGpuOnNode <= 0 {
			continue
		}

		capacityBytes := float64(node.MemoryOfEveryGpuOnNode) * float64(node_info.BitToMib)
		metrics.UpdateNodeGPUMemoryCapacity(node.Name, nodePool, capacityBytes)

		gpuUUIDs := make(map[string]string)
		for _, pod := range node.PodInfos {
			if pod.Pod == nil || !pod_info.IsResourceReservationTask(pod.Pod) {
				continue
			}
			group := pod.Pod.Labels[commonconstants.GPUGroup]
			uuid := pod.Pod.Annotations[reservationGpuIndexAnnotation]
			if group != "" && uuid != "" {
				gpuUUIDs[group] = uuid
			}
		}

		for group, allocatedMiB := range node.AllocatedSharedGPUsMemory {
			if allocatedMiB <= 0 {
				continue
			}
			uuid, found := gpuUUIDs[group]
			if !found {
				continue
			}
			allocatedBytes := float64(allocatedMiB) * float64(node_info.BitToMib)
			metrics.UpdateGPUMemory(node.Name, nodePool, uuid, capacityBytes, allocatedBytes)
		}
	}
}
