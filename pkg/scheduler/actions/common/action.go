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
) (bool, []*pod_info.PodInfo) {
	return tryToVirtuallyAllocatePreemptor(
		ssn, stmt, nodes, preemptor, jobsToAllocate, preempteeTasks, preemptorAllocationMode, false)
}

// TryToVirtuallyAllocatePreemptorUpToPreemptor is like TryToVirtuallyAllocatePreemptorAndGetVictims but stops as
// soon as the preemptor is placed. Victim jobs ordered before the preemptor are still allocated; the ones ordered
// after it are skipped, so the caller must re-place all victims itself (see ReallocateVictimsPreferringOriginalNodes).
func TryToVirtuallyAllocatePreemptorUpToPreemptor(
	ssn *framework.Session, stmt *framework.Statement,
	nodes []*node_info.NodeInfo,
	preemptor *podgroup_info.PodGroupInfo,
	jobsToAllocate *utils.JobsOrderByQueues,
	preempteeTasks []*pod_info.PodInfo,
	preemptorAllocationMode podgroup_info.TaskAllocationMode,
) bool {
	allocated, _ := tryToVirtuallyAllocatePreemptor(
		ssn, stmt, nodes, preemptor, jobsToAllocate, preempteeTasks, preemptorAllocationMode, true)
	return allocated
}

func tryToVirtuallyAllocatePreemptor(
	ssn *framework.Session, stmt *framework.Statement,
	nodes []*node_info.NodeInfo,
	preemptor *podgroup_info.PodGroupInfo,
	jobsToAllocate *utils.JobsOrderByQueues,
	preempteeTasks []*pod_info.PodInfo,
	preemptorAllocationMode podgroup_info.TaskAllocationMode,
	stopAfterPreemptor bool,
) (bool, []*pod_info.PodInfo) {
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
		if stopAfterPreemptor {
			break
		}
	}

	if !preemptorAllocated {
		return false, nil
	}
	return true, newVictims
}

func taskAllocationModeForPipelining(
	jobToAllocate, preemptor *podgroup_info.PodGroupInfo, preemptorAllocationMode podgroup_info.TaskAllocationMode,
) podgroup_info.TaskAllocationMode {
	if jobToAllocate.UID == preemptor.UID {
		return preemptorAllocationMode
	}
	return podgroup_info.VictimReallocation
}
