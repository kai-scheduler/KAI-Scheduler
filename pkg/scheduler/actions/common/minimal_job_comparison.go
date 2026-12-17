// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"bytes"
	"crypto/sha256"
	"reflect"
	"sort"

	resourceapi "k8s.io/api/resource/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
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

	pg1TasksResources := extractSortedResourceRequests(pendingTasks1)
	pg2TasksResources := extractSortedResourceRequests(pendingTasks2)

	for index := range pg1TasksResources {
		if index >= len(pg2TasksResources) {
			// If we reached until this point, pg1 is harder to schedule then pg2
			// for every pod in pg2, pg1 has at least one pod that is "not easier to schedule"
			return false
		}
		if pg1TasksResources[index].LessEqual(pg2TasksResources[index]) {
			if pg2TasksResources[index].LessEqual(pg1TasksResources[index]) {
				continue
			}
			return true
		}
	}

	pods1DraCmpData := extractPodsSortedDraComparisonData(pendingTasks1)
	pods2DraCmpData := extractPodsSortedDraComparisonData(pendingTasks2)

	for index := range pods1DraCmpData {
		if index >= len(pods2DraCmpData) {
			// If we reached until this point, pg1 is harder to schedule then pg2
			// for every pod in pg2, pg1 has at least one pod that is "not easier to schedule"
			return false
		}
		pod1DraCmpData := pods1DraCmpData[index]
		pod2DraCmpData := pods2DraCmpData[index]
		if len(pod2DraCmpData.requests) == 0 && len(pod1DraCmpData.requests) > 0 {
			continue // pg2 has no DRA requests, so it is easier to schedule for this pod
		}
		if !bytes.Equal(pod1DraCmpData.podDraSignature, pod2DraCmpData.podDraSignature) {
			return true
		}
		cmp := compareDraClaimsFor2Pods(pod1DraCmpData.requests, pod2DraCmpData.requests)
		if cmp == draClaimsSmaller || cmp == draClaimsIncomparable {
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

	pg1TasksResources := extractSortedResourceRequests(pendingTasks1)
	pg2TasksResources := extractSortedResourceRequests(pendingTasks2)

	for index := range pg1TasksResources {
		if !pg1TasksResources[index].LessEqual(pg2TasksResources[index]) {
			return false
		}
	}

	pods1DraCmpData := extractPodsSortedDraComparisonData(pendingTasks1)
	pods2DraCmpData := extractPodsSortedDraComparisonData(pendingTasks2)

	for index := range pods1DraCmpData {
		pod1DraCmpData := pods1DraCmpData[index]
		pod2DraCmpData := pods2DraCmpData[index]
		if !bytes.Equal(pod1DraCmpData.podDraSignature, pod2DraCmpData.podDraSignature) {
			return false
		}
		cmp := compareDraClaimsFor2Pods(pod1DraCmpData.requests, pod2DraCmpData.requests)
		if cmp == draClaimsLarger || cmp == draClaimsIncomparable || cmp == draClaimsMixedCounts {
			return false
		}
	}

	return true
}

func extractSortedResourceRequests(tasks []*pod_info.PodInfo) []resource_info.ResourceVector {
	tasksResources := make([]resource_info.ResourceVector, len(tasks))
	for i, task := range tasks {
		tasksResources[i] = task.ResReqVector
	}
	sort.Slice(tasksResources, func(i, j int) bool {
		return tasksResources[i].LessEqual(tasksResources[j])
	})
	return tasksResources
}

type singlePodDraComparisonData struct {
	hash     []byte
	count    int64
	capacity *resourceapi.CapacityRequirements
}

type podsDraComparisonBase struct {
	podDraSignature []byte
	requests        []singlePodDraComparisonData
}

func extractPodsSortedDraComparisonData(tasks []*pod_info.PodInfo) []podsDraComparisonBase {
	tasksDraCmpData := make([]podsDraComparisonBase, len(tasks))
	for taskI, task := range tasks {
		taskDraCmpData := make([]singlePodDraComparisonData, 0)
		for _, claim := range task.DraPodClaims {
			for _, request := range claim.Spec.Devices.Requests {
				if request.Exactly != nil {
					claimSig := pod_info.GetDraRequestSignature(request.Exactly)
					taskDraCmpData = append(taskDraCmpData, singlePodDraComparisonData{hash: []byte(claimSig), count: request.Exactly.Count, capacity: request.Exactly.Capacity})
				}
				if request.FirstAvailable != nil {
					// TODO: not supported yet. Maybe after somehow sorting the list by deviceClassName?
					continue
				}
			}
		}
		sort.Slice(taskDraCmpData, func(i, j int) bool {
			return bytes.Compare(taskDraCmpData[i].hash, taskDraCmpData[j].hash) < 0
		})

		taskDraSig := sha256.New()
		for _, req := range taskDraCmpData {
			taskDraSig.Write(req.hash)
		}
		if len(taskDraCmpData) == 0 {
			// Give a signature to an empty list of claims
			taskDraSig.Write([]byte{0})
		}
		tasksDraCmpData[taskI] = podsDraComparisonBase{
			podDraSignature: taskDraSig.Sum(nil),
			requests:        taskDraCmpData,
		}
	}

	sort.Slice(tasksDraCmpData, func(i, j int) bool {
		return bytes.Compare(tasksDraCmpData[i].podDraSignature, tasksDraCmpData[j].podDraSignature) < 0
	})

	return tasksDraCmpData
}

type draClaimsComparison int

const (
	draClaimsEqual draClaimsComparison = iota
	draClaimsSmaller
	draClaimsLarger
	draClaimsIncomparable
	draClaimsMixedCounts
)

func compareDraClaimsFor2Pods(claims1, claims2 []singlePodDraComparisonData) draClaimsComparison {
	hasSmaller, hasLarger := false, false
	for i := range claims1 {
		if !reflect.DeepEqual(claims1[i].capacity, claims2[i].capacity) {
			return draClaimsIncomparable
		}
		if claims1[i].count < claims2[i].count {
			hasSmaller = true
		} else if claims1[i].count > claims2[i].count {
			hasLarger = true
		}
		if hasSmaller && hasLarger {
			// Like a resource vector, a smaller count in one dimension cannot
			// compensate for a larger count in another dimension.
			return draClaimsMixedCounts
		}
	}

	switch {
	case hasSmaller:
		return draClaimsSmaller
	case hasLarger:
		return draClaimsLarger
	default:
		return draClaimsEqual
	}
}
