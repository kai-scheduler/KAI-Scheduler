// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Package restore reapplies the placements saved for pods that wait for evicted pods to leave. It is not a
// configurable action: it has to run before all of them, so that they account for the resources these pods hold.
package restore

import (
	"cmp"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

// Name labels the logs and metrics of the step.
const Name = "restore"

type savedPod struct {
	task    *pod_info.PodInfo
	request *schedulingv1alpha2.PipelineRequest
}

type savedJob struct {
	job  *podgroup_info.PodGroupInfo
	pods []savedPod
}

// Execute binds the pods whose saved room is free and pipelines the rest again. It deletes the placements that do not
// fit anymore, so that the configured actions schedule those pods as usual.
func Execute(ssn *framework.Session) {
	if !ssn.PersistentPipelinesEnabled() || len(ssn.ClusterInfo.PipelineRequests) == 0 {
		return
	}
	log.InfraLogger.V(2).Infof("Enter Restore ...")
	defer log.InfraLogger.V(2).Infof("Leaving Restore ...")

	for _, saved := range savedJobs(ssn) {
		restoreJob(ssn, saved)
	}
}

// savedJobs groups the saved placements of pending pods by job and deletes the ones that cannot be used. Placements of
// pods that no longer exist are left to garbage collection.
func savedJobs(ssn *framework.Session) []*savedJob {
	var jobs []*savedJob
	remaining := len(ssn.ClusterInfo.PipelineRequests)
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		if remaining == 0 {
			break
		}
		saved := &savedJob{job: job}
		for _, task := range job.GetAllPodsMap() {
			request, found := ssn.ClusterInfo.PipelineRequests[task.UID]
			if !found {
				continue
			}
			remaining--
			if task.Status != pod_status.Pending {
				drop(ssn, task, "the pod is not pending")
			} else if _, nodeFound := ssn.ClusterInfo.Nodes[request.Spec.SelectedNode]; !nodeFound {
				drop(ssn, task, "the node is gone")
			} else {
				saved.pods = append(saved.pods, savedPod{task: task, request: request})
			}
		}
		if len(saved.pods) > 0 {
			slices.SortFunc(saved.pods, func(a, b savedPod) int { return compareTasks(ssn, a.task, b.task) })
			jobs = append(jobs, saved)
		}
	}
	// Placements can only compete if the room on a node shrank. Then the higher priority wins, and then the oldest.
	slices.SortFunc(jobs, func(a, b *savedJob) int {
		return cmp.Or(
			cmp.Compare(b.job.Priority, a.job.Priority),
			a.oldestRequest().Time.Compare(b.oldestRequest().Time),
			cmp.Compare(a.job.UID, b.job.UID),
		)
	})
	return jobs
}

func compareTasks(ssn *framework.Session, a, b *pod_info.PodInfo) int {
	if ssn.TaskOrderFn(a, b) {
		return -1
	}
	if ssn.TaskOrderFn(b, a) {
		return 1
	}
	return cmp.Compare(a.UID, b.UID)
}

func (s *savedJob) oldestRequest() metav1.Time {
	oldest := s.pods[0].request.CreationTimestamp
	for _, pod := range s.pods[1:] {
		if pod.request.CreationTimestamp.Before(&oldest) {
			oldest = pod.request.CreationTimestamp
		}
	}
	return oldest
}

func restoreJob(ssn *framework.Session, saved *savedJob) {
	job := saved.job
	alreadyAllocated := job.GetNumAllocatedTasks() > 0
	stmt := ssn.Statement()

	var placed []placedPod
	for _, pod := range saved.pods {
		original := takeRecord(pod.task)
		if placeSavedPod(ssn, stmt, job, pod, original) {
			placed = append(placed, placedPod{task: pod.task, original: original})
			continue
		}
		drop(ssn, pod.task, "it does not fit anymore")
	}
	if len(placed) == 0 {
		return
	}

	if reason := brokenGroupReason(ssn, job); reason != "" {
		stmt.Discard()
		for _, pod := range placed {
			pod.original.restore(pod.task)
			drop(ssn, pod.task, reason)
		}
		return
	}

	pipelined := job.ShouldPipelineJob()
	if pipelined {
		if err := stmt.ConvertAllAllocatedToPipelined(job.UID); err != nil {
			log.InfraLogger.Errorf("Failed to pipeline the saved placements of job <%s/%s>: %v", job.Namespace, job.Name, err)
			stmt.Discard()
			return
		}
	}
	startsNow := !alreadyAllocated && job.GetNumAllocatedTasks() > 0
	if err := stmt.Commit(); err != nil {
		log.InfraLogger.Errorf("Failed to commit the saved placements of job <%s/%s>: %v", job.Namespace, job.Name, err)
		return
	}
	if startsNow {
		common.RecordJobStart(ssn, job)
	}
}

// placeSavedPod places the pod on its saved node, on its saved devices if they still fit. Other pods may have taken
// them, while the node still has room on other devices.
func placeSavedPod(ssn *framework.Session, stmt *framework.Statement, job *podgroup_info.PodGroupInfo,
	pod savedPod, original taskRecord) bool {
	node := ssn.ClusterInfo.Nodes[pod.request.Spec.SelectedNode]
	attempt := func(place func() bool) bool {
		checkpoint := stmt.Checkpoint()
		if place() {
			return true
		}
		if err := stmt.Rollback(checkpoint); err != nil {
			log.InfraLogger.Errorf("Failed to roll back the saved placement of task <%s/%s>: %v",
				pod.task.Namespace, pod.task.Name, err)
		}
		original.restore(pod.task)
		return false
	}

	applyRequest(pod.task, pod.request)
	if attempt(func() bool { return common.PlaceTaskOnRecordedDevices(ssn, stmt, job, pod.task, node) }) {
		return true
	}
	return hasRecordedDevices(pod.request) &&
		attempt(func() bool { return common.PlaceTaskOnNode(ssn, stmt, pod.task, node) })
}

func hasRecordedDevices(request *schedulingv1alpha2.PipelineRequest) bool {
	return len(request.Spec.SelectedFractionalGpuGroups) > 0 || len(request.Spec.ResourceClaimAllocations) > 0 ||
		request.Spec.ExtendedResourceClaimAllocation != nil
}

func brokenGroupReason(ssn *framework.Session, job *podgroup_info.PodGroupInfo) string {
	if !podgroup_info.IsMinRequirementSatisfied(job) {
		return "the rest of its gang has no placement"
	}
	if !isRequiredTopologyKept(ssn, job) {
		return "its group does not meet the required topology anymore"
	}
	return ""
}

func drop(ssn *framework.Session, task *pod_info.PodInfo, reason string) {
	log.InfraLogger.V(3).Infof("Dropping the saved placement of task <%s/%s>: %s", task.Namespace, task.Name, reason)
	if err := ssn.DeletePipelineRequest(task.UID); err != nil {
		log.InfraLogger.Errorf("Failed to delete the saved placement of task <%s/%s>: %v", task.Namespace, task.Name, err)
	}
}

// taskRecord is the placement state of a task that the DRA and GPU sharing code would reuse on another node.
type taskRecord struct {
	resourceClaims bindrequest_info.ResourceClaimInfo
	extendedClaim  *pod_info.ExtendedResourceClaim
	gpuGroups      []schedulingv1alpha2.FractionalGpuGroup
	numa           pod_info.NUMAPlacement
}

type placedPod struct {
	task     *pod_info.PodInfo
	original taskRecord
}

func takeRecord(task *pod_info.PodInfo) taskRecord {
	return taskRecord{
		resourceClaims: task.ResourceClaimInfo.Clone(),
		extendedClaim:  task.ExtendedResourceClaim,
		gpuGroups:      task.FractionalGpuGroups,
		numa:           task.NUMAPlacement.Clone(),
	}
}

func (r taskRecord) restore(task *pod_info.PodInfo) {
	task.ResourceClaimInfo = r.resourceClaims.Clone()
	task.ExtendedResourceClaim = r.extendedClaim
	task.FractionalGpuGroups = r.gpuGroups
	task.NUMAPlacement = r.numa.Clone()
}

// applyRequest records the saved devices on the task. NUMA zones are predicted again: the kubelet picks them when the
// pod starts, from what is free then.
func applyRequest(task *pod_info.PodInfo, request *schedulingv1alpha2.PipelineRequest) {
	task.SetFractionalGpuGroups(request.Spec.SelectedFractionalGpuGroupsOrDefault())
	for _, claim := range request.Spec.ResourceClaimAllocations {
		// A shared claim that is already allocated keeps its allocation.
		if info := task.ResourceClaimInfo[claim.Name]; info != nil && info.Allocation == nil {
			task.ResourceClaimInfo[claim.Name] = claim.DeepCopy()
		}
	}
	if extended := request.Spec.ExtendedResourceClaimAllocation; extended != nil && task.ExtendedResourceClaim == nil {
		task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{Allocation: extended.DeepCopy()}
	}
}
