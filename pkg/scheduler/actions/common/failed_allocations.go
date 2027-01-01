// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"fmt"
	"slices"
	"strings"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
)

// FailedAllocations remembers the jobs that fit on no node since the allocate action last placed a job. Until it places
// another one the cluster stays the same, so a job with the same signature and requests can't fit either.
// MinimalJobRepresentatives would also skip a job that needs fewer GPUs but more CPU, and here that job may fit.
type FailedAllocations struct {
	ssn     *framework.Session
	enabled bool
	jobs    map[string]*podgroup_info.PodGroupInfo
	nodes   []*node_info.NodeInfo
	// room is the sum of idle and releasing resources per node before the last attempt.
	room []resource_info.ResourceVector
}

func NewFailedAllocations(ssn *framework.Session) *FailedAllocations {
	f := &FailedAllocations{ssn: ssn, enabled: ssn.UseSchedulingSignatures()}
	for _, node := range ssn.ClusterInfo.Nodes {
		// Whether a pod fits into a NUMA zone depends on its containers and QoS class, which the signature doesn't show.
		f.enabled = f.enabled && node.NumaTopology == nil
		f.nodes = append(f.nodes, node)
	}
	f.room = make([]resource_info.ResourceVector, len(f.nodes))
	f.Forget()
	return f
}

// Forget has to be called after every job that was placed.
func (f *FailedAllocations) Forget() {
	f.jobs = map[string]*podgroup_info.PodGroupInfo{}
	if f.enabled {
		f.updateRoom()
	}
}

// updateRoom reports whether a node has more room than before.
func (f *FailedAllocations) updateRoom() (grew bool) {
	var room resource_info.ResourceVector
	for i, node := range f.nodes {
		room = append(room[:0], node.IdleVector...)
		room.Add(node.ReleasingVector)
		grew = grew || !room.LessEqual(f.room[i])
		f.room[i] = append(f.room[i][:0], room...)
	}
	return grew
}

// Add records a job that failed, after its attempt was undone.
func (f *FailedAllocations) Add(job *podgroup_info.PodGroupInfo) {
	if !f.enabled {
		return
	}
	// On nodes with shared GPUs, undoing an attempt doesn't always restore the number of idle GPUs exactly.
	if f.updateRoom() {
		clear(f.jobs)
		return
	}
	key, tasks := f.key(job)
	if key == "" || f.isRepelledByPlacedPod(tasks) {
		return
	}
	foundNoNode := false
	for _, task := range tasks {
		fitErrors, found := job.TasksFitErrors[task.UID]
		if !found {
			continue
		}
		// Only failures on the nodes count, and a few reasons contain the name of the pod.
		if !fitErrors.HasNodeErrors() || strings.Contains(fitErrors.Error(), task.Namespace+"/"+task.Name) {
			return
		}
		foundNoNode = true
	}
	if foundNoNode {
		f.jobs[key] = job
	}
}

// Skip reports whether the same kind of job already failed, and then explains the job with that failure.
func (f *FailedAllocations) Skip(job *podgroup_info.PodGroupInfo) bool {
	if len(f.jobs) == 0 {
		return false
	}
	key, tasks := f.key(job)
	failedJob, found := f.jobs[key]
	if !found {
		return false
	}
	for _, task := range tasks {
		if f.ssn.PrePredicateFn(task, job) != nil {
			return false // the job has a reason of its own
		}
	}

	log.InfraLogger.V(3).Infof("Skipping allocation for job: <%v/%v> - the same kind of job already failed: <%v/%v>",
		job.Namespace, job.Name, failedJob.Namespace, failedJob.Name)
	lastTried := 0
	for i, failedTask := range f.tasksToAllocate(failedJob) {
		if failedErrors := failedJob.TasksFitErrors[failedTask.UID]; failedErrors != nil {
			fitErrors := common_info.NewFitErrors()
			fitErrors.AddReasonCounts(failedErrors)
			job.AddTaskFitErrors(tasks[i], fitErrors)
			lastTried = i
		}
	}
	handleFailedTaskAllocation(job, tasks[lastTried], lastTried)
	return true
}

func (f *FailedAllocations) tasksToAllocate(job *podgroup_info.PodGroupInfo) []*pod_info.PodInfo {
	return podgroup_info.GetTasksToAllocate(job, f.ssn.SubGroupOrderFn, f.ssn.TaskOrderFn, podgroup_info.RealTaskAllocation)
}

// key is empty for jobs that have to be tried every time. Different pods take room from each other, so whether a gang
// of them fits can depend on the order of the nodes.
func (f *FailedAllocations) key(job *podgroup_info.PodGroupInfo) (string, []*pod_info.PodInfo) {
	tasks := f.tasksToAllocate(job)
	if len(tasks) == 0 || len(job.GetAllPodSets()) != 1 {
		return "", nil
	}
	first := tasks[0]
	for _, task := range tasks {
		if task.GetSchedulingConstraintsSignature() != first.GetSchedulingConstraintsSignature() ||
			!slices.Equal(task.ResReqVector, first.ResReqVector) || !isCoveredBySignature(task, len(tasks) > 1) {
			return "", nil
		}
	}
	return fmt.Sprintf("%s|%s|%v", job.Queue, job.GetSchedulingConstraintsSignature(), first.ResReqVector), tasks
}

// isCoveredBySignature leaves out pods whose fit depends on something that the signature doesn't show.
func isCoveredBySignature(task *pod_info.PodInfo, isGang bool) bool {
	spec := &task.Pod.Spec
	if len(spec.ResourceClaims) > 0 || task.ExtendedResourceClaim != nil {
		return false
	}
	// Which GPUs the first parts get can decide whether the others fit.
	if task.IsSharedGPURequest() && (isGang || task.GpuRequirement.GetNumOfGpuDevices() > 1) {
		return false
	}
	if affinity := spec.Affinity; affinity != nil && (affinity.PodAffinity != nil || affinity.PodAntiAffinity != nil) {
		return false
	}
	return len(spec.TopologySpreadConstraints) == 0 && !slices.ContainsFunc(spec.Volumes, func(volume v1.Volume) bool {
		return volume.EmptyDir == nil && volume.HostPath == nil && volume.ConfigMap == nil && volume.Secret == nil &&
			volume.Projected == nil && volume.DownwardAPI == nil
	})
}

// isRepelledByPlacedPod reports whether a placed pod may keep these pods away because of their labels, which are not
// part of the signature. It ignores namespaces, so some jobs are tried again that could have been skipped.
func (f *FailedAllocations) isRepelledByPlacedPod(tasks []*pod_info.PodInfo) bool {
	nodes, err := f.ssn.Cache.SnapshotSharedLister().HavePodsWithRequiredAntiAffinityList()
	if err != nil {
		return true
	}
	for _, node := range nodes {
		for _, placed := range node.GetPodsWithRequiredAntiAffinity() {
			for _, term := range placed.GetRequiredAntiAffinityTerms() {
				if slices.ContainsFunc(tasks, func(task *pod_info.PodInfo) bool {
					return term.Selector.Matches(labels.Set(task.Pod.Labels))
				}) {
					return true
				}
			}
		}
	}
	return false
}
