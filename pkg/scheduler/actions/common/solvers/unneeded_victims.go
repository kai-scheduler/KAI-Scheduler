// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
)

// victimsNotSharingPreemptorResources returns the potential victims that request none of the resources the
// preemptor's pending tasks request, such as a pod that requests only an extended resource no GPU job asks for.
// Evicting one can still help the preemptor, through pod anti-affinity or the node's pod limit for example, so the
// caller drops one only if the preemptor still fits without evicting it.
func victimsNotSharingPreemptorResources(solved *scenario.ByNodeScenario) map[common_info.PodID]bool {
	victims := map[common_info.PodID]bool{}
	for _, victim := range solved.PotentialVictimsTasks() {
		if !sharesRequestedResources(victim, solved.PendingTasks()) {
			victims[victim.UID] = true
		}
	}
	return victims
}

// sharesRequestedResources reports whether the victim requests a resource that any of the pending tasks requests.
// Every pod takes a pod slot, so pods are not counted. Two pods with resource claims are counted as sharing a resource.
func sharesRequestedResources(victim *pod_info.PodInfo, pendingTasks []*pod_info.PodInfo) bool {
	for _, task := range pendingTasks {
		if requestsGPUs(victim) && requestsGPUs(task) {
			return true
		}
		if hasClaims(victim) && hasClaims(task) {
			return true
		}
		for index, quantity := range victim.ResReqVector {
			if quantity <= 0 || index == resource_info.GPUIndex || index == resource_info.PodsIndex {
				continue
			}
			if victim.VectorMap == nil || requestOf(task, victim.VectorMap.ResourceAt(index)) > 0 {
				return true
			}
		}
	}
	return false
}

func requestsGPUs(task *pod_info.PodInfo) bool {
	return !task.GpuRequirement.IsEmpty() || task.ResReqVector.Get(resource_info.GPUIndex) > 0
}

func hasClaims(task *pod_info.PodInfo) bool {
	return (task.Pod != nil && len(task.Pod.Spec.ResourceClaims) > 0) || len(task.GetAllStorageClaims()) > 0
}

// requestOf returns how much of the named resource the task requests.
func requestOf(task *pod_info.PodInfo, name v1.ResourceName) float64 {
	if task.VectorMap == nil {
		return 0
	}
	return task.ResReqVector.Get(task.VectorMap.GetIndex(name))
}

// scenarioWithoutVictims returns a copy of the solved scenario without the given potential victims, or nil if that
// would drop no victim or every victim. A potential victim is dropped only with every other task of its batch, the
// tasks the scenario builder added together, so that a gang is evicted whole or not at all. Recorded victims are kept.
func scenarioWithoutVictims(
	solved *scenario.ByNodeScenario, unneeded map[common_info.PodID]bool,
) *scenario.ByNodeScenario {
	if len(unneeded) == 0 {
		return nil
	}
	batches, _, _ := buildVictimBatches(solved)

	reduced := solved.NewSubScenario()
	dropped := false
	keptVictims := len(solved.RecordedVictimsTasks())
	for _, batch := range batches {
		if allUnneeded(batch.tasks, unneeded) {
			dropped = true
			continue
		}
		reduced.AddPotentialVictimsTasksWithRepresentative(batch.tasks, batch.representative)
		keptVictims += len(batch.tasks)
	}
	if !dropped || keptVictims == 0 {
		return nil
	}
	return reduced
}

func allUnneeded(tasks []*pod_info.PodInfo, unneeded map[common_info.PodID]bool) bool {
	for _, task := range tasks {
		if !unneeded[task.UID] {
			return false
		}
	}
	return true
}
