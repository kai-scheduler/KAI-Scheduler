// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
)

// VictimsReallocatableInOnePass reports whether simulating the scenario can place every one of its victims
// again. The simulation (common.TryToVirtuallyAllocatePreemptor) allocates each victim job once, one
// VictimReallocation step, and that step places back at most podgroup_info.MaxTasksReallocatedInOneStep tasks
// of a PodSet. A scenario that evicts more of a PodSet, such as two replicas of an elastic job, leaves some of
// them releasing however much room the cluster has.
func VictimsReallocatableInOnePass(scenario api.ScenarioInfo) bool {
	for _, victim := range scenario.GetVictims() {
		if victim.Job == nil || victim.Job.IsResizeStandIn() {
			continue
		}
		evicted := map[*subgroup_info.PodSet]int{}
		counted := map[common_info.PodID]bool{}
		for _, task := range victim.Tasks {
			if counted[task.UID] || !pod_status.IsActiveAllocatedStatus(task.Status) {
				continue
			}
			counted[task.UID] = true
			if podSet := podSetOf(victim.Job, task.SubGroupName); podSet != nil {
				evicted[podSet]++
			}
		}
		for podSet, count := range evicted {
			if count > podgroup_info.MaxTasksReallocatedInOneStep(podSet, count) {
				return false
			}
		}
	}
	return true
}

func podSetOf(job *podgroup_info.PodGroupInfo, subGroupName string) *subgroup_info.PodSet {
	if subGroupName == "" {
		subGroupName = podgroup_info.DefaultSubGroup
	}
	return job.GetAllPodSets()[subGroupName]
}
