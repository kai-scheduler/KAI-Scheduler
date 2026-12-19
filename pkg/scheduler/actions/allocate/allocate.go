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

package allocate

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/allocprobe"

	"time"

	"golang.org/x/exp/maps"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
)

type allocateAction struct {
}

func New() *allocateAction {
	return &allocateAction{}
}

func (alloc *allocateAction) Name() framework.ActionType {
	return framework.Allocate
}

func (alloc *allocateAction) Execute(ssn *framework.Session) {
	log.InfraLogger.V(2).Infof("Enter Allocate ...")
	defer log.InfraLogger.V(2).Infof("Leaving Allocate ...")

	jobsOrderByQueues := utils.NewJobsOrderByQueues(ssn, utils.JobsOrderInitOptions{
		FilterNonPending:  true,
		FilterUnready:     true,
		MaxJobsQueueDepth: ssn.GetJobsDepth(framework.Allocate),
	})
	jobsOrderByQueues.InitializeWithJobs(ssn.ClusterInfo.PodGroupInfos)

	log.InfraLogger.V(2).Infof("There are <%d> PodGroupInfos and <%d> Queues in total for scheduling",
		jobsOrderByQueues.Len(), ssn.CountLeafQueues())
	for !jobsOrderByQueues.IsEmpty() {
		job := jobsOrderByQueues.PopNextJob()
		stmt := ssn.Statement()
		alreadyAllocated := job.GetNumAllocatedTasks() > 0
		planStart := time.Now()
		if ok, pipelined := attemptToAllocateJob(ssn, stmt, job); ok {
			metrics.IncPodgroupScheduledByAction()
			commitStart := time.Now()
			err := stmt.Commit()
			allocprobe.Emit("commit", allocprobe.Fields{"session": ssn.ID, "job": job.Name, "plan": commitStart.Sub(planStart).Microseconds(), "elapsed": allocprobe.Since(commitStart), "result": allocprobe.Result(err), "pipeline": pipelined})
			if err == nil && !pipelined && !alreadyAllocated {
				if job.LastStartTimestamp == nil {
					observeTimeToFirstAllocation(ssn, job)
				}
				setLastStartTimestamp(job)
			}
			if err == nil && podgroup_info.HasTasksToAllocate(job, podgroup_info.RealTaskAllocation) {
				jobsOrderByQueues.PushJob(job)
				continue
			}
		} else {
			allocprobe.Discards.Add(1)
			allocprobe.Emit("discard", allocprobe.Fields{"session": ssn.ID, "job": job.Name, "plan": allocprobe.Since(planStart)})
			stmt.Discard()
		}
	}
}

func attemptToAllocateJob(ssn *framework.Session, stmt *framework.Statement, job *podgroup_info.PodGroupInfo) (allocated, pipelined bool) {
	queue := ssn.ClusterInfo.Queues[job.Queue]

	resReq := podgroup_info.GetTasksToAllocateInitResourceVector(job, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.RealTaskAllocation,
		ssn.ClusterInfo.MinNodeGPUMemoryMiB)
	log.InfraLogger.V(3).Infof("Attempting to allocate job: <%v/%v> of queue <%v>, resources: <%v>",
		job.Namespace, job.Name, queue.Name, resReq)

	nodes := maps.Values(ssn.ClusterInfo.Nodes)
	if !common.AllocateJob(ssn, stmt, nodes, job, podgroup_info.RealTaskAllocation) {
		log.InfraLogger.V(3).Infof("Could not allocate resources for job: <%v/%v> of queue <%v>",
			job.Namespace, job.Name, job.Queue)
		return false, false
	}
	pipelined = false
	if job.ShouldPipelineJob() {
		log.InfraLogger.V(3).Infof(
			"Some tasks were pipelined, setting all job to be pipelined for job: <%v/%v>",
			job.Namespace, job.Name)
		err := stmt.ConvertAllAllocatedToPipelined(job.UID)
		if err != nil {
			log.InfraLogger.Errorf(
				"Failed to covert tasks from allocated to pipelined for job: <%v/%v>, error: <%v>",
				job.Namespace, job.Name, err)
			return false, false
		}
		pipelined = true
	} else {
		log.InfraLogger.V(3).Infof("Succesfully allocated resources for job: <%v/%v>",
			job.Namespace, job.Name)
	}

	return true, pipelined
}

func observeTimeToFirstAllocation(ssn *framework.Session, job *podgroup_info.PodGroupInfo) {
	queue, found := ssn.ClusterInfo.Queues[job.Queue]
	if !found || job.CreationTimestamp.IsZero() {
		return
	}
	metrics.ObservePodGroupTimeToFirstAllocation(queue.Name, string(queue.UID), queue.DisplayName,
		time.Since(job.CreationTimestamp.Time))
}

func setLastStartTimestamp(job *podgroup_info.PodGroupInfo) {
	timeNow := time.Now()
	job.LastStartTimestamp = &timeNow
}
