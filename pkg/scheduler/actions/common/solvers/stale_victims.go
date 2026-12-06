// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"slices"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

func addVictimsLeftStale(session *framework.Session, sn *scenario.ByNodeScenario) {
	completed := map[common_info.PodGroupID]bool{}
	for _, job := range jobsThatMayGoStale(session, sn) {
		if left := runningPodsLeftStale(job, sn); len(left) > 0 {
			sn.AddPotentialVictimsTasks(left)
			completed[job.UID] = true
		}
	}
	if len(completed) == 0 {
		return
	}
	// Completing a broken gang makes its selected core and leftover tasks one
	// atomic eviction, independent of how the generator partitioned that job.
	groups := map[*podgroup_info.PodGroupInfo][]*pod_info.PodInfo{}
	jobGroups := map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{}
	var order []*podgroup_info.PodGroupInfo
	for _, task := range sn.PotentialVictimsTasks() {
		representative := sn.GetVictimJobRepresentativeById(task)
		if completed[task.Job] {
			if jobGroups[task.Job] == nil {
				jobGroups[task.Job] = representative
			}
			representative = jobGroups[task.Job]
		}
		if _, found := groups[representative]; !found {
			order = append(order, representative)
		}
		groups[representative] = append(groups[representative], task)
	}
	canonical := sn.NewSubScenario()
	for _, representative := range order {
		if completed[representative.UID] {
			canonical.AddPotentialVictimsTasks(groups[representative])
		} else {
			canonical.AddPotentialVictimsTasksWithRepresentative(groups[representative], representative)
		}
	}
	*sn = *canonical
}

func jobsThatMayGoStale(session *framework.Session, sn *scenario.ByNodeScenario) []*podgroup_info.PodGroupInfo {
	potential := sn.PotentialVictimsTasks()
	if len(potential) == 0 {
		return nil
	}
	jobs := map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{}
	evicted := map[*subgroup_info.PodSet]*int{}
	var mayGoStale []*podgroup_info.PodGroupInfo
	for i, tasks := range [][]*pod_info.PodInfo{potential, sn.RecordedVictimsTasks()} {
		for _, task := range tasks {
			job, found := jobs[task.Job]
			if !found && i == 0 {
				job = session.ClusterInfo.PodGroupInfos[task.Job]
				jobs[task.Job] = job
			}
			if job == nil || !pod_status.IsActiveUsedStatus(task.Status) {
				continue
			}
			podSet := job.PodSets[podSetName(task)]
			if podSet == nil {
				continue
			}
			n := evicted[podSet]
			if n == nil {
				n = new(int)
				evicted[podSet] = n
			}
			*n++
			if podSet.GetNumActiveUsedTasks()-*n == int(podSet.GetMinAvailable())-1 &&
				!slices.Contains(mayGoStale, job) {
				mayGoStale = append(mayGoStale, job)
			}
		}
	}
	return mayGoStale
}

func podSetName(task *pod_info.PodInfo) string {
	if task.SubGroupName != "" {
		return task.SubGroupName
	}
	return podgroup_info.DefaultSubGroup
}

func runningPodsLeftStale(job *podgroup_info.PodGroupInfo, sn *scenario.ByNodeScenario) []*pod_info.PodInfo {
	if job.IsStale() {
		return nil
	}
	evicted := map[common_info.PodID]bool{}
	for _, tasks := range [][]*pod_info.PodInfo{sn.PotentialVictimsTasks(), sn.RecordedVictimsTasks()} {
		for _, task := range tasks {
			if task.Job == job.UID {
				evicted[task.UID] = true
			}
		}
	}
	var kept, left []*pod_info.PodInfo
	for uid, task := range job.GetAllPodsMap() {
		if evicted[uid] {
			continue
		}
		kept = append(kept, task)
		if pod_status.IsActiveAllocatedStatus(task.Status) {
			left = append(left, task)
		}
	}
	if len(left) == 0 || !job.CloneWithTasks(kept).IsStale() {
		return nil
	}
	return left
}
