// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"cmp"
	"slices"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
)

type MinimalJobRepresentatives struct {
	representatives map[common_info.SchedulingConstraintsSignature]*podgroup_info.PodGroupInfo
}

func NewMinimalJobRepresentatives() *MinimalJobRepresentatives {
	return &MinimalJobRepresentatives{
		representatives: make(map[common_info.SchedulingConstraintsSignature]*podgroup_info.PodGroupInfo),
	}
}

func (m *MinimalJobRepresentatives) IsEasierToSchedule(otherJob *podgroup_info.PodGroupInfo) (bool, *podgroup_info.PodGroupInfo) {
	key := otherJob.GetSchedulingConstraintsSignature()

	representative, found := m.representatives[key]
	if !found {
		return true, nil
	}

	return jobEasierToScheduleComparison(otherJob, representative), representative
}

func (m *MinimalJobRepresentatives) UpdateRepresentative(newJob *podgroup_info.PodGroupInfo) {
	key := newJob.GetSchedulingConstraintsSignature()
	currentRepresentative, found := m.representatives[key]

	if found && !isPodGroupFootprintSmaller(newJob, currentRepresentative) {
		return
	}

	m.representatives[key] = newJob
}

func jobEasierToScheduleComparison(podGroup1, podGroup2 *podgroup_info.PodGroupInfo) bool {
	pendingTasks1 := podGroup1.GetPendingTasks()
	pendingTasks2 := podGroup2.GetPendingTasks()

	if len(pendingTasks1) == 0 || len(pendingTasks2) == 0 {
		return false
	}
	if len(pendingTasks2) > len(pendingTasks1) {
		// If pg2 has more pods than pg1, it might make it harder to schedule.
		return true
	}

	sortPendingTasks(pendingTasks1)
	sortPendingTasks(pendingTasks2)
	for i, failed := range pendingTasks2 {
		task := pendingTasks1[i]
		if task.GetSchedulingConstraintsSignature() != failed.GetSchedulingConstraintsSignature() {
			return true
		}
		if task.ResReqVector.LessEqual(failed.ResReqVector) && !failed.ResReqVector.LessEqual(task.ResReqVector) {
			return true
		}
	}

	return false
}

// isPodGroupFootprintSmaller checks that for every pod from podGroup1 there is a larger/equal pod from podGroup2
func isPodGroupFootprintSmaller(podGroup1, podGroup2 *podgroup_info.PodGroupInfo) bool {
	pendingTasks1 := podGroup1.GetPendingTasks()
	pendingTasks2 := podGroup2.GetPendingTasks()

	if len(pendingTasks1) == 0 || len(pendingTasks2) == 0 {
		return false
	}
	if len(pendingTasks1) > len(pendingTasks2) {
		return false
	}

	sortPendingTasks(pendingTasks1)
	sortPendingTasks(pendingTasks2)
	for i, task := range pendingTasks1 {
		other := pendingTasks2[i]
		if task.GetSchedulingConstraintsSignature() != other.GetSchedulingConstraintsSignature() ||
			!task.ResReqVector.LessEqual(other.ResReqVector) {
			return false
		}
	}

	return true
}

// Requests are interchangeable only among pods with the same placement constraints.
func sortPendingTasks(tasks []*pod_info.PodInfo) {
	slices.SortFunc(tasks, func(a, b *pod_info.PodInfo) int {
		if order := cmp.Compare(a.GetSchedulingConstraintsSignature(), b.GetSchedulingConstraintsSignature()); order != 0 {
			return order
		}
		return slices.Compare(a.ResReqVector, b.ResReqVector)
	})
}
