// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"slices"
	"strings"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

// addVictimsLeftStale adds a victim job's other running pods to the scenario when its victims would leave it
// stale. Generators may pick only part of a job, e.g. its pods on one node.
func addVictimsLeftStale(session *framework.Session, sn *scenario.ByNodeScenario) {
	if len(sn.PotentialVictimsTasks()) == 0 {
		return
	}
	for _, job := range jobsThatMayGoStale(session, sn) {
		if left := runningPodsLeftStale(job, sn); len(left) > 0 {
			sn.AddPotentialVictimsTasks(left)
		}
	}
}

// jobsThatMayGoStale returns the victim jobs where a pod set that meets its minimum now would drop below it.
// If no pod set drops, the job keeps its gang state and the full check is skipped.
func jobsThatMayGoStale(session *framework.Session, sn *scenario.ByNodeScenario) []*podgroup_info.PodGroupInfo {
	type podSetVictims struct {
		job   *podgroup_info.PodGroupInfo
		count int
	}
	byPodSet := map[*subgroup_info.PodSet]*podSetVictims{}
	jobs := map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{}

	count := func(task *pod_info.PodInfo, potential bool) {
		if !pod_status.IsActiveUsedStatus(task.Status) {
			return
		}
		job, found := jobs[task.Job]
		if !found {
			if !potential {
				return
			}
			if job = session.ClusterInfo.PodGroupInfos[task.Job]; job == nil {
				return
			}
			jobs[task.Job] = job
		}
		podSet := job.PodSets[podSetName(task)]
		if podSet == nil {
			return
		}
		if v := byPodSet[podSet]; v != nil {
			v.count++
		} else {
			byPodSet[podSet] = &podSetVictims{job: job, count: 1}
		}
	}
	for _, task := range sn.PotentialVictimsTasks() {
		count(task, true)
	}
	for _, task := range sn.RecordedVictimsTasks() {
		count(task, false)
	}

	var mayGoStale []*podgroup_info.PodGroupInfo
	for podSet, v := range byPodSet {
		active, minAvailable := podSet.GetNumActiveUsedTasks(), int(podSet.GetMinAvailable())
		if active >= minAvailable && active-v.count < minAvailable && !slices.Contains(mayGoStale, v.job) {
			mayGoStale = append(mayGoStale, v.job)
		}
	}
	slices.SortFunc(mayGoStale, func(a, b *podgroup_info.PodGroupInfo) int {
		return strings.Compare(string(a.UID), string(b.UID))
	})
	return mayGoStale
}

// runningPodsLeftStale returns the job's running pods the scenario does not evict, if keeping only them makes
// the job stale.
func runningPodsLeftStale(job *podgroup_info.PodGroupInfo, sn *scenario.ByNodeScenario) []*pod_info.PodInfo {
	if job.IsStale() {
		return nil
	}
	evicted := map[common_info.PodID]struct{}{}
	for _, tasks := range [][]*pod_info.PodInfo{sn.PotentialVictimsTasks(), sn.RecordedVictimsTasks()} {
		for _, task := range tasks {
			if task.Job == job.UID {
				evicted[task.UID] = struct{}{}
			}
		}
	}
	var kept, left []*pod_info.PodInfo
	for uid, task := range job.GetAllPodsMap() {
		if _, found := evicted[uid]; found {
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
	slices.SortFunc(left, func(a, b *pod_info.PodInfo) int {
		return strings.Compare(string(a.UID), string(b.UID))
	})
	return left
}

func podSetName(task *pod_info.PodInfo) string {
	if task.SubGroupName != "" {
		return task.SubGroupName
	}
	return podgroup_info.DefaultSubGroup
}
