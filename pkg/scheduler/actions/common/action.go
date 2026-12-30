// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"cmp"
	"fmt"

	"k8s.io/apimachinery/pkg/types"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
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
	return newAllocationQueue(ssn, allJobsToAllocate)
}

func newAllocationQueue(ssn *framework.Session, jobs map[common_info.PodGroupID]*podgroup_info.PodGroupInfo) *utils.JobsOrderByQueues {
	queue := utils.NewJobsOrderByQueues(
		ssn, utils.JobsOrderInitOptions{MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite})
	queue.InitializeWithJobs(jobs)
	return &queue
}

func TryToVirtuallyAllocatePreemptor(
	ssn *framework.Session, stmt *framework.Statement,
	nodes []*node_info.NodeInfo,
	preemptor *podgroup_info.PodGroupInfo,
	jobsToAllocate *utils.JobsOrderByQueues,
	preempteeTasks []*pod_info.PodInfo,
	preemptorAllocationMode podgroup_info.TaskAllocationMode,
	restoreVictimsOnOwnNodes bool,
) bool {
	victimTasks := make(map[common_info.PodGroupID][]*pod_info.PodInfo)
	for _, task := range preempteeTasks {
		victimTasks[task.Job] = append(victimTasks[task.Job], task)
	}

	preemptorAllocated := false
	for !jobsToAllocate.IsEmpty() {
		job := jobsToAllocate.PopNextJob()
		isPreemptor := job.UID == preemptor.UID
		if !isPreemptor && len(victimTasks[job.UID]) == 0 {
			continue
		}
		mode := taskAllocationModeForPipelining(job, preemptor, preemptorAllocationMode)
		log.InfraLogger.V(6).Do(func() {
			resReq := podgroup_info.GetTasksToAllocateInitResourceVector(
				job, ssn.SubGroupOrderFn, ssn.TaskOrderFn, mode, ssn.ClusterInfo.MinNodeGPUMemoryMiB)
			log.InfraLogger.Infof("Trying to pipeline job: <%s/%s>. resources required: %v",
				job.Namespace, job.Name, resReq)
		})
		allocated := AllocateJob(ssn, stmt, nodes, job, mode)
		if isPreemptor {
			if !allocated {
				return false
			}
			if restoreVictimsOnOwnNodes && !jobsToAllocate.IsEmpty() {
				return restoreAndReallocateVictims(ssn, stmt, nodes, jobsToAllocate, victimTasks)
			}
			preemptorAllocated = true
		}
	}
	return preemptorAllocated
}

// restoreAndReallocateVictims gives all deferred victims a chance to stay on their own nodes with
// their original placement before a displaced task can take another victim's spot.
func restoreAndReallocateVictims(
	ssn *framework.Session, stmt *framework.Statement,
	nodes []*node_info.NodeInfo,
	jobs *utils.JobsOrderByQueues,
	victimTasks map[common_info.PodGroupID][]*pod_info.PodInfo,
) bool {
	// A gang whose remaining tasks cannot be re-placed must be fully evicted. If such a gang had
	// tasks restored on their own nodes, roll back to here and retry without restoring that gang.
	cp := stmt.Checkpoint()
	remaining := make(map[common_info.PodGroupID]*podgroup_info.PodGroupInfo)
	for {
		restored := make(map[*subgroup_info.PodSet]bool)
		// Each restoration changes queue usage. Keep only membership for the next pass.
		for !jobs.IsEmpty() {
			job := jobs.PopNextJob()
			tasks := victimTasks[job.UID]
			if len(tasks) == 0 {
				continue
			}
			remaining[job.UID] = job
			ssn.PreJobAllocation(job)
			for _, task := range tasks {
				if restoreVictimTaskOnOwnNode(ssn, stmt, job, task) {
					if ps := job.PodSets[cmp.Or(task.SubGroupName, podgroup_info.DefaultSubGroup)]; ps != nil {
						restored[ps] = true
					}
				}
			}
		}

		// Order fallback against the usage after all in-place restorations.
		fallback := newAllocationQueue(ssn, remaining)
		var brokenGang *podgroup_info.PodGroupInfo
		for !fallback.IsEmpty() {
			job := fallback.PopNextJob()
			if podgroup_info.HasTasksToAllocate(job, podgroup_info.VictimReallocation) {
				AllocateJob(ssn, stmt, nodes, job, podgroup_info.VictimReallocation)
			}
			if !restoredGroupsSatisfied(job, restored) {
				brokenGang = job
				break
			}
		}
		if brokenGang == nil {
			return true
		}
		// Retry this job through ordinary gang allocation only. Each retry excludes one more job.
		delete(victimTasks, brokenGang.UID)
		if err := stmt.Rollback(cp); err != nil {
			log.InfraLogger.Errorf("Failed to rollback statement in session %v, err: %v", ssn.ID, err)
			return false
		}
		jobs = newAllocationQueue(ssn, remaining)
	}
}

// restoredGroupsSatisfied checks that every PodSet with restored tasks, along with all of its
// ancestor SubGroupSets, meets its minimum requirement. A satisfied root can hide a partially
// restored child even when AllocateJob succeeds on another child.
func restoredGroupsSatisfied(job *podgroup_info.PodGroupInfo, restored map[*subgroup_info.PodSet]bool) bool {
	for _, ps := range job.PodSets {
		if !restored[ps] {
			continue
		}
		if ps.GetNumActiveAllocatedTasks() < int(ps.GetMinAvailable()) {
			return false
		}
		for parent := ps.GetParent(); parent != nil; parent = parent.GetParent() {
			if !parent.IsMinRequirementSatisfied() {
				return false
			}
		}
	}
	return true
}

// restoreVictimTaskOnOwnNode puts a virtually evicted task back on its node with the same GPU group and
// NUMA placement. It does not place the task on any other node.
func restoreVictimTaskOnOwnNode(
	ssn *framework.Session, stmt *framework.Statement,
	job *podgroup_info.PodGroupInfo, task *pod_info.PodInfo,
) bool {
	if task.Status != pod_status.Releasing || !task.IsVirtualStatus {
		return false
	}
	// The solver includes every victim's original node in the feasible set.
	node := ssn.ClusterInfo.Nodes[task.NodeName]
	if node == nil {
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
	if !allocateTaskToNode(ssn, stmt, task, node, true, mustPipeline) {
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

func taskAllocationModeForPipelining(
	jobToAllocate, preemptor *podgroup_info.PodGroupInfo, preemptorAllocationMode podgroup_info.TaskAllocationMode,
) podgroup_info.TaskAllocationMode {
	if jobToAllocate.UID == preemptor.UID {
		return preemptorAllocationMode
	}
	return podgroup_info.VictimReallocation
}
