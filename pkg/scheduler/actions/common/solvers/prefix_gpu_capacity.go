// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"math"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
)

// prefixGPUCapacity is an optimistic total-capacity bound for the accumulated
// idle-GPU filter. It skips impossible prefixes, without skipping victim batches
// or changing which prefix is first passed to the retained filters.
type prefixGPUCapacity struct {
	required  float64
	available float64
}

func newPrefixGPUCapacity(sn *scenario.ByNodeScenario, nodes map[string]*node_info.NodeInfo) *prefixGPUCapacity {
	if sn == nil {
		return nil
	}
	bound := &prefixGPUCapacity{}
	for _, task := range sn.PendingTasks() {
		if !plainWholeGPU(task.GpuRequirement) {
			return nil
		}
		bound.required += task.GpuRequirement.GetGpusQuota()
	}
	if bound.required == 0 {
		return nil
	}
	for _, node := range nodes {
		idle, _ := node.GetSumOfIdleGPUs()
		releasing, _ := node.GetSumOfReleasingGPUs()
		capacity := idle + releasing
		// Integer accounting avoids amplifying the retained per-pod floating
		// tolerance into a stricter total bound. Other cases keep the old path.
		if math.IsInf(capacity, 0) || math.Trunc(capacity) != capacity {
			return nil
		}
		bound.available += max(0, capacity)
	}
	if !bound.addVictims(sn.RecordedVictimsTasks()) || !bound.addVictims(sn.PotentialVictimsTasks()) {
		return nil
	}
	return bound
}

func (bound *prefixGPUCapacity) addVictims(tasks []*pod_info.PodInfo) bool {
	for _, task := range tasks {
		if !wholeGPUVictim(task) || task.AcceptedGpuRequirement.GetGpusQuota() < 0 {
			return false
		}
		// Duplicate or already-releasing victims only make this bound more
		// optimistic. The retained filter still performs exact UID accounting.
		bound.available += task.AcceptedGpuRequirement.GetGpusQuota()
	}
	return true
}
