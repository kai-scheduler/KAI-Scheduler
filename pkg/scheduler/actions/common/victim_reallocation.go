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

// ReallocateVictimsPreferringOriginalNodes re-evaluates victim placements after Pass 1 has placed
// the preemptor:
//  1. Undo Pass-1 victim placements while keeping the preemptor placed.
//  2. Restore every victim that still fits on its original node (Unevict-only), repeating to a fixed
//     point so co-dependent victims (e.g. inter-pod affinity) can restore together.
//  3. Re-place any remaining Releasing victims across all feasible nodes, still preferring their
//     original nodes when re-allocating partially displaced gangs.
func ReallocateVictimsPreferringOriginalNodes(
	ssn *framework.Session,
	stmt *framework.Statement,
	nodes []*node_info.NodeInfo,
	uniqueVictims []*pod_info.PodInfo,
	originalNodes map[common_info.PodID]string,
) error {
	if len(uniqueVictims) == 0 {
		return nil
	}

	if err := resetVictimPlacements(stmt, uniqueVictims); err != nil {
		return err
	}

	nodesByName := make(map[string]*node_info.NodeInfo, len(nodes))
	for _, node := range nodes {
		nodesByName[node.Name] = node
	}

	restoreVictimsOnOriginalNodes(ssn, stmt, nodes, nodesByName, uniqueVictims, originalNodes)
	reallocateRemainingVictims(ssn, stmt, nodes, nodesByName, uniqueVictims, originalNodes)
	return nil
}

func resetVictimPlacements(stmt *framework.Statement, uniqueVictims []*pod_info.PodInfo) error {
	for _, task := range uniqueVictims {
		if task.Status == pod_status.Releasing {
			continue
		}
		if stmt.HasValidPipeline(task) {
			if err := stmt.Unpipeline(task); err != nil {
				return err
			}
		}
	}
	for _, task := range uniqueVictims {
		if task.Status != pod_status.Releasing {
			if err := stmt.Reevict(task); err != nil {
				return err
			}
		}
	}
	return nil
}

func restoreVictimsOnOriginalNodes(
	ssn *framework.Session,
	stmt *framework.Statement,
	nodes []*node_info.NodeInfo,
	nodesByName map[string]*node_info.NodeInfo,
	uniqueVictims []*pod_info.PodInfo,
	originalNodes map[common_info.PodID]string,
) {
	// A job that failed to restore can only succeed later if some other restoration happened since
	// (it may have freed room or satisfied an affinity), so retries are skipped otherwise.
	restorationSeq := 0
	lastFailedSeq := map[common_info.PodGroupID]int{}
	firstPass := true
	for {
		progress := false
		victimJobsQueue := buildReleasingVictimJobsQueueFiltered(ssn, uniqueVictims,
			func(job *podgroup_info.PodGroupInfo) bool {
				if firstPass {
					return true
				}
				failedSeq, failed := lastFailedSeq[job.UID]
				return !failed || failedSeq < restorationSeq
			})
		firstPass = false
		if victimJobsQueue.IsEmpty() {
			break
		}
		for !victimJobsQueue.IsEmpty() {
			job := victimJobsQueue.PopNextJob()
			if !restoreJobVictimsOnOriginalNodes(ssn, stmt, nodes, nodesByName, job, originalNodes) {
				lastFailedSeq[job.UID] = restorationSeq
				continue
			}
			progress = true
			restorationSeq++
			delete(lastFailedSeq, job.UID)
			if jobHasReleasingVictims(job, originalNodes) {
				victimJobsQueue.PushJob(job)
			}
		}
		if !progress {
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
		allocateJobWithOptions(ssn, stmt, nodes, job, podgroup_info.VictimReallocation, jobAllocationOptions{
			originalNodes: originalNodes,
			nodesByName:   nodesByName,
			unevictOnly:   false,
		})
	}
}

func restoreJobVictimsOnOriginalNodes(
	ssn *framework.Session,
	stmt *framework.Statement,
	nodes []*node_info.NodeInfo,
	nodesByName map[string]*node_info.NodeInfo,
	job *podgroup_info.PodGroupInfo,
	originalNodes map[common_info.PodID]string,
) bool {
	if allocateJobWithOptions(ssn, stmt, nodes, job, podgroup_info.VictimReallocation, jobAllocationOptions{
		originalNodes: originalNodes,
		nodesByName:   nodesByName,
		unevictOnly:   true,
	}) {
		return true
	}

	// Elastic jobs above minAvailable request only one task at a time from GetTasksToAllocate; if that
	// first task lost its original node, other evicted surplus siblings may still fit on theirs.
	for _, candidate := range collectElasticVictimCandidates(ssn, job, originalNodes) {
		if allocateJobWithOptions(ssn, stmt, nodes, job, podgroup_info.VictimReallocation, jobAllocationOptions{
			originalNodes: originalNodes,
			nodesByName:   nodesByName,
			unevictOnly:   true,
			explicitTasks: []*pod_info.PodInfo{candidate},
		}) {
			return true
		}
	}
	return false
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
	for _, task := range job.GetAllPodsMap() {
		if task.Status != pod_status.Releasing || !task.IsVirtualStatus {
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

func jobHasReleasingVictims(job *podgroup_info.PodGroupInfo, originalNodes map[common_info.PodID]string) bool {
	for _, task := range job.GetAllPodsMap() {
		if task.Status == pod_status.Releasing && task.IsVirtualStatus {
			if _, ok := originalNodes[task.UID]; ok {
				return true
			}
		}
	}
	return false
}
