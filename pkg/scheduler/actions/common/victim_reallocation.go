// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/scheduler_util"
)

// AllocatePreemptorAndReallocateVictims simulates placing preemptor and re-placing evicted victims
// in a single forward pass without undoing placements:
//  1. Place any victim jobs ordered before preemptor in jobsToAllocate without original-node
//     preference (as on main), matching Allocate's queue order so Reclaim does not evict when
//     Allocate would hand the freed resources back to the victim's queue on the next cycle.
//  2. Place preemptor.
//  3. Unevict every remaining Releasing victim that still fits in place on its original node
//     (same NUMA placement and shared-GPU groups).
//  4. Re-place any remaining Releasing victims across all feasible nodes.
func AllocatePreemptorAndReallocateVictims(
	ssn *framework.Session,
	stmt *framework.Statement,
	nodes []*node_info.NodeInfo,
	preemptor *podgroup_info.PodGroupInfo,
	jobsToAllocate *utils.JobsOrderByQueues,
	victimTasks []*pod_info.PodInfo,
	preemptorAllocationMode podgroup_info.TaskAllocationMode,
) bool {
	originalNodes := make(map[common_info.PodID]string, len(victimTasks))
	uniqueVictims := make([]*pod_info.PodInfo, 0, len(victimTasks))
	potentialVictimsMap := make(map[common_info.PodGroupID]bool, len(victimTasks))
	for _, task := range victimTasks {
		potentialVictimsMap[task.Job] = true
		if _, exists := originalNodes[task.UID]; exists {
			continue
		}
		originalNodes[task.UID] = task.NodeName
		uniqueVictims = append(uniqueVictims, task)
	}

	preemptorAllocated := false
	for !jobsToAllocate.IsEmpty() {
		jobToAllocate := jobsToAllocate.PopNextJob()
		if jobToAllocate.UID == preemptor.UID {
			if !AllocateJob(ssn, stmt, nodes, preemptor, preemptorAllocationMode) {
				return false
			}
			preemptorAllocated = true
			break
		}
		if !potentialVictimsMap[jobToAllocate.UID] {
			continue
		}
		AllocateJob(ssn, stmt, nodes, jobToAllocate, podgroup_info.VictimReallocation)
	}
	if !preemptorAllocated {
		return false
	}
	if len(uniqueVictims) == 0 {
		return true
	}

	nodesByName := make(map[string]*node_info.NodeInfo, len(nodes))
	for _, node := range nodes {
		nodesByName[node.Name] = node
	}
	restoreVictimsOnOriginalNodes(ssn, stmt, nodes, nodesByName, uniqueVictims, originalNodes)
	reallocateRemainingVictims(ssn, stmt, nodes, nodesByName, uniqueVictims, originalNodes)
	return true
}

func restoreVictimsOnOriginalNodes(
	ssn *framework.Session,
	stmt *framework.Statement,
	nodes []*node_info.NodeInfo,
	nodesByName map[string]*node_info.NodeInfo,
	uniqueVictims []*pod_info.PodInfo,
	originalNodes map[common_info.PodID]string,
) {
	// A job that failed on predicates/subsets can only succeed later if some other restoration
	// happened since (e.g. satisfying inter-pod affinity); resource/quota failures cannot recover.
	restorationSeq := 0
	lastFailedSeq := map[common_info.PodGroupID]int{}
	permanentlyFailed := map[common_info.PodGroupID]bool{}
	firstPass := true
	for {
		progress := false
		var include func(*podgroup_info.PodGroupInfo) bool
		if !firstPass {
			include = func(job *podgroup_info.PodGroupInfo) bool {
				if permanentlyFailed[job.UID] {
					return false
				}
				failedSeq, failed := lastFailedSeq[job.UID]
				return !failed || failedSeq < restorationSeq
			}
		}
		victimJobsQueue := buildReleasingVictimJobsQueueFiltered(ssn, uniqueVictims, include)
		firstPass = false
		if victimJobsQueue.IsEmpty() {
			break
		}
		for !victimJobsQueue.IsEmpty() {
			job := victimJobsQueue.PopNextJob()
			beforeReleasing := countReleasingVictims(job, originalNodes)
			restored, retryable := restoreJobVictimsOnOriginalNodes(ssn, stmt, nodes, nodesByName, job, originalNodes)
			afterReleasing := countReleasingVictims(job, originalNodes)
			if !restored || afterReleasing >= beforeReleasing {
				if !restored && retryable {
					lastFailedSeq[job.UID] = restorationSeq
				} else {
					delete(lastFailedSeq, job.UID)
					permanentlyFailed[job.UID] = true
				}
				continue
			}
			progress = true
			restorationSeq++
			delete(lastFailedSeq, job.UID)
			if afterReleasing > 0 {
				victimJobsQueue.PushJob(job)
			}
		}
		if !progress || len(lastFailedSeq) == 0 {
			break
		}
	}
}

func reallocateRemainingVictims(
	ssn *framework.Session,
	stmt *framework.Statement,
	nodes []*node_info.NodeInfo,
	nodesByName map[string]*node_info.NodeInfo,
	uniqueVictims []*pod_info.PodInfo,
	originalNodes map[common_info.PodID]string,
) {
	remainingJobsQueue := buildReleasingVictimJobsQueue(ssn, uniqueVictims)
	for !remainingJobsQueue.IsEmpty() {
		job := remainingJobsQueue.PopNextJob()
		beforeAllocatable := countReleasingVictims(job, originalNodes) + job.GetNumPendingTasks()
		if !allocateJobWithOptions(ssn, stmt, nodes, job, podgroup_info.VictimReallocation, jobAllocationOptions{
			originalNodes: originalNodes,
			nodesByName:   nodesByName,
			unevictOnly:   false,
		}) {
			continue
		}
		afterReleasing := countReleasingVictims(job, originalNodes)
		afterAllocatable := afterReleasing + job.GetNumPendingTasks()
		if afterReleasing > 0 && afterAllocatable < beforeAllocatable {
			remainingJobsQueue.PushJob(job)
		}
	}
}

func restoreJobVictimsOnOriginalNodes(
	ssn *framework.Session,
	stmt *framework.Statement,
	nodes []*node_info.NodeInfo,
	nodesByName map[string]*node_info.NodeInfo,
	job *podgroup_info.PodGroupInfo,
	originalNodes map[common_info.PodID]string,
) (restored bool, retryable bool) {
	defaultTasks := podgroup_info.GetTasksToAllocate(job, ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.VictimReallocation)
	if len(defaultTasks) > 0 && allocateJobWithOptions(ssn, stmt, nodes, job, podgroup_info.VictimReallocation, jobAllocationOptions{
		originalNodes:           originalNodes,
		nodesByName:             nodesByName,
		unevictOnly:             true,
		explicitTasks:           defaultTasks,
		retryableUnevictFailure: &retryable,
	}) {
		return true, false
	}

	// Elastic jobs above minAvailable request only one task at a time from GetTasksToAllocate; if that
	// first task lost its original node, other evicted surplus siblings may still fit on theirs.
	for _, candidate := range collectElasticVictimCandidates(ssn, job, originalNodes) {
		if len(defaultTasks) == 1 && candidate.UID == defaultTasks[0].UID {
			continue
		}
		candidateRetryable := false
		if allocateJobWithOptions(ssn, stmt, nodes, job, podgroup_info.VictimReallocation, jobAllocationOptions{
			originalNodes:           originalNodes,
			nodesByName:             nodesByName,
			unevictOnly:             true,
			explicitTasks:           []*pod_info.PodInfo{candidate},
			retryableUnevictFailure: &candidateRetryable,
		}) {
			return true, false
		}
		if candidateRetryable {
			retryable = true
		}
	}
	return false, retryable
}

func collectElasticVictimCandidates(
	ssn *framework.Session,
	job *podgroup_info.PodGroupInfo,
	originalNodes map[common_info.PodID]string,
) []*pod_info.PodInfo {
	if job.RootSubGroupSet == nil || !job.RootSubGroupSet.IsMinRequirementSatisfied() {
		return nil
	}
	podSets := job.GetAllPodSets()
	pq := scheduler_util.NewPriorityQueue(ssn.TaskOrderFn, scheduler_util.QueueCapacityInfinite)
	for _, task := range job.PodStatusIndex[pod_status.Releasing] {
		if !task.IsVirtualStatus {
			continue
		}
		if _, ok := originalNodes[task.UID]; !ok {
			continue
		}
		subGroupName := task.SubGroupName
		if subGroupName == "" {
			subGroupName = podgroup_info.DefaultSubGroup
		}
		if !isElasticPodSetSatisfied(podSets[subGroupName]) {
			continue
		}
		pq.Push(task)
	}

	candidates := make([]*pod_info.PodInfo, 0, pq.Len())
	for !pq.Empty() {
		candidates = append(candidates, pq.Pop().(*pod_info.PodInfo))
	}
	return candidates
}

func isElasticPodSetSatisfied(podSet *subgroup_info.PodSet) bool {
	if podSet == nil || podSet.GetNumActiveAllocatedTasks() < int(podSet.GetMinAvailable()) {
		return false
	}
	for parent := podSet.GetParent(); parent != nil; parent = parent.GetParent() {
		if !parent.IsMinRequirementSatisfied() {
			return false
		}
	}
	return true
}

func buildReleasingVictimJobsQueue(ssn *framework.Session, victims []*pod_info.PodInfo) utils.JobsOrderByQueues {
	return buildReleasingVictimJobsQueueFiltered(ssn, victims, nil)
}

func buildReleasingVictimJobsQueueFiltered(
	ssn *framework.Session, victims []*pod_info.PodInfo, include func(*podgroup_info.PodGroupInfo) bool,
) utils.JobsOrderByQueues {
	jobs := map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{}
	for _, task := range victims {
		if task.Status != pod_status.Releasing {
			continue
		}
		if job := ssn.ClusterInfo.PodGroupInfos[task.Job]; job != nil && (include == nil || include(job)) {
			jobs[job.UID] = job
		}
	}
	queue := utils.NewJobsOrderByQueues(ssn, utils.JobsOrderInitOptions{
		MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite,
	})
	queue.InitializeWithJobs(jobs)
	return queue
}

func countReleasingVictims(job *podgroup_info.PodGroupInfo, originalNodes map[common_info.PodID]string) int {
	count := 0
	for _, task := range job.PodStatusIndex[pod_status.Releasing] {
		if task.IsVirtualStatus {
			if _, ok := originalNodes[task.UID]; ok {
				count++
			}
		}
	}
	return count
}
