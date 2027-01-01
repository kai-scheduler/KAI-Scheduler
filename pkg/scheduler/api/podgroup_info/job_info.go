/*
Copyright 2017 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package podgroup_info

import (
	"crypto/sha256"
	"fmt"
	"time"

	"golang.org/x/exp/maps"
	"golang.org/x/exp/slices"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/safe_to_disrupt"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	commonconstants "github.com/kai-scheduler/api/constants"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

const (
	OverCapacity        = "OverCapacity"
	PodSchedulingErrors = "PodSchedulingErrors"
	DefaultSubGroup     = "default"
)

type StalenessInfo struct {
	TimeStamp *time.Time
	Stale     bool
}

type PodGroupInfos struct {
	PodGroupInfos []*PodGroupInfo
}

type PodGroupInfo struct {
	UID common_info.PodGroupID

	Name           string
	Namespace      string
	NamespacedName string

	Queue common_info.QueueID

	Priority       int32
	Preemptibility enginev2alpha2.Preemptibility

	JobFitErrors   []common_info.JobFitError
	TasksFitErrors map[common_info.PodID]*common_info.TasksFitErrors

	AllocatedVector resource_info.ResourceVector
	VectorMap       *resource_info.ResourceVectorMap

	CreationTimestamp     metav1.Time
	LastStartTimestamp    *time.Time
	LastEvictionTimestamp *time.Time
	PodGroup              *enginev2alpha2.PodGroup
	PodGroupUID           types.UID

	RootSubGroupSet      *subgroup_info.SubGroupSet
	PodSets              map[string]*subgroup_info.PodSet
	InvalidSubGroupTasks pod_info.PodsMap

	// CorePodNames is the sorted core (minimal satisfying) pod set published to the PodGroup status
	// for semi-preemptible jobs. Filled at session close; nil for all other jobs.
	CorePodNames []string

	// SearchBackoffUntil maps each action that skips the job, because its scenario searches for the
	// job found no solution, to the time the skip ends.
	SearchBackoffUntil map[string]time.Time

	StalenessInfo

	schedulingConstraintsSignature common_info.SchedulingConstraintsSignature

	// inner cache
	allPodsMap                              *pod_info.PodsMap
	tasksToAllocateByMode                   map[taskAllocationCacheMode][]*pod_info.PodInfo
	tasksToAllocateInitResourceVectorByMode map[taskAllocationCacheMode]resource_info.ResourceVector
	PodStatusIndex                          map[pod_status.PodStatus]pod_info.PodsMap
	activeAllocatedCount                    *int
	aliveTasksRequestedGPUs                 *float64
	hasRunningPod                           *bool
}

func NewPodGroupInfo(uid common_info.PodGroupID, tasks ...*pod_info.PodInfo) *PodGroupInfo {
	return NewPodGroupInfoWithVectorMap(uid, resource_info.NewResourceVectorMap(), tasks...)
}

func NewPodGroupInfoWithVectorMap(uid common_info.PodGroupID, vectorMap *resource_info.ResourceVectorMap, tasks ...*pod_info.PodInfo) *PodGroupInfo {
	defaultSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	defaultSubGroupSet.AddPodSet(subgroup_info.NewPodSet(DefaultSubGroup, 1, nil))

	podGroupInfo := &PodGroupInfo{
		UID:             uid,
		AllocatedVector: resource_info.NewResourceVector(vectorMap),
		VectorMap:       vectorMap,

		JobFitErrors:   make([]common_info.JobFitError, 0),
		TasksFitErrors: make(map[common_info.PodID]*common_info.TasksFitErrors),

		PodStatusIndex: map[pod_status.PodStatus]pod_info.PodsMap{},

		StalenessInfo: StalenessInfo{
			TimeStamp: nil,
			Stale:     false,
		},
		RootSubGroupSet:      defaultSubGroupSet,
		PodSets:              defaultSubGroupSet.GetDescendantPodSets(),
		InvalidSubGroupTasks: pod_info.PodsMap{},

		LastStartTimestamp:    nil,
		LastEvictionTimestamp: nil,
		activeAllocatedCount:  ptr.To(0),
		hasRunningPod:         ptr.To(false),
	}

	for _, task := range tasks {
		podGroupInfo.AddTaskInfo(task)
	}

	return podGroupInfo
}

func (pgi *PodGroupInfo) GetAllPodsMap() pod_info.PodsMap {
	if pgi.allPodsMap != nil {
		return *pgi.allPodsMap
	}
	totalPods := 0
	for _, podSet := range pgi.PodSets {
		totalPods += len(podSet.GetPodInfos())
	}

	allPods := make(pod_info.PodsMap, totalPods)
	for _, subGroup := range pgi.PodSets {
		for podId, podInfo := range subGroup.GetPodInfos() {
			allPods[podId] = podInfo
		}
	}
	pgi.allPodsMap = &allPods
	return allPods
}

func (pgi *PodGroupInfo) GetAllAllocatedPods() []*pod_info.PodInfo {
	podsMap := pgi.GetAllPodsMap()
	allocated := make([]*pod_info.PodInfo, 0, len(podsMap))
	for _, task := range podsMap {
		if pod_status.IsActiveAllocatedStatus(task.Status) {
			allocated = append(allocated, task)
		}
	}
	return allocated
}

func (pgi *PodGroupInfo) GetAllPodSets() map[string]*subgroup_info.PodSet {
	return pgi.PodSets
}

// ResolveTopologyAliases rewrites every subgroup/podset topology constraint's level strings to the
// canonical node labels, using per-topology alias maps (topology name -> alias -> nodeLabel). It is
// applied once when the snapshot is built, so every downstream consumer (topology plugin, solvers)
// reads canonical labels and never has to resolve aliases itself.
func (pgi *PodGroupInfo) ResolveTopologyAliases(aliasesByTopology map[string]map[string]string) {
	if pgi.RootSubGroupSet == nil || len(aliasesByTopology) == 0 {
		return
	}
	resolveSubGroupSetTopologyAliases(pgi.RootSubGroupSet, aliasesByTopology)
}

func resolveSubGroupSetTopologyAliases(
	subGroupSet *subgroup_info.SubGroupSet, aliasesByTopology map[string]map[string]string,
) {
	if subGroupSet == nil {
		return
	}
	if constraint := subGroupSet.GetTopologyConstraint(); constraint != nil {
		constraint.ResolveAliases(aliasesByTopology[constraint.Topology])
	}
	for _, podSet := range subGroupSet.GetDirectPodSets() {
		if constraint := podSet.GetTopologyConstraint(); constraint != nil {
			constraint.ResolveAliases(aliasesByTopology[constraint.Topology])
		}
	}
	for _, child := range subGroupSet.GetDirectSubgroupsSets() {
		resolveSubGroupSetTopologyAliases(child, aliasesByTopology)
	}
}

func (pgi *PodGroupInfo) IsPreemptibleJob() bool {
	return pgi.Preemptibility == enginev2alpha2.Preemptible
}

// IsSafeToDisrupt reports whether the podgroup's pods may be evicted for reasons other than fairness or
// priority, such as consolidation.
func (pgi *PodGroupInfo) IsSafeToDisrupt() bool {
	return pgi.PodGroup == nil || safe_to_disrupt.FromAnnotations(pgi.PodGroup.Annotations)
}

// PreemptionDelayEnd returns the earliest time this podgroup may trigger eviction
// of other workloads, or nil when no preemption delay is configured.
func (pgi *PodGroupInfo) PreemptionDelayEnd() *time.Time {
	if pgi.PodGroup == nil || pgi.PodGroup.Spec.PreemptionDelay == nil ||
		pgi.PodGroup.Spec.PreemptionDelay.Duration <= 0 {
		return nil
	}
	anchor := pgi.CreationTimestamp.Time
	if pgi.LastEvictionTimestamp != nil && pgi.LastEvictionTimestamp.After(anchor) {
		anchor = *pgi.LastEvictionTimestamp
	}
	end := anchor.Add(pgi.PodGroup.Spec.PreemptionDelay.Duration)
	return &end
}

func (pgi *PodGroupInfo) IsWithinPreemptionDelay(now time.Time) bool {
	end := pgi.PreemptionDelayEnd()
	return end != nil && now.Before(*end)
}

// IsSemiPreemptibleJob reports whether only the job's core (minimal satisfying shape) is protected,
// leaving everything above it elastic and reclaimed first.
func (pgi *PodGroupInfo) IsSemiPreemptibleJob() bool {
	return pgi.Preemptibility == enginev2alpha2.SemiPreemptible
}

func (pgi *PodGroupInfo) HasEvictableTasks() bool {
	return pgi.IsPreemptibleJob() || pgi.IsSemiPreemptibleJob()
}

func (pgi *PodGroupInfo) SetPodGroup(pg *enginev2alpha2.PodGroup) {
	pgi.Name = pg.Name
	pgi.Namespace = pg.Namespace
	pgi.NamespacedName = fmt.Sprintf("%s/%s", pgi.Namespace, pgi.Name)
	pgi.Queue = common_info.QueueID(pg.Spec.Queue)
	pgi.CreationTimestamp = pg.GetCreationTimestamp()
	pgi.PodGroup = pg
	pgi.PodGroupUID = pg.UID
	err := pgi.setSubGroups(pg)
	if err != nil {
		log.InfraLogger.V(7).Do(func() {
			log.InfraLogger.Warningf("Failed to set subgroups for podgroup <%s> err: %v",
				pg.Namespace, pg.Name)
		})
	}

	if pg.Annotations[commonconstants.StalePodgroupTimeStamp] != "" {
		staleTimeStamp, err := time.Parse(time.RFC3339, pg.Annotations[commonconstants.StalePodgroupTimeStamp])
		if err != nil {
			log.InfraLogger.V(7).Do(func() {
				log.InfraLogger.Warningf("Failed to parse stale timestamp for podgroup <%s> err: %v",
					pgi.NamespacedName, err)
			})
		} else {
			pgi.StalenessInfo.TimeStamp = &staleTimeStamp
			pgi.StalenessInfo.Stale = true
		}
	}

	if pg.Annotations[commonconstants.LastStartTimeStamp] != "" {
		startTime, err := time.Parse(time.RFC3339, pg.Annotations[commonconstants.LastStartTimeStamp])
		if err != nil {
			log.InfraLogger.V(7).Do(func() {
				log.InfraLogger.Warningf("Failed to parse start timestamp for podgroup <%s> err: %v",
					pgi.NamespacedName, err)
			})
		} else {
			pgi.LastStartTimestamp = &startTime
		}
	}

	if pg.Annotations[commonconstants.LastEvictionTimeStamp] != "" {
		evictionTime, err := time.Parse(time.RFC3339, pg.Annotations[commonconstants.LastEvictionTimeStamp])
		if err != nil {
			log.InfraLogger.V(7).Do(func() {
				log.InfraLogger.Warningf("Failed to parse eviction timestamp for podgroup <%s> err: %v",
					pgi.NamespacedName, err)
			})
		} else {
			pgi.LastEvictionTimestamp = &evictionTime
		}
	}

	log.InfraLogger.V(7).Do(func() {
		log.InfraLogger.Infof(
			"SetPodGroup. podGroupName=<%s>, PodGroupUID=<%s> pgi.PodGroupIndex=<%d>",
			pgi.Name, pgi.PodGroupUID)
	})
}

func (pgi *PodGroupInfo) setSubGroups(podGroup *enginev2alpha2.PodGroup) error {
	rootSubGroupSet, err := subgroup_info.FromPodGroup(podGroup)
	if err != nil {
		return err
	}
	pgi.RootSubGroupSet = rootSubGroupSet
	podSets := rootSubGroupSet.GetDescendantPodSets()
	if len(podSets) > 0 {
		pgi.PodSets = podSets
	} else {
		if defaultPodSet, found := pgi.PodSets[DefaultSubGroup]; found {
			minAvail := int32(1)
			if podGroup.Spec.MinMember != nil {
				minAvail = *podGroup.Spec.MinMember
			}
			defaultPodSet.SetMinAvailable(minAvail)
			rootSubGroupSet.AddPodSet(defaultPodSet)
		}
	}
	pgi.invalidateTasksCache()
	return nil
}

func (pgi *PodGroupInfo) addTaskIndex(ti *pod_info.PodInfo) {
	if _, found := pgi.PodStatusIndex[ti.Status]; !found {
		pgi.PodStatusIndex[ti.Status] = pod_info.PodsMap{}
	}

	pgi.PodStatusIndex[ti.Status][ti.UID] = ti
	if pgi.allPodsMap != nil {
		(*pgi.allPodsMap)[ti.UID] = ti
	}
	if pod_status.IsActiveAllocatedStatus(ti.Status) {
		pgi.activeAllocatedCount = ptr.To(*pgi.activeAllocatedCount + 1)
	}
	if isRunningPhase(ti) {
		pgi.hasRunningPod = ptr.To(true)
	}

	pgi.invalidateTasksCache()
}

func (pgi *PodGroupInfo) AddTaskInfo(ti *pod_info.PodInfo) {
	taskSubGroupName := DefaultSubGroup
	if ti.SubGroupName != "" {
		taskSubGroupName = ti.SubGroupName
	}
	podSet, found := pgi.PodSets[taskSubGroupName]
	if !found {
		log.InfraLogger.Warningf("AddTaskInfo for task <%s/%s> of podGroup: <%s/%s>: SubGroup not found <%s>", ti.Namespace, ti.Name, pgi.Namespace, pgi.Name, taskSubGroupName)
		pgi.addInvalidSubGroupTask(ti, taskSubGroupName)
		return
	}

	podSet.AssignTask(ti)
	pgi.addTaskIndex(ti)

	if pod_status.AllocatedStatus(ti.Status) {
		pgi.AllocatedVector.Add(ti.ResReqVector)
	}
}

func (pgi *PodGroupInfo) UpdateTaskStatus(task *pod_info.PodInfo, status pod_status.PodStatus) error {
	// Reset the task state
	if err := pgi.resetTaskState(task); err != nil {
		return err
	}

	// Update task's status to the target status
	task.Status = status
	pgi.AddTaskInfo(task)

	return nil
}

func (pgi *PodGroupInfo) deleteTaskIndex(ti *pod_info.PodInfo) {
	if tasks, found := pgi.PodStatusIndex[ti.Status]; found {
		delete(tasks, ti.UID)
		if pgi.allPodsMap != nil {
			delete(*pgi.allPodsMap, ti.UID)
		}
		if pod_status.IsActiveAllocatedStatus(ti.Status) {
			pgi.activeAllocatedCount = ptr.To(*pgi.activeAllocatedCount - 1)
		}

		if len(tasks) == 0 {
			delete(pgi.PodStatusIndex, ti.Status)
		}

		pgi.invalidateTasksCache()
	}
}

func (pgi *PodGroupInfo) invalidateTasksCache() {
	pgi.allPodsMap = nil
	pgi.tasksToAllocateByMode = nil
	pgi.tasksToAllocateInitResourceVectorByMode = nil
	pgi.aliveTasksRequestedGPUs = nil
}

func (pgi *PodGroupInfo) GetActiveAllocatedTasksCount() int {
	if pgi.activeAllocatedCount == nil {
		var taskCount int
		for _, task := range pgi.GetAllPodsMap() {
			if pod_status.IsActiveAllocatedStatus(task.Status) {
				taskCount++
			}
		}
		pgi.activeAllocatedCount = ptr.To(taskCount)
	}
	return *pgi.activeAllocatedCount
}

// HasRunningPod uses the pod phase, since reclaim marks victims Releasing while it tries out evictions.
func (pgi *PodGroupInfo) HasRunningPod() bool {
	if pgi.hasRunningPod == nil {
		pgi.hasRunningPod = ptr.To(false)
		for _, task := range pgi.GetAllPodsMap() {
			if isRunningPhase(task) {
				pgi.hasRunningPod = ptr.To(true)
				break
			}
		}
	}
	return *pgi.hasRunningPod
}

func isRunningPhase(task *pod_info.PodInfo) bool {
	return task.Pod != nil && task.Pod.Status.Phase == v1.PodRunning
}

func (pgi *PodGroupInfo) GetActivelyRunningTasksCount() int32 {
	tasksCount := int32(0)
	for _, task := range pgi.GetAllPodsMap() {
		if pod_status.IsActiveUsedStatus(task.Status) {
			tasksCount += 1
		}
	}
	return tasksCount
}

func (pgi *PodGroupInfo) resetTaskState(ti *pod_info.PodInfo) error {
	task, found := pgi.GetAllPodsMap()[ti.UID]
	if !found {
		return fmt.Errorf("failed to find task <%v/%v> in job <%v>",
			ti.Namespace, ti.Name, pgi.NamespacedName)
	}

	if pod_status.AllocatedStatus(task.Status) {
		pgi.AllocatedVector.Sub(task.ResReqVector)
	}

	pgi.deleteTaskIndex(ti)
	return nil

}

func (pgi *PodGroupInfo) GetNumAliveTasks() int {
	numTasks := 0
	for _, task := range pgi.GetAllPodsMap() {
		if pod_status.IsAliveStatus(task.Status) {
			numTasks += 1
		}
	}
	return numTasks
}

func (pgi *PodGroupInfo) GetNumActiveUsedTasks() int {
	numTasks := 0
	for _, task := range pgi.GetAllPodsMap() {
		if pod_status.IsActiveUsedStatus(task.Status) {
			numTasks += 1
		}
	}
	return numTasks
}

func (pgi *PodGroupInfo) GetNumAllocatedTasks() int {
	numTasks := 0
	for _, task := range pgi.GetAllPodsMap() {
		if pod_status.AllocatedStatus(task.Status) {
			numTasks++
		}
	}
	return numTasks
}

func (pgi *PodGroupInfo) GetPendingTasks() []*pod_info.PodInfo {
	var pendingTasks []*pod_info.PodInfo
	for _, task := range pgi.GetAllPodsMap() {
		if task.Status == pod_status.Pending {
			pendingTasks = append(pendingTasks, task)
		}
	}
	return pendingTasks

}

func (pgi *PodGroupInfo) GetNumPendingTasks() int {
	return len(pgi.PodStatusIndex[pod_status.Pending])
}

func (pgi *PodGroupInfo) IsResizeStandIn() bool {
	pending := pgi.PodStatusIndex[pod_status.Pending]
	for _, task := range pending {
		if !task.IsResizeStandIn {
			return false
		}
	}
	return len(pending) > 0
}

func (pgi *PodGroupInfo) GetNumGatedTasks() int {
	return len(pgi.PodStatusIndex[pod_status.Gated])
}

func (pgi *PodGroupInfo) GetAliveTasksRequestedGPUs() float64 {
	if pgi.aliveTasksRequestedGPUs == nil {
		tasksTotalRequestedGPUs := float64(0)
		for _, task := range pgi.GetAllPodsMap() {
			if pod_status.IsAliveStatus(task.Status) {
				tasksTotalRequestedGPUs += task.ResReqVector.Get(resource_info.GPUIndex)
			}
		}
		pgi.aliveTasksRequestedGPUs = ptr.To(tasksTotalRequestedGPUs)
	}
	return *pgi.aliveTasksRequestedGPUs
}

func (pgi *PodGroupInfo) GetTasksActiveAllocatedReqResourceVector() resource_info.ResourceVector {
	result := resource_info.NewResourceVector(pgi.VectorMap)
	for _, task := range pgi.GetAllPodsMap() {
		if pod_status.IsActiveAllocatedStatus(task.Status) {
			result.Add(task.ResReqVector)
		}
	}
	return result
}

func (pgi *PodGroupInfo) IsReadyForScheduling() bool {
	if pgi.RootSubGroupSet == nil {
		return false
	}
	return pgi.RootSubGroupSet.IsReadyForScheduling()
}

func (pgi *PodGroupInfo) IsElastic() bool {
	for _, podSet := range pgi.PodSets {
		if podSet.IsElastic() {
			return true
		}
	}
	return false
}

func (pgi *PodGroupInfo) IsStale() bool {
	if pgi.PodStatusIndex[pod_status.Succeeded] != nil {
		return false
	}

	totalActivePods := pgi.GetNumActiveUsedTasks()
	if totalActivePods == 0 {
		return false
	}
	return !pgi.IsGangSatisfied()
}

func (pgi *PodGroupInfo) IsGangSatisfied() bool {
	return rootSubGroupSet(pgi).IsGangSatisfied()
}

func (pgi *PodGroupInfo) ShouldPipelineJob() bool {
	for _, podSet := range pgi.PodSets {
		hasPipelinedTask := false
		activeAllocatedTasksCount := 0
		for _, task := range podSet.GetPodInfos() {
			if task.Status == pod_status.Pipelined {
				log.InfraLogger.V(7).Do(func() {
					log.InfraLogger.Infof("task: <%v/%v> was pipelined to node: <%v>",
						task.Namespace, task.Name, task.NodeName)
				})
				hasPipelinedTask = true
			} else if pod_status.IsActiveAllocatedStatus(task.Status) {
				activeAllocatedTasksCount += 1
			}
		}

		if hasPipelinedTask && activeAllocatedTasksCount < int(podSet.GetMinAvailable()) {
			log.InfraLogger.V(7).Do(func() {
				log.InfraLogger.Infof("Subgroup: <%v/%v> has pipelined tasks, and not enough allocated pods for minAvailable <%v>. Pipeline all.",
					pgi.UID, podSet.GetName(), podSet.GetMinAvailable())
			})
			return true
		}
	}
	return false
}

func (pgi *PodGroupInfo) Clone() *PodGroupInfo {
	return pgi.CloneWithTasks(maps.Values(pgi.GetAllPodsMap()))
}

// SetVectorMap sets the vector map and reinitializes AllocatedVector.
// Use this for deferred initialization when vectorMap is not available at construction time.
func (pgi *PodGroupInfo) SetVectorMap(vectorMap *resource_info.ResourceVectorMap) {
	pgi.VectorMap = vectorMap
	pgi.AllocatedVector = resource_info.NewResourceVector(vectorMap)
	for _, task := range pgi.GetAllPodsMap() {
		if pod_status.AllocatedStatus(task.Status) {
			pgi.AllocatedVector.Add(task.ResReqVector)
		}
	}
}

func (pgi *PodGroupInfo) CloneWithTasks(tasks []*pod_info.PodInfo) *PodGroupInfo {
	info := &PodGroupInfo{
		UID:            pgi.UID,
		Name:           pgi.Name,
		Namespace:      pgi.Namespace,
		Queue:          pgi.Queue,
		Priority:       pgi.Priority,
		Preemptibility: pgi.Preemptibility,

		AllocatedVector: resource_info.NewResourceVector(pgi.VectorMap),
		VectorMap:       pgi.VectorMap,

		JobFitErrors:   make([]common_info.JobFitError, 0),
		TasksFitErrors: make(map[common_info.PodID]*common_info.TasksFitErrors),

		PodGroup:    pgi.PodGroup,
		PodGroupUID: pgi.PodGroupUID,

		PodStatusIndex:       map[pod_status.PodStatus]pod_info.PodsMap{},
		InvalidSubGroupTasks: pod_info.PodsMap{},
		activeAllocatedCount: ptr.To(0),
		hasRunningPod:        ptr.To(false),
	}

	pgi.CreationTimestamp.DeepCopyInto(&info.CreationTimestamp)
	if pgi.LastStartTimestamp != nil {
		info.LastStartTimestamp = ptr.To(*pgi.LastStartTimestamp)
	}

	info.RootSubGroupSet = pgi.RootSubGroupSet.Clone()
	info.PodSets = info.RootSubGroupSet.GetDescendantPodSets()

	for _, task := range tasks {
		info.AddTaskInfo(task.Clone())
	}

	return info
}

func (pgi *PodGroupInfo) String() string {
	res := ""

	for _, podSet := range pgi.PodSets {
		res = res + fmt.Sprintf("\t\t subGroup %s: minAvailable(%v)\n",
			podSet.GetName(), podSet.GetMinAvailable())
	}

	i := 0
	for _, task := range pgi.GetAllPodsMap() {
		res = res + fmt.Sprintf("\n\t task %d: %v", i, task)
		i++
	}

	return fmt.Sprintf("Job (%v): namespace %v (%v), name %v, podGroup %+v",
		pgi.UID, pgi.Namespace, pgi.Queue, pgi.Name, pgi.PodGroup) + res
}

func (pgi *PodGroupInfo) AddTaskFitErrors(task *pod_info.PodInfo, fitErrors *common_info.TasksFitErrors) {
	existingFitErrors, found := pgi.TasksFitErrors[task.UID]
	if found {
		existingFitErrors.AddReasonCounts(fitErrors)
	} else {
		pgi.TasksFitErrors[task.UID] = fitErrors
	}
}

func (pgi *PodGroupInfo) GetInvalidSubGroupTasks() pod_info.PodsMap {
	return pgi.InvalidSubGroupTasks
}

func (pgi *PodGroupInfo) IsInvalidSubGroupTask(taskID common_info.PodID) bool {
	_, found := pgi.InvalidSubGroupTasks[taskID]
	return found
}

func (pgi *PodGroupInfo) AddSimpleJobFitError(reason enginev2alpha2.UnschedulableReason, message string) {
	pgi.AddJobFitError(common_info.NewJobFitError(pgi.Name, DefaultSubGroup, pgi.Namespace, reason, []string{message}))
}

func (pgi *PodGroupInfo) AddJobFitError(err common_info.JobFitError) {
	pgi.JobFitErrors = append(pgi.JobFitErrors, err)
}

func (pgi *PodGroupInfo) GetSchedulingConstraintsSignature() common_info.SchedulingConstraintsSignature {
	if pgi.schedulingConstraintsSignature == "" {
		pgi.schedulingConstraintsSignature = pgi.generateSchedulingConstraintsSignature()
	}

	return pgi.schedulingConstraintsSignature
}

// GetSearchShapeKey identifies what a scenario search depends on in the job itself: its namespace, queue,
// priority and preemptibility, the constraints and resource requests of its pods that the API shows
// waiting for a node (pending, unbound, ungated and not being deleted), and, for each PodSet, its
// topology constraints and how many pods a search places at once. Jobs with the same key search alike,
// whichever PodGroup they belong to. Identical waiting pods count once, so a workload whose replicas come
// and go keeps its key. It ignores the session's own placements, so it does not change within a session,
// and resource vector layouts, which every snapshot rebuilds.
func (pgi *PodGroupInfo) GetSearchShapeKey() string {
	var pendingPods []string
	for _, task := range pgi.GetAllPodsMap() {
		pod := task.Pod
		if pod.Status.Phase != v1.PodPending || pod.Spec.NodeName != "" || pod.DeletionTimestamp != nil ||
			len(pod.Spec.SchedulingGates) > 0 {
			continue
		}
		pendingPods = append(pendingPods,
			fmt.Sprint(task.GetSchedulingConstraintsSignature(), requestedResources(task), task.GpuRequirement))
	}
	slices.Sort(pendingPods)
	pendingPods = slices.Compact(pendingPods)
	var podSets []string
	for name, podSet := range pgi.PodSets {
		podSets = append(podSets, fmt.Sprintf("%s:%d:%v", name, searchBatchSize(podSet), topologySignatures(podSet)))
	}
	slices.Sort(podSets)
	return fmt.Sprintf("%s|%s|%d|%s|%v|%v",
		pgi.Namespace, pgi.Queue, pgi.Priority, pgi.Preemptibility, pendingPods, podSets)
}

// topologySignatures lists the topology constraints the PodSet's pods are placed under: its own, then its
// parents' up to the PodGroup's.
func topologySignatures(podSet *subgroup_info.PodSet) []common_info.SchedulingConstraintsSignature {
	signatures := []common_info.SchedulingConstraintsSignature{
		podSet.GetTopologyConstraint().GetSchedulingConstraintsSignature()}
	for parent := podSet.GetParent(); parent != nil; parent = parent.GetParent() {
		signatures = append(signatures, parent.GetTopologyConstraint().GetSchedulingConstraintsSignature())
	}
	return signatures
}

// searchBatchSize is how many of the PodSet's pods a search places at once: the members it lacks to
// reach its minimum, or one more pod once it has them. It counts the members the API shows bound or
// running and not being deleted, as the session counts Bound and Running pods.
func searchBatchSize(podSet *subgroup_info.PodSet) int {
	bound := 0
	for _, task := range podSet.GetPodInfos() {
		pod := task.Pod
		if pod.Spec.NodeName != "" && pod.DeletionTimestamp == nil &&
			(pod.Status.Phase == v1.PodPending || pod.Status.Phase == v1.PodRunning) {
			bound++
		}
	}
	return max(int(podSet.GetMinAvailable())-bound, 1)
}

// requestedResources names the task's non-zero resource requests. A resource's position in the
// vector depends on the order its snapshot first saw the cluster's resource names in.
func requestedResources(task *pod_info.PodInfo) map[v1.ResourceName]float64 {
	if task.VectorMap == nil {
		return nil
	}
	requests := task.ResReqVector.ToResourceQuantities(task.VectorMap)
	maps.DeleteFunc(requests, func(_ v1.ResourceName, quantity float64) bool { return quantity == 0 })
	return requests
}

func (pgi *PodGroupInfo) generateSchedulingConstraintsSignature() common_info.SchedulingConstraintsSignature {
	hash := sha256.New()
	var signatures []common_info.SchedulingConstraintsSignature

	for _, podSet := range pgi.PodSets {
		signatures = append(signatures, podSet.GetSchedulingConstraintsSignature())
	}

	slices.Sort(signatures)

	for _, signature := range signatures {
		hash.Write([]byte(signature))
	}

	return common_info.SchedulingConstraintsSignature(fmt.Sprintf("%x", hash.Sum(nil)))
}

func (pgi *PodGroupInfo) addInvalidSubGroupTask(ti *pod_info.PodInfo, taskSubGroupName string) {
	pgi.InvalidSubGroupTasks[ti.UID] = ti

	fitErrors := common_info.NewFitErrors()
	fitErrors.SetError(fmt.Sprintf(
		"Pod references subgroup %q, which does not exist in PodGroup %s/%s",
		taskSubGroupName,
		pgi.Namespace,
		pgi.Name,
	))
	pgi.AddTaskFitErrors(ti, fitErrors)
}
