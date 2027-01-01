// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func (ssn *Session) PersistentPipelinesEnabled() bool {
	return ssn.SchedulerParams.PersistentPipelines
}

func (ssn *Session) OverridePersistentPipelines(enabled bool) {
	ssn.SchedulerParams.PersistentPipelines = enabled
}

// DeletePipelineRequest forgets the saved placement of a pod, if it has one.
func (ssn *Session) DeletePipelineRequest(podID common_info.PodID) error {
	request, found := ssn.ClusterInfo.PipelineRequests[podID]
	if !found {
		return nil
	}
	if err := ssn.Cache.DeletePipelineRequest(request); err != nil {
		return err
	}
	delete(ssn.ClusterInfo.PipelineRequests, podID)
	return nil
}

// savePipelineRequest saves the placement of a pipelined task. The pod is scheduled as usual if it fails.
func (ssn *Session) savePipelineRequest(task *pod_info.PodInfo) {
	request, err := ssn.Cache.SavePipelineRequest(task, pipelineRequestSpec(task, ssn.ClusterInfo.Nodes[task.NodeName]))
	if err == nil {
		if ssn.ClusterInfo.PipelineRequests == nil {
			ssn.ClusterInfo.PipelineRequests = map[common_info.PodID]*schedulingv1alpha2.PipelineRequest{}
		}
		ssn.ClusterInfo.PipelineRequests[task.UID] = request
		return
	}
	log.InfraLogger.Errorf("Failed to save the pipelined placement of task <%v/%v> on node <%v>: %v",
		task.Namespace, task.Name, task.NodeName, err)
	// The pod moved, so an earlier saved placement is wrong now.
	if err := ssn.DeletePipelineRequest(task.UID); err != nil {
		log.InfraLogger.Errorf("Failed to delete the previous placement of task <%v/%v>: %v",
			task.Namespace, task.Name, err)
	}
}

// isPlacementSaved reports whether the task is pipelined to the placement saved for it.
func (ssn *Session) isPlacementSaved(task *pod_info.PodInfo) bool {
	request, found := ssn.ClusterInfo.PipelineRequests[task.UID]
	if !found {
		return false
	}
	// NUMA zones are predicted again in every cycle.
	saved, current := request.Spec.DeepCopy(), pipelineRequestSpec(task, nil)
	saved.PredictedNUMAZones, saved.PredictedNUMAMemoryGroups = nil, nil
	return equality.Semantic.DeepEqual(*saved, current)
}

func pipelineRequestSpec(task *pod_info.PodInfo, node *node_info.NodeInfo) schedulingv1alpha2.PipelineRequestSpec {
	claims := task.ResourceClaimInfo.ToSlice()
	slices.SortFunc(claims, func(a, b schedulingv1alpha2.ResourceClaimAllocation) int {
		return strings.Compare(a.Name, b.Name)
	})
	return schedulingv1alpha2.PipelineRequestSpec{
		PodName:                         task.Name,
		PodUID:                          task.Pod.UID,
		SelectedNode:                    task.NodeName,
		SelectedFractionalGpuGroups:     task.FractionalGpuGroupsOrDefault(),
		ResourceClaimAllocations:        claims,
		ExtendedResourceClaimAllocation: task.ExtendedResourceClaimAllocation(),
		PredictedNUMAZones:              numaPlacementToZones(task, node),
		PredictedNUMAMemoryGroups:       numaPlacementToMemoryGroups(task, node),
	}
}

// makesRoomByEviction reports whether the statement evicts anything, running pods or pipelines.
func (s *Statement) makesRoomByEviction() bool {
	for i, op := range s.operations {
		if op.Name() == evict && s.operationValid(i) {
			return true
		}
	}
	return false
}

// isPlacedInStatement reports whether the statement pipelines the task to a node.
func (s *Statement) isPlacedInStatement(task *pod_info.PodInfo) bool {
	for i, op := range s.operations {
		if op.Name() == pipeline && op.TaskInfo().UID == task.UID && s.operationValid(i) {
			return true
		}
	}
	return false
}

// isPendingPod reports whether the task's pod still waits for a node. A victim that is moved is not: its pod is
// deleted, and the replacement is a new pod.
func (s *Statement) isPendingPod(task *pod_info.PodInfo) bool {
	if task.IsResizeStandIn || task.BindRequest != nil || task.Pod.Spec.NodeName != "" || task.Pod.DeletionTimestamp != nil {
		return false
	}
	for i, op := range s.operations {
		if evictOp, ok := op.(evictOperation); ok && op.TaskInfo().UID == task.UID &&
			evictOp.previousStatus != pod_status.Pipelined && s.operationValid(i) {
			return false
		}
	}
	return true
}
