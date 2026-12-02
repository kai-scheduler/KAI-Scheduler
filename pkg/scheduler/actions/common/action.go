// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"fmt"

	"k8s.io/apimachinery/pkg/types"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/scheduler_util"
)

func EvictAllPreemptees(ssn *framework.Session, preempteeTasks []*pod_info.PodInfo,
	preemptor *podgroup_info.PodGroupInfo, stmt *framework.Statement,
	actionType framework.ActionType) error {

	messages := getEvictionMessages(ssn, preempteeTasks, preemptor, actionType)
	for _, task := range preempteeTasks {
		message, found := messages[task.UID]
		if !found {
			return fmt.Errorf("failed to find message for task: %s", task.UID)
		}
		log.InfraLogger.V(7).Do(func() {
			log.InfraLogger.Infof("Statement eviction for task <%s/%s>, message: <%v> ",
				task.Namespace, task.Name, message)
		})
		err := stmt.Evict(task, message, eviction_info.EvictionMetadata{
			Action:           string(actionType),
			EvictionGangSize: len(preempteeTasks),
			Preemptor:        &types.NamespacedName{Namespace: preemptor.Namespace, Name: preemptor.Name},
		})
		if err != nil {
			log.InfraLogger.Errorf("Failed to preempt task <%s/%s> for PodInfos <%s/%s>: %v",
				task.Namespace, task.Name, preemptor.Namespace, preemptor.Name, err)
			return fmt.Errorf("failed to evict all preemptees. error: %s", err)
		}
	}

	return nil
}

// getEvictionMessages generates all eviction message based on the state before any task was evicted
func getEvictionMessages(ssn *framework.Session, tasks []*pod_info.PodInfo, preemptor *podgroup_info.PodGroupInfo,
	actionType framework.ActionType) map[common_info.PodID]string {
	messages := map[common_info.PodID]string{}
	for _, task := range tasks {
		messages[task.UID] = utils.GetMessageOfEviction(ssn, actionType, task, preemptor)
	}
	return messages
}

func GetJobsToAllocate(ssn *framework.Session, preempteeTasks []*pod_info.PodInfo,
	preemptor *podgroup_info.PodGroupInfo) *utils.JobsOrderByQueues {
	allJobsToAllocate := utils.GetAllPendingJobs(ssn)
	for _, task := range preempteeTasks {
		preempteeJob := ssn.ClusterInfo.PodGroupInfos[task.Job]
		allJobsToAllocate[preempteeJob.UID] = preempteeJob
	}
	// add preemptor to allJobsToAllocate if it's not there
	allJobsToAllocate[preemptor.UID] = preemptor
	jobsToAllocateQueue := utils.NewJobsOrderByQueues(
		ssn, utils.JobsOrderInitOptions{MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite})
	jobsToAllocateQueue.InitializeWithJobs(allJobsToAllocate)
	return &jobsToAllocateQueue
}

func TryToVirtuallyAllocatePreemptorAndGetVictims(
	ssn *framework.Session, stmt *framework.Statement,
	nodes []*node_info.NodeInfo,
	preemptor *podgroup_info.PodGroupInfo,
	jobsToAllocate *utils.JobsOrderByQueues,
	preempteeTasks []*pod_info.PodInfo,
	preemptorAllocationMode podgroup_info.TaskAllocationMode,
	restoreVictimsOnOwnNodes bool,
) (bool, []*pod_info.PodInfo) {
	if restoreVictimsOnOwnNodes {
		return allocatePreemptorThenRestoreVictims(
			ssn, stmt, nodes, preemptor, jobsToAllocate, preempteeTasks, preemptorAllocationMode)
	}
	preemptorAllocated := false
	var newVictims []*pod_info.PodInfo

	potentialVictimsMap := make(map[common_info.PodGroupID]*podgroup_info.PodGroupInfo)
	for _, task := range preempteeTasks {
		job := ssn.ClusterInfo.PodGroupInfos[task.Job]
		potentialVictimsMap[job.UID] = job
	}

	for !jobsToAllocate.IsEmpty() {
		jobToAllocate := jobsToAllocate.PopNextJob()
		if _, exists := potentialVictimsMap[jobToAllocate.UID]; !exists && jobToAllocate.UID != preemptor.UID {
			continue
		}
		allocationMode := taskAllocationModeForPipelining(jobToAllocate, preemptor, preemptorAllocationMode)

		resReq := podgroup_info.GetTasksToAllocateInitResourceVector(
			jobToAllocate, ssn.SubGroupOrderFn, ssn.TaskOrderFn, allocationMode, ssn.ClusterInfo.MinNodeGPUMemoryMiB)
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof("Trying to pipeline job: <%s/%s>. resources required: %v",
				jobToAllocate.Namespace, jobToAllocate.Name, resReq)
		})

		if jobToAllocate.UID != preemptor.UID {
			if !AllocateJob(ssn, stmt, nodes, jobToAllocate, allocationMode) {
				tasksToAllocate := podgroup_info.GetTasksToAllocate(jobToAllocate, ssn.SubGroupOrderFn,
					ssn.TaskOrderFn, allocationMode)
				newVictims = append(newVictims, tasksToAllocate...)
			}
			continue
		}

		if !AllocateJob(ssn, stmt, nodes, jobToAllocate, allocationMode) {
			return false, nil
		}
		preemptorAllocated = true
	}

	if !preemptorAllocated {
		return false, nil
	}
	return true, newVictims
}

// allocatePreemptorThenRestoreVictims follows the job order like the loop above, but once the preemptor
// is placed it first puts back every remaining victim task that still fits on its own node with its
// original placement, and only then re-places the rest anywhere. This keeps a victim that has to move
// from taking the place of a victim that could have stayed. Victim jobs ordered before the preemptor
// are re-placed as before, so the simulation still mirrors the allocate order for them.
func allocatePreemptorThenRestoreVictims(
	ssn *framework.Session, stmt *framework.Statement,
	nodes []*node_info.NodeInfo,
	preemptor *podgroup_info.PodGroupInfo,
	jobsToAllocate *utils.JobsOrderByQueues,
	preempteeTasks []*pod_info.PodInfo,
	preemptorAllocationMode podgroup_info.TaskAllocationMode,
) (bool, []*pod_info.PodInfo) {
	victimTasksByJob := make(map[common_info.PodGroupID][]*pod_info.PodInfo)
	for _, task := range preempteeTasks {
		victimTasksByJob[task.Job] = append(victimTasksByJob[task.Job], task)
	}

	var newVictims []*pod_info.PodInfo
	reallocateVictimJob := func(job *podgroup_info.PodGroupInfo) bool {
		if !podgroup_info.HasTasksToAllocate(job, podgroup_info.VictimReallocation) {
			return true
		}
		if AllocateJob(ssn, stmt, nodes, job, podgroup_info.VictimReallocation) {
			return true
		}
		newVictims = append(newVictims, podgroup_info.GetTasksToAllocate(job, ssn.SubGroupOrderFn,
			ssn.TaskOrderFn, podgroup_info.VictimReallocation)...)
		return false
	}

	var victimJobsAfterPreemptor []*podgroup_info.PodGroupInfo
	preemptorAllocated := false
	for !jobsToAllocate.IsEmpty() {
		job := jobsToAllocate.PopNextJob()
		if job.UID == preemptor.UID {
			if !AllocateJob(ssn, stmt, nodes, preemptor, preemptorAllocationMode) {
				return false, nil
			}
			preemptorAllocated = true
			continue
		}
		if _, isVictim := victimTasksByJob[job.UID]; !isVictim {
			continue
		}
		if preemptorAllocated {
			victimJobsAfterPreemptor = append(victimJobsAfterPreemptor, job)
			continue
		}
		reallocateVictimJob(job)
	}
	if !preemptorAllocated {
		return false, nil
	}

	// A gang whose remaining tasks cannot be re-placed must be fully evicted. If such a gang had
	// tasks restored on their own nodes, roll back to here and retry without restoring that gang.
	afterPreemptor := stmt.Checkpoint()
	victimsBeforePreemptor := len(newVictims)
	noRestore := map[common_info.PodGroupID]bool{}
	for {
		restored := map[common_info.PodGroupID]bool{}
		for _, job := range victimJobsAfterPreemptor {
			if noRestore[job.UID] {
				continue
			}
			ssn.PreJobAllocation(job)
			for _, task := range victimTasksByJob[job.UID] {
				if restoreVictimTaskOnOwnNode(ssn, stmt, job, task) {
					restored[job.UID] = true
				}
			}
		}

		var brokenGang *podgroup_info.PodGroupInfo
		for _, job := range victimJobsAfterPreemptor {
			if !reallocateVictimJob(job) && restored[job.UID] && !job.RootSubGroupSet.IsMinRequirementSatisfied() {
				brokenGang = job
				break
			}
		}
		if brokenGang == nil {
			return true, newVictims
		}
		noRestore[brokenGang.UID] = true
		newVictims = newVictims[:victimsBeforePreemptor]
		if err := stmt.Rollback(afterPreemptor); err != nil {
			log.InfraLogger.Errorf("Failed to rollback statement in session %v, err: %v", ssn.ID, err)
			return false, nil
		}
	}
}

// restoreVictimTaskOnOwnNode puts a virtually evicted task back on its node with the same GPU group and
// NUMA placement. It does not place the task on any other node.
func restoreVictimTaskOnOwnNode(
	ssn *framework.Session, stmt *framework.Statement, job *podgroup_info.PodGroupInfo, task *pod_info.PodInfo,
) bool {
	if task.Status != pod_status.Releasing || !task.IsVirtualStatus {
		return false
	}
	node, found := ssn.ClusterInfo.Nodes[task.NodeName]
	if !found {
		return false
	}
	if !ssn.IsJobOverQueueCapacityFn(job, []*pod_info.PodInfo{task}).IsSchedulable {
		return false
	}
	if ssn.PrePredicateFn(task, job) != nil {
		return false
	}
	fits, mustPipeline := ssn.FittingNode(task, node, true)
	if !fits {
		return false
	}
	cp := stmt.Checkpoint()
	if !placeVictimTaskOnOwnNode(ssn, stmt, task, node, mustPipeline) {
		return false
	}
	if task.Status == pod_status.Releasing || task.Status == pod_status.Pipelined {
		// Placed on its node with a different GPU group or NUMA placement: that is a move, not a restore.
		if err := stmt.Rollback(cp); err != nil {
			log.InfraLogger.Errorf("Failed to rollback statement in session %v, err: %v", ssn.ID, err)
		}
		return false
	}
	return true
}

// placeVictimTaskOnOwnNode places the task on its node. A shared-GPU task goes straight back to its own GPU
// groups: the GPU picker could prefer a fuller GPU and move it.
func placeVictimTaskOnOwnNode(
	ssn *framework.Session, stmt *framework.Statement, task *pod_info.PodInfo, node *node_info.NodeInfo,
	mustPipeline bool,
) bool {
	if !task.IsFractionRequest() && !task.IsGpuMemoryRequest() {
		return allocateTaskToNode(ssn, stmt, task, node, true, mustPipeline)
	}
	if !node.IsTaskFitOnOwnGpuGroups(task) {
		return false
	}
	if !task.NUMAPlacement.IsEmpty() {
		placement, err := ssn.GetNumaPlacement(task, node)
		if err != nil || !placement.Equal(task.NUMAPlacement) {
			return false
		}
	}
	return stmt.Pipeline(task, node.Name, true) == nil
}

func taskAllocationModeForPipelining(
	jobToAllocate, preemptor *podgroup_info.PodGroupInfo, preemptorAllocationMode podgroup_info.TaskAllocationMode,
) podgroup_info.TaskAllocationMode {
	if jobToAllocate.UID == preemptor.UID {
		return preemptorAllocationMode
	}
	return podgroup_info.VictimReallocation
}
