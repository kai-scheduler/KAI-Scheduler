/*
Copyright 2018 The Kubernetes Authors.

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

package reclaim

import (
	"golang.org/x/exp/maps"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/deferredresize"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
)

type reclaimAction struct {
}

func New() *reclaimAction {
	return &reclaimAction{}
}

func (ra *reclaimAction) Name() framework.ActionType {
	return framework.Reclaim
}

func (ra *reclaimAction) Execute(ssn *framework.Session) {
	log.InfraLogger.V(2).Infof("Enter Reclaim ...")
	defer log.InfraLogger.V(2).Infof("Leaving Reclaim ...")

	actionBudget, err := solvers.NewActionSearchBudget(ssn, framework.Reclaim)
	if err != nil {
		log.InfraLogger.Errorf("Invalid scenario search budget for reclaim: %v", err)
		return
	}

	jobsOrderByQueues := utils.NewJobsOrderByQueues(ssn, utils.JobsOrderInitOptions{
		FilterNonPending:            true,
		FilterUnready:               true,
		FilterWithinPreemptionDelay: true,
		MaxJobsQueueDepth:           ssn.GetJobsDepth(framework.Reclaim),
		NonPendingJobFilter:         deferredresize.NonPendingJobFilter(ssn),
	})
	jobsOrderByQueues.InitializeWithJobs(ssn.ClusterInfo.PodGroupInfos)

	log.InfraLogger.V(2).Infof("There are <%d> PodGroupInfos and <%d> Queues in total for scheduling",
		jobsOrderByQueues.Len(), ssn.CountLeafQueues())

	smallestFailedJobsByQueue := map[common_info.QueueID]*common.MinimalJobRepresentatives{}
	failedResizes := deferredresize.FailedResizes{}

	for !jobsOrderByQueues.IsEmpty() {
		job := jobsOrderByQueues.PopNextJob()

		if shouldStop := ra.reclaimForPendingTasks(ssn, job, actionBudget, smallestFailedJobsByQueue); shouldStop {
			return
		}

		// Pending pods get the first pick of victims.
		if shouldStop := deferredresize.AttemptForJob(ssn, job, framework.Reclaim,
			solveDeferredResize(ssn, actionBudget), shouldStopActionForSearchResult, failedResizes); shouldStop {
			return
		}
	}
}

func (ra *reclaimAction) reclaimForPendingTasks(
	ssn *framework.Session, job *podgroup_info.PodGroupInfo, actionBudget *solvers.ActionSearchBudget,
	smallestFailedJobsByQueue map[common_info.QueueID]*common.MinimalJobRepresentatives,
) (shouldStop bool) {
	if job.GetNumPendingTasks() == 0 {
		return false
	}
	if !ssn.CanReclaimResources(job) {
		return false
	}

	smallestFailedJobs, found := smallestFailedJobsByQueue[job.Queue]
	if !found {
		smallestFailedJobsByQueue[job.Queue] = common.NewMinimalJobRepresentatives()
		smallestFailedJobs = smallestFailedJobsByQueue[job.Queue]
	}
	if ssn.UseSchedulingSignatures() {
		easier, otherJob := smallestFailedJobs.IsEasierToSchedule(job)
		if !easier {
			log.InfraLogger.V(3).Infof(
				"Skipping reclaim for job: <%v/%v> - is not easier to reclaim for than: <%v/%v>",
				job.Namespace, job.Name, otherJob.Namespace, otherJob.Name)
			return false
		}
	}
	tasks := podgroup_info.GetTasksToAllocate(job, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.SimulatedTaskAllocation)
	if task, failure := common.VictimInvariantPrePredicateFailureForTasks(ssn, tasks); failure != nil {
		common.RecordVictimInvariantPrePredicateFailure(job, task, failure)
		return false
	}
	metrics.IncPodgroupsConsideredByAction()
	succeeded, statement, reclaimeeTasksNames, searchResult := ra.attemptToReclaimForSpecificJob(ssn, job, actionBudget)
	if succeeded {
		metrics.IncPodgroupScheduledByAction()
		log.InfraLogger.V(3).Infof(
			"Reclaimed resources for job <%s/%s>, evicting reclaimee tasks: <%v>.",
			job.Namespace, job.Name, reclaimeeTasksNames,
		)
		if err := statement.Commit(); err != nil {
			log.InfraLogger.Errorf("Failed to commit reclaim statement: %v", err)
		}
	} else if shouldStopActionForSearchResult(searchResult) {
		return true
	} else {
		log.InfraLogger.V(3).Infof("Didn't find a reclaim strategy for job <%s/%s>",
			job.Namespace, job.Name)
		smallestFailedJobs.UpdateRepresentative(job)
	}
	return false
}

func solveDeferredResize(ssn *framework.Session, actionBudget *solvers.ActionSearchBudget) deferredresize.Solve {
	return func(job *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) (*framework.Statement, *solvers.SearchResult) {
		if !ssn.CanReclaimResources(job) {
			return nil, nil
		}
		ssn.OnJobSolutionStart()
		_, statement, _, result := solvers.NewJobsSolver(
			maps.Values(ssn.ClusterInfo.Nodes),
			ssn.ReclaimScenarioValidatorFn,
			getOrderedVictimsQueueOnNode(ssn, job, node.Name),
			framework.Reclaim,
			actionBudget,
		).SolveWithResult(ssn, job)
		return statement, result
	}
}

func (ra *reclaimAction) attemptToReclaimForSpecificJob(
	ssn *framework.Session, reclaimer *podgroup_info.PodGroupInfo, actionBudget *solvers.ActionSearchBudget,
) (bool, *framework.Statement, []string, *solvers.SearchResult) {
	queue := ssn.ClusterInfo.Queues[reclaimer.Queue]
	resReq := podgroup_info.GetTasksToAllocateInitResourceVector(reclaimer, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.SimulatedTaskAllocation, ssn.ClusterInfo.MinNodeGPUMemoryMiB)
	log.InfraLogger.V(3).Infof("Attempting to reclaim for job: <%v/%v> of queue <%v>, resources: <%v>",
		reclaimer.Namespace, reclaimer.Name, queue.Name, resReq)

	ssn.OnJobSolutionStart()

	var scopedVictimsQueue solvers.GenerateVictimsQueue
	if nodes := ssn.AssignedNodes(reclaimer.Queue); len(nodes) > 0 {
		scopedVictimsQueue = newVictimsQueueGenerator(ssn, func() map[common_info.PodGroupID]*podgroup_info.PodGroupInfo {
			return getReclaimVictimCandidates(ssn, reclaimer, activeJobsOnNodes(ssn, nodes))
		})
	}

	feasibleNodes := common.FeasibleNodesForJob(maps.Values(ssn.ClusterInfo.Nodes), reclaimer)
	solver := solvers.NewJobsSolverWithScopedVictims(
		feasibleNodes,
		ssn.ReclaimScenarioValidatorFn,
		getOrderedVictimsQueue(ssn, reclaimer),
		scopedVictimsQueue,
		framework.Reclaim,
		actionBudget,
	)
	return solver.SolveWithResult(ssn, reclaimer)
}

func shouldStopActionForSearchResult(result *solvers.SearchResult) bool {
	switch result.Reason() {
	case solvers.SearchResultDeadlineExhausted, solvers.SearchResultNotAttempted:
		return true
	default:
		return false
	}
}

func getOrderedVictimsQueue(ssn *framework.Session, reclaimer *podgroup_info.PodGroupInfo) solvers.GenerateVictimsQueue {
	return newVictimsQueueGenerator(ssn, func() map[common_info.PodGroupID]*podgroup_info.PodGroupInfo {
		return getReclaimVictimCandidates(ssn, reclaimer, ssn.ClusterInfo.PodGroupInfos)
	})
}

func getOrderedVictimsQueueOnNode(
	ssn *framework.Session, reclaimer *podgroup_info.PodGroupInfo, nodeName string,
) solvers.GenerateVictimsQueue {
	return newVictimsQueueGenerator(ssn, func() map[common_info.PodGroupID]*podgroup_info.PodGroupInfo {
		candidates := getReclaimVictimCandidates(ssn, reclaimer, ssn.ClusterInfo.PodGroupInfos)
		for uid, job := range candidates {
			if !deferredresize.HasActiveAllocatedTaskOnNode(job, nodeName) {
				delete(candidates, uid)
			}
		}
		return candidates
	})
}

func newVictimsQueueGenerator(
	ssn *framework.Session, candidates func() map[common_info.PodGroupID]*podgroup_info.PodGroupInfo,
) solvers.GenerateVictimsQueue {
	return utils.NewCachedVictimsQueueGenerator(
		ssn,
		candidates,
		utils.JobsOrderInitOptions{
			FilterNonPreemptible:     true,
			FilterNonActiveAllocated: true,
		},
	)
}

func activeJobsOnNodes(ssn *framework.Session, nodes map[string]*node_info.NodeInfo) map[common_info.PodGroupID]*podgroup_info.PodGroupInfo {
	jobs := make(map[common_info.PodGroupID]*podgroup_info.PodGroupInfo)
	for _, node := range nodes {
		for _, task := range node.PodInfos {
			if job := ssn.ClusterInfo.PodGroupInfos[task.Job]; job != nil && pod_status.IsActiveAllocatedStatus(task.Status) {
				jobs[job.UID] = job
			}
		}
	}
	return jobs
}

func getReclaimVictimCandidates(
	ssn *framework.Session,
	reclaimer *podgroup_info.PodGroupInfo,
	candidates map[common_info.PodGroupID]*podgroup_info.PodGroupInfo,
) map[common_info.PodGroupID]*podgroup_info.PodGroupInfo {
	jobs := make(map[common_info.PodGroupID]*podgroup_info.PodGroupInfo)
	for _, job := range candidates {
		if job.Queue == reclaimer.Queue {
			continue
		}
		if !ssn.ReclaimVictimFilter(reclaimer, job) {
			continue
		}
		jobs[job.UID] = job
	}
	return jobs
}
