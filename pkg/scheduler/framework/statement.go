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

package framework

import (
	"fmt"
	"time"

	"golang.org/x/exp/slices"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

type Statement struct {
	operations []Operation
	// undoneBy[i] is the index of the latest undo operation targeting operation i, or -1.
	// It always has the same length as operations.
	undoneBy []int
	// taskOps maps a task UID to the indices (ascending) of its non-undo operations.
	taskOps   map[common_info.PodID][]int
	ssn       *Session
	sessionID string
}

// appendOperation records op and keeps the validity and per-task indexes in sync.
func (s *Statement) appendOperation(op Operation) int {
	idx := len(s.operations)
	s.operations = append(s.operations, op)
	s.undoneBy = append(s.undoneBy, -1)
	if op.Name() != undo {
		if uid := op.TaskInfo().UID; uid != "" {
			if s.taskOps == nil {
				s.taskOps = map[common_info.PodID][]int{}
			}
			s.taskOps[uid] = append(s.taskOps[uid], idx)
		}
	}
	return idx
}

type Checkpoint int

func (s *Statement) Checkpoint() Checkpoint {
	return Checkpoint(len(s.operations))
}

func (s *Statement) Rollback(cp Checkpoint) error {
	if cp < 0 || int(cp) > len(s.operations) {
		return fmt.Errorf("invalid checkpoint %d, statement has %d operations", cp, len(s.operations))
	}

	for i := len(s.operations) - 1; i >= int(cp); i-- {
		if err := s.undoOperation(i); err != nil {
			return fmt.Errorf("failed to rollback operation %d: %v", i, err)
		}
	}

	for i := len(s.operations) - 1; i >= int(cp); i-- {
		if undoOp, ok := s.operations[i].(undoOperation); ok {
			if undoOp.operationIndex < int(cp) {
				s.undoneBy[undoOp.operationIndex] = undoOp.prevUndoneBy
			}
			continue
		}
		if uid := s.operations[i].TaskInfo().UID; uid != "" {
			ops := s.taskOps[uid]
			for len(ops) > 0 && ops[len(ops)-1] >= int(cp) {
				ops = ops[:len(ops)-1]
			}
			if len(ops) == 0 {
				delete(s.taskOps, uid)
			} else {
				s.taskOps[uid] = ops
			}
		}
	}

	s.operations = s.operations[:cp]
	s.undoneBy = s.undoneBy[:cp]
	return nil
}

func (s *Statement) Evict(reclaimeeTask *pod_info.PodInfo, message string,
	evictionMetadata eviction_info.EvictionMetadata) error {
	// Update status in session
	job, jobFound := s.ssn.ClusterInfo.PodGroupInfos[reclaimeeTask.Job]
	if !jobFound {
		log.InfraLogger.Errorf("Failed to find Job <%s> in session <%s>",
			reclaimeeTask.Job, s.sessionID)
		return fmt.Errorf("failed to find job <%s> in session", reclaimeeTask.Job)
	}

	node, nodeFound := s.ssn.ClusterInfo.Nodes[reclaimeeTask.NodeName]
	if !nodeFound {
		log.InfraLogger.Errorf("Failed to find node: %v", reclaimeeTask.NodeName)
		return fmt.Errorf("node doesn't exist in sesssion: <%s>", reclaimeeTask.NodeName)
	}

	previousStatus := reclaimeeTask.Status
	previousFractionalGpuGroups := cloneFractionalGpuGroups(reclaimeeTask.FractionalGpuGroups)
	previousNumaPlacement := reclaimeeTask.NUMAPlacement.Clone()
	previousIsVirtualStatus := reclaimeeTask.IsVirtualStatus
	var previousResourceClaimInfo bindrequest_info.ResourceClaimInfo
	if reclaimeeTask.ResourceClaimInfo != nil {
		previousResourceClaimInfo = reclaimeeTask.ResourceClaimInfo.Clone()
	}

	if err := job.UpdateTaskStatus(reclaimeeTask, pod_status.Releasing); err != nil {
		log.InfraLogger.Errorf("Failed to update task <%v/%v> status to %v in Session <%v>: %v",
			reclaimeeTask.Namespace, reclaimeeTask.Name, pod_status.Releasing, s.sessionID, err)
		return fmt.Errorf("failed to update task status for <%v/%v>", reclaimeeTask.Namespace, reclaimeeTask.Name)
	}
	// Mark the eviction as this session's before re-indexing, so the node leaves the victim
	// out of its inter-pod affinity index (see node_info.excludedFromPodAffinity).
	reclaimeeTask.IsVirtualStatus = true
	if err := node.UpdateTask(reclaimeeTask); err != nil {
		reclaimeeTask.IsVirtualStatus = previousIsVirtualStatus
		log.InfraLogger.Errorf("Failed to update task <%v/%v> status to %v in Session <%v>: %v",
			reclaimeeTask.Namespace, reclaimeeTask.Name, pod_status.Releasing, s.sessionID, err)
		return fmt.Errorf("failed to update task <%v/%v>", reclaimeeTask.Namespace, reclaimeeTask.Name)
	}

	for _, eh := range s.ssn.eventHandlers {
		if eh.DeallocateFunc != nil {
			eh.DeallocateFunc(&Event{
				Task: reclaimeeTask,
			})
		}
	}

	s.appendOperation(
		evictOperation{
			taskInfo:                    reclaimeeTask,
			previousStatus:              previousStatus,
			previousNode:                node,
			previousFractionalGpuGroups: previousFractionalGpuGroups,
			previousNumaPlacement:       previousNumaPlacement,
			message:                     message,
			evictionMetadata:            evictionMetadata,
			reverseOperation: func() error {
				return s.unevict(
					reclaimeeTask, previousStatus, node, previousFractionalGpuGroups,
					previousNumaPlacement, previousResourceClaimInfo, previousIsVirtualStatus)
			},
		},
	)
	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Statement evicted task: <%v/%v> from node: <%v>",
			reclaimeeTask.Namespace, reclaimeeTask.Name, node.Name)
	})

	return nil
}

func (s *Statement) commitEvict(reclaimee *pod_info.PodInfo, evictOp evictOperation) error {
	reclaimeePodGroup, found := s.ssn.ClusterInfo.PodGroupInfos[reclaimee.Job]
	if !found {
		return fmt.Errorf("could not reclaim pod <%v/%v> because could not find its podGroup <%v>",
			reclaimee.Namespace, reclaimee.Name, reclaimee.Job)
	}

	previousStatus := reclaimee.Status
	previousFractionalGpuGroups := cloneFractionalGpuGroups(reclaimee.FractionalGpuGroups)
	previousNumaPlacement := reclaimee.NUMAPlacement.Clone()
	previousResourceClaimInfo := reclaimee.ResourceClaimInfo
	previousIsVirtualStatus := reclaimee.IsVirtualStatus
	if err := s.ssn.Cache.Evict(reclaimee.Pod, reclaimeePodGroup, evictOp.evictionMetadata, evictOp.message); err != nil {
		log.InfraLogger.Errorf("Failed to evict task <%v/%v>: %v.", reclaimee.Namespace, reclaimee.Name, err)
		if e := s.unevict(
			reclaimee, previousStatus, evictOp.previousNode, previousFractionalGpuGroups,
			previousNumaPlacement, previousResourceClaimInfo, previousIsVirtualStatus); e != nil {
			log.InfraLogger.Errorf("Failed to un-evict task <%v/%v>: %v.",
				reclaimee.Namespace, reclaimee.Name, e)
		}
		return err
	}
	reclaimee.IsVirtualStatus = false

	evictionTime := time.Now()
	reclaimeePodGroup.LastEvictionTimestamp = &evictionTime

	return nil
}

func (s *Statement) unevict(
	reclaimee *pod_info.PodInfo, previousStatus pod_status.PodStatus, node *node_info.NodeInfo,
	previousFractionalGpuGroups []schedulingv1alpha2.FractionalGpuGroup,
	previousNumaPlacement pod_info.NUMAPlacement,
	previousResourceClaimInfo bindrequest_info.ResourceClaimInfo, previousIsVirtualStatus bool) error {
	// Update status in session
	job, found := s.ssn.ClusterInfo.PodGroupInfos[reclaimee.Job]
	if found {
		if err := job.UpdateTaskStatus(reclaimee, previousStatus); err != nil {
			log.InfraLogger.Errorf("Failed to update task <%v/%v> status to %v in Session <%v>: %v",
				reclaimee.Namespace, reclaimee.Name, pod_status.Releasing, s.sessionID, err)
		}
	} else {
		log.InfraLogger.Errorf("Failed to find Job <%s> in Session <%s> index when binding.",
			reclaimee.Job, s.sessionID)
	}
	reclaimee.FractionalGpuGroups = previousFractionalGpuGroups
	reclaimee.NUMAPlacement = previousNumaPlacement.Clone()
	reclaimee.IsVirtualStatus = previousIsVirtualStatus
	reclaimee.ResourceClaimInfo = previousResourceClaimInfo.Clone()

	// Update task in node.
	if node != nil {
		key := pod_info.PodKey(reclaimee.Pod)
		if _, found := node.PodInfos[key]; found {
			if err := node.UpdateTask(reclaimee); err != nil {
				log.InfraLogger.Errorf("Failed to update task <%v/%v> status to %v in Session <%v>: %v",
					reclaimee.Namespace, reclaimee.Name, pod_status.Releasing, s.sessionID, err)
			}
		} else if err := node.AddTask(reclaimee); err != nil {
			// This can happen if job was 1st evicted, then pipelined -> it will cause the job to not be in the node
			log.InfraLogger.Errorf("Failed to add task <%v/%v> status to %v in Session <%v>: %v",
				reclaimee.Namespace, reclaimee.Name, pod_status.Releasing, s.sessionID, err)
		}
	}

	for _, eh := range s.ssn.eventHandlers {
		if eh.AllocateFunc != nil {
			eh.AllocateFunc(&Event{
				Task: reclaimee,
			})
		}
	}

	return nil
}

func (s *Statement) Pipeline(task *pod_info.PodInfo, hostname string, canUndoEviction bool) error {
	// Only update status in session
	job, foundJob := s.ssn.ClusterInfo.PodGroupInfos[task.Job]
	node, foundNode := s.ssn.ClusterInfo.Nodes[hostname]
	if !foundNode || !foundJob {
		log.InfraLogger.Errorf("Failed to find Node <%s> or job: <%s> in Session <%s> index when binding.",
			hostname, task.Job, s.sessionID)
		return fmt.Errorf("failed to find node: <%v> or job: <%v>", hostname, task.Job)
	}

	taskKey := pod_info.PodKey(task.Pod)
	taskOnNode, foundOnNode := node.PodInfos[taskKey]
	gpuPlacementChanged := false
	numaPlacementChanged := false
	if foundOnNode {
		taskGPUGroups := task.GPUGroupIDs()
		taskOnNodeGPUGroups := taskOnNode.GPUGroupIDs()
		gpuPlacementChanged = len(taskGPUGroups) > 0 && task.IsSharedGPUAllocation() &&
			!slices.Equal(taskGPUGroups, []string{"-1"}) && !slices.Equal(taskGPUGroups, taskOnNodeGPUGroups)
		numaPlacementChanged = !task.NUMAPlacement.IsEmpty() &&
			!task.NUMAPlacement.Equal(taskOnNode.NUMAPlacement)
	}

	// If the task already exist on the node, we assume it was evicted before.
	// If eviction undo is allowed and there is no special reason we should update on the node, then we need to unevict instead of pipelining it.
	if foundOnNode && canUndoEviction && !gpuPlacementChanged && !numaPlacementChanged {
		task.FractionalGpuGroups = cloneFractionalGpuGroups(taskOnNode.FractionalGpuGroups)
		task.NUMAPlacement = taskOnNode.NUMAPlacement.Clone()
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof("Task: <%v/%v> already exists on node: <%v>, unevicting it", task.Namespace, task.Name, hostname)
		})
		if err := s.Unevict(task); err != nil {
			log.InfraLogger.Errorf("Failed to unevict task <%v/%v> to node <%v> in Session <%v>: %v",
				task.Namespace, task.Name, hostname, s.sessionID, err)
			return err
		}
		return nil
	}

	previousStatus := task.Status
	if err := job.UpdateTaskStatus(task, pod_status.Pipelined); err != nil {
		log.InfraLogger.Errorf("Failed to update task <%v/%v> status to %v in Session <%v>: %v",
			task.Namespace, task.Name, pod_status.Pipelined, s.sessionID, err)
		return err
	}

	previousNode := task.NodeName
	task.NodeName = hostname
	previousFractionalGpuGroups := cloneFractionalGpuGroups(task.FractionalGpuGroups)
	previousNumaPlacement := task.NUMAPlacement.Clone()
	if numaPlacementChanged {
		previousNumaPlacement = taskOnNode.NUMAPlacement.Clone()
	}
	previousIsVirtualStatus := task.IsVirtualStatus
	var previousResourceClaimInfo bindrequest_info.ResourceClaimInfo
	if task.ResourceClaimInfo != nil {
		previousResourceClaimInfo = task.ResourceClaimInfo.Clone()
	}

	var replacedTaskOnNode *pod_info.PodInfo
	var updatedTaskOnSameNode bool
	if gpuPlacementChanged {
		replacedTaskOnNode = taskOnNode
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof(
				"Task: <%v/%v> already exists on node: <%v> on gpu index of: <%v>, moving it to index: <%v>",
				task.Namespace, task.Name, hostname, taskOnNode.GPUGroupIDs(), task.GPUGroupIDs())
		})
		previousFractionalGpuGroups = cloneFractionalGpuGroups(taskOnNode.FractionalGpuGroups)
		if err := node.ConsolidateSharedPodInfoToDifferentGPU(task); err != nil {
			log.InfraLogger.Errorf("Failed to unevict task <%v/%v> to node <%v> in Session <%v>: %v",
				task.Namespace, task.Name, hostname, s.sessionID, err)
			return err
		}
	} else if foundOnNode {
		updatedTaskOnSameNode = true
		if err := node.UpdateTask(task); err != nil {
			log.InfraLogger.Errorf("Failed to update task <%v/%v> to node <%v> in Session <%v>: %v",
				task.Namespace, task.Name, hostname, s.sessionID, err)
		}
	} else if err := node.AddTask(task); err != nil {
		log.InfraLogger.Errorf("Failed to pipeline task <%v/%v> to node <%v> in Session <%v>: %v",
			task.Namespace, task.Name, hostname, s.sessionID, err)
		return err
	}

	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("After pipelined Task <%v/%v> to Node <%v>: idle <%v>, used <%v>, releasing <%v>",
			task.Namespace, task.Name, node.Name, node.IdleVector, node.UsedVector, node.ReleasingVector)
	})

	for _, eh := range s.ssn.eventHandlers {
		if eh.AllocateFunc != nil {
			eh.AllocateFunc(&Event{
				Task: task,
			})
		}
	}

	nextFractionalGpuGroups := cloneFractionalGpuGroups(task.FractionalGpuGroups)
	nextNumaPlacement := task.NUMAPlacement.Clone()
	var nextResourceClaimInfo bindrequest_info.ResourceClaimInfo
	if task.ResourceClaimInfo != nil {
		nextResourceClaimInfo = task.ResourceClaimInfo.Clone()
	}

	s.appendOperation(pipelineOperation{
		taskInfo:                    task,
		previousStatus:              previousStatus,
		previousNode:                previousNode,
		previousFractionalGpuGroups: previousFractionalGpuGroups,
		previousNumaPlacement:       previousNumaPlacement,
		previousResourceClaimInfo:   previousResourceClaimInfo,
		nextNode:                    hostname,
		nextFractionalGpuGroups:     nextFractionalGpuGroups,
		nextNumaPlacement:           nextNumaPlacement,
		nextResourceClaimInfo:       nextResourceClaimInfo,
		message:                     fmt.Sprintf("Pod %s/%s was pipelined to node %s", task.Namespace, task.Name, node.Name),
		reverseOperation: func() error {
			return s.unpipeline(
				task, previousNode, previousStatus, previousFractionalGpuGroups,
				previousNumaPlacement, previousResourceClaimInfo, previousIsVirtualStatus,
				replacedTaskOnNode, updatedTaskOnSameNode)
		},
	})
	task.IsVirtualStatus = true

	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof(
			"Statement pipelined task: <%v/%v> to node: <%v>, gpuGroup: <%v>",
			task.Namespace, task.Name, hostname, task.GPUGroupIDs())
	})

	return nil
}

func (s *Statement) Allocate(task *pod_info.PodInfo, hostname string) error {
	node := s.ssn.ClusterInfo.Nodes[hostname]

	// Only update status in session
	job, found := s.ssn.ClusterInfo.PodGroupInfos[task.Job]
	if found {
		if err := job.UpdateTaskStatus(task, pod_status.Allocated); err != nil {
			log.InfraLogger.Errorf("Failed to update task <%v/%v> status to %v in Session <%v>: %v",
				task.Namespace, task.Name, pod_status.Allocated, s.sessionID, err)
			return err
		}
	} else {
		log.InfraLogger.Errorf("Failed to find Job <%s> in Session <%s> index when binding.",
			task.Job, s.sessionID)
		return fmt.Errorf("failed to find job %s", task.Job)
	}

	task.NodeName = hostname

	if node, found := s.ssn.ClusterInfo.Nodes[hostname]; found {
		if err := node.AddTask(task); err != nil {
			log.InfraLogger.Errorf("Failed to add task <%v/%v> to node <%v> in Session <%v>: %v",
				task.Namespace, task.Name, hostname, s.sessionID, err)
			return err
		}
		log.InfraLogger.V(5).Do(func() {
			log.InfraLogger.Infof(
				"After allocated Task <%v/%v> to Node <%v>: idle <%v>, used <%v>, releasing <%v>",
				task.Namespace, task.Name, node.Name, node.IdleVector, node.UsedVector, node.ReleasingVector)
		})
	} else {
		log.InfraLogger.Errorf("Failed to find Node <%s> in Session <%s> index when binding.",
			hostname, s.sessionID)
		return fmt.Errorf("failed to find node %s", hostname)
	}

	// Snapshot the placement before AllocateFunc sets it, so unallocate can restore
	// it (the plugin's AllocateFunc fills NUMAPlacement for a fresh task).
	previousNumaPlacement := task.NUMAPlacement.Clone()

	// Callbacks
	for _, eh := range s.ssn.eventHandlers {
		if eh.AllocateFunc != nil {
			eh.AllocateFunc(&Event{
				Task: task,
			})
		}
	}

	// Update status in session
	previousIsVirtualStatus := task.IsVirtualStatus
	s.appendOperation(
		allocateOperation{
			taskInfo: task.Clone(),
			nextNode: node.Name,
			reverseOperation: func() error {
				return s.unallocate(task, node.Name, previousNumaPlacement, previousIsVirtualStatus)
			},
		},
	)
	task.IsVirtualStatus = true

	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof(
			"Statement allocated task: <%v/%v> to node: <%v>",
			task.Namespace, task.Name, hostname)
	})

	return nil
}

func (s *Statement) commitAllocate(task *pod_info.PodInfo) error {
	hostname := task.NodeName
	node, found := s.ssn.ClusterInfo.Nodes[hostname]
	if !found {
		log.InfraLogger.Errorf("Failed to find node: %v", hostname)
		return fmt.Errorf("node doesn't exist on cluster")
	}

	var err error
	defer func() {
		if err != nil {
			s.cleanupFailedAllocation(task, node)
		}
	}()

	if task.IsFractionAllocation() {
		for _, gpuGroup := range task.GPUGroupIDs() {
			if _, found := node.UsedSharedGPUsMemory[gpuGroup]; !found {
				node.UsedSharedGPUsMemory[gpuGroup] = 0
			}
		}
	}

	if err = s.ssn.BindPod(task); err != nil {
		log.InfraLogger.Errorf("Failed to bind task <%v/%v>. Error: %v",
			task.Namespace, task.Name, err)
	}

	return err
}

// unallocate the pod for task
func (s *Statement) unallocate(task *pod_info.PodInfo, previousNodeName string,
	previousNumaPlacement pod_info.NUMAPlacement, previousIsVirtualStatus bool) error {
	// Update status in session
	job, found := s.ssn.ClusterInfo.PodGroupInfos[task.Job]
	if found {
		if err := job.UpdateTaskStatus(task, pod_status.Pending); err != nil {
			log.InfraLogger.Errorf("Failed to update task <%v/%v> status to %v in Session <%v>: %v",
				task.Namespace, task.Name, pod_status.Pending, s.sessionID, err)
		}
	} else {
		log.InfraLogger.Errorf("Failed to find Job <%s> in Session <%s> index when unallocating.",
			task.Job, s.sessionID)
	}

	if node, found := s.ssn.ClusterInfo.Nodes[task.NodeName]; found {
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof("Remove Task <%v> from node <%v>", task.Name, task.NodeName)
		})
		err := node.RemoveTask(task)
		if err != nil {
			log.InfraLogger.Errorf("Failed to remove Task <%v> on node <%v>: %s", task.Name, task.NodeName, err.Error())
		}
	} else {
		log.InfraLogger.Errorf("Failed to find node: %v", previousNodeName)
		return fmt.Errorf("node doesn't exist on cluster")
	}

	task.IsVirtualStatus = previousIsVirtualStatus

	for _, eh := range s.ssn.eventHandlers {
		if eh.DeallocateFunc != nil {
			eh.DeallocateFunc(&Event{
				Task: task,
			})
		}
	}

	task.NodeName = ""
	task.NUMAPlacement = previousNumaPlacement.Clone()
	return nil
}

func (s *Statement) commitPipeline(task *pod_info.PodInfo, message string) {
	s.ssn.Cache.TaskPipelined(task, message)
}

func (s *Statement) unpipeline(
	task *pod_info.PodInfo, previousNode string, previousStatus pod_status.PodStatus,
	previousFractionalGpuGroups []schedulingv1alpha2.FractionalGpuGroup,
	previousNumaPlacement pod_info.NUMAPlacement,
	previousResourceClaimInfo bindrequest_info.ResourceClaimInfo,
	previousIsVirtualStatus bool,
	replacedTaskOnNode *pod_info.PodInfo,
	updatedTaskOnSameNode bool) error {
	// Only update status in session
	job, found := s.ssn.ClusterInfo.PodGroupInfos[task.Job]
	if found {
		statusToRevertTo := previousStatus
		if err := job.UpdateTaskStatus(task, statusToRevertTo); err != nil {
			log.InfraLogger.Errorf("Failed to update task <%v/%v> status to %v in Session <%v>: %v",
				task.Namespace, task.Name, statusToRevertTo, s.sessionID, err)
		}
	} else {
		log.InfraLogger.Errorf("Failed to find Job <%s> in Session <%s> index when binding.",
			task.Job, s.sessionID)
	}

	hostname := task.NodeName
	task.FractionalGpuGroups = previousFractionalGpuGroups
	task.ResourceClaimInfo = previousResourceClaimInfo.Clone()
	task.IsVirtualStatus = previousIsVirtualStatus

	node, foundNode := s.ssn.ClusterInfo.Nodes[hostname]
	if !foundNode {
		log.InfraLogger.Errorf("Failed to find Node <%s> in Session <%s> index when binding.",
			hostname, s.sessionID)
		return fmt.Errorf("node doesnt exist on cluster")
	}
	if err := node.RemoveTask(task); err != nil {
		log.InfraLogger.Errorf("Failed to unpipeline task <%v/%v> from node <%v> in Session <%v>: %v",
			task.Namespace, task.Name, hostname, s.sessionID, err)
	}

	for _, eh := range s.ssn.eventHandlers {
		if eh.DeallocateFunc != nil {
			eh.DeallocateFunc(&Event{
				Task: task,
			})
		}
	}

	task.NodeName = previousNode
	task.NUMAPlacement = previousNumaPlacement.Clone()

	if replacedTaskOnNode != nil {
		// ConsolidateSharedPodInfoToDifferentGPU never released the replaced record's resources, so only restore the record.
		node.PodInfos[pod_info.PodKey(replacedTaskOnNode.Pod)] = replacedTaskOnNode
	} else if updatedTaskOnSameNode {
		if err := node.AddTask(task); err != nil {
			log.InfraLogger.Errorf("Failed to restore task <%v/%v> on node <%v> in Session <%v>: %v",
				task.Namespace, task.Name, hostname, s.sessionID, err)
		}
	}

	return nil
}

func (s *Statement) Unevict(taskToUnevict *pod_info.PodInfo) error {
	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Unevicting task: %v", taskToUnevict.Name)
	})
	return s.undoEarliestValidOperation(taskToUnevict, evict)
}

func (s *Statement) Unpipeline(taskToUnpipeline *pod_info.PodInfo) error {
	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Unpipelining task: %v", taskToUnpipeline.Name)
	})
	return s.undoEarliestValidOperation(taskToUnpipeline, pipeline)
}

// HasValidPipeline reports whether the statement currently holds an active pipeline operation for task.
func (s *Statement) HasValidPipeline(task *pod_info.PodInfo) bool {
	for _, i := range s.taskOps[task.UID] {
		if s.operations[i].Name() == pipeline && s.operationValid(i) {
			return true
		}
	}
	return false
}

// Reevict re-applies the original eviction for a victim that was unevicted earlier in the statement.
func (s *Statement) Reevict(taskToReevict *pod_info.PodInfo) error {
	indices := s.taskOps[taskToReevict.UID]
	for k := len(indices) - 1; k >= 0; k-- {
		i := indices[k]
		op, ok := s.operations[i].(evictOperation)
		if !ok {
			continue
		}
		if s.operationValid(i) {
			return nil
		}
		return s.Evict(taskToReevict, op.message, op.evictionMetadata)
	}
	return fmt.Errorf("no eviction operation found for task %s/%s", taskToReevict.Namespace, taskToReevict.Name)
}

func (s *Statement) ConvertAllAllocatedToPipelined(jobID common_info.PodGroupID) error {
	for _, op := range s.operations {
		currentTaskInOperations := op.TaskInfo()

		if currentTaskInOperations.Job != jobID {
			continue
		}
		if op.Name() != allocate {
			continue
		}
		allocateOp := op.(allocateOperation)

		nodeName := currentTaskInOperations.NodeName
		// Keep the placement: the task is immediately re-pipelined to the same node,
		// which re-charges it (restore-to-self after the credit).
		err := s.unallocate(currentTaskInOperations, allocateOp.nextNode, currentTaskInOperations.NUMAPlacement, true)
		if err != nil {
			return err
		}

		err = s.Pipeline(currentTaskInOperations, nodeName, false)
		if err != nil {
			return err
		}
	}

	oldOperations := s.operations
	oldToNew := make(map[int]int, len(oldOperations))
	s.clearOperations()
	for oldIdx, op := range oldOperations {
		if op.Name() == allocate && op.TaskInfo().Job == jobID {
			continue
		}
		if undoOp, ok := op.(undoOperation); ok {
			newTarget, found := oldToNew[undoOp.operationIndex]
			if !found {
				continue
			}
			undoOp.operationIndex = newTarget
			undoOp.prevUndoneBy = s.undoneBy[newTarget]
			newIdx := s.appendOperation(undoOp)
			s.undoneBy[newTarget] = newIdx
			oldToNew[oldIdx] = newIdx
			continue
		}
		oldToNew[oldIdx] = s.appendOperation(op)
	}

	return nil
}

func (s *Statement) clearOperations() {
	s.operations = s.operations[:0]
	s.undoneBy = s.undoneBy[:0]
	clear(s.taskOps)
}

func (s *Statement) Discard() {
	if len(s.operations) == 0 {
		// don't even print the info message
		return
	}

	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Discarding operations ...")
	})
	for i := len(s.operations) - 1; i >= 0; i-- {
		_ = s.undoOperation(i)
	}

	s.clearOperations()
}

func (s *Statement) Commit() error {
	if len(s.operations) == 0 {
		// don't even print the info message
		return nil
	}

	var err error
	type evictionEventKey struct {
		podGroup common_info.PodGroupID
		action   string
	}
	committedEvictions := map[evictionEventKey]*podgroup_info.PodGroupInfo{}
	defer func() {
		for key, podGroup := range committedEvictions {
			s.ssn.Cache.RecordPodGroupEvictionEvent(podGroup, key.action)
		}
	}()

	log.InfraLogger.V(4).Infof("Committing operations ...")
	for i, op := range s.operations {
		if !s.operationValid(i) {
			continue
		}

		taskInfo := op.TaskInfo()
		switch op.Name() {
		case evict:
			log.InfraLogger.V(4).Infof("Evicting task: %v/%v", taskInfo.Namespace, taskInfo.Name)
			evictOp := op.(evictOperation)
			if err = s.commitEvict(taskInfo, evictOp); err != nil {
				log.InfraLogger.Errorf("Failed to evict task <%v/%v>, error: <%v>",
					taskInfo.Namespace, taskInfo.Name, err)
			} else {
				key := evictionEventKey{podGroup: taskInfo.Job, action: evictOp.evictionMetadata.Action}
				committedEvictions[key] = s.ssn.ClusterInfo.PodGroupInfos[taskInfo.Job]
			}
		case pipeline:
			log.InfraLogger.V(4).Infof("Pipelining task: %v/%v", taskInfo.Namespace, taskInfo.Name)
			s.commitPipeline(taskInfo, op.(pipelineOperation).message)
		case allocate:
			log.InfraLogger.V(4).Infof("Allocating task: %v/%v", taskInfo.Namespace, taskInfo.Name)
			err = s.commitAllocate(taskInfo)
			if err != nil {
				log.InfraLogger.Errorf("Failed to allocate task. error: %s", err.Error())
				s.clearOperations()
				return err
			}
		}
	}

	s.clearOperations()

	return err
}

// undoEarliestValidOperation will undo the earliest valid operation of the given type
func (s *Statement) undoEarliestValidOperation(taskToUndo *pod_info.PodInfo, opName string) error {
	for _, index := range s.taskOps[taskToUndo.UID] {
		if opName != s.operations[index].Name() {
			continue
		}

		// If the operation was already undone, skip it
		if !s.operationValid(index) {
			continue
		}

		err := s.undoOperation(index)
		if err != nil {
			return err
		}

		return nil
	}

	return fmt.Errorf("no operation of type %s found for task %s/%s", opName, taskToUndo.Namespace, taskToUndo.Name)
}

func (s *Statement) undoOperation(index int) error {
	if !s.operationValid(index) {
		return nil
	}

	op := s.operations[index]

	taskToUndo := op.TaskInfo()
	var err error
	var redoOperation ReverseOperation
	switch op.(type) {
	case evictOperation:
		operation := op.(evictOperation)
		redoOperation = func() error {
			return s.Evict(taskToUndo, operation.message, operation.evictionMetadata)
		}
	case pipelineOperation:
		operation := op.(pipelineOperation)
		redoOperation = func() error {
			taskToUndo.FractionalGpuGroups = cloneFractionalGpuGroups(operation.nextFractionalGpuGroups)
			taskToUndo.NUMAPlacement = operation.nextNumaPlacement.Clone()
			if operation.nextResourceClaimInfo != nil {
				taskToUndo.ResourceClaimInfo = operation.nextResourceClaimInfo.Clone()
			} else {
				taskToUndo.ResourceClaimInfo = nil
			}
			return s.Pipeline(taskToUndo, operation.nextNode, false)
		}
	case allocateOperation:
		redoOperation = func() error {
			return s.Allocate(taskToUndo, op.(allocateOperation).nextNode)
		}
	case undoOperation:
		redoOperation = func() error {
			return s.undoOperation(op.(undoOperation).operationIndex)
		}
	}

	if err = op.Reverse(); err != nil {
		return fmt.Errorf("failed to reverse operation %s: %v", op.Name(), err)
	}

	undoIdx := s.appendOperation(
		undoOperation{
			operationIndex:   index,
			prevUndoneBy:     s.undoneBy[index],
			reverseOperation: redoOperation,
		},
	)
	s.undoneBy[index] = undoIdx

	return err
}

func (s *Statement) cleanupFailedAllocation(task *pod_info.PodInfo, node *node_info.NodeInfo) {
	log.InfraLogger.V(4).Infof("Cleaning up for failed allocation for task: <%v/%v> on node: %v",
		task.Namespace, task.Name, node.Name)

	// Failed allocation: clear the placement so a retry re-evaluates.
	_ = s.unallocate(task, node.Name, pod_info.NUMAPlacement{}, false)
}

func (s *Statement) operationValid(i int) bool {
	valid := true
	for u := s.undoneBy[i]; u >= 0; u = s.undoneBy[u] {
		valid = !valid
	}
	return valid
}

func cloneFractionalGpuGroups(
	fractionalGpuGroups []schedulingv1alpha2.FractionalGpuGroup,
) []schedulingv1alpha2.FractionalGpuGroup {
	if len(fractionalGpuGroups) == 0 {
		return nil
	}
	clone := make([]schedulingv1alpha2.FractionalGpuGroup, len(fractionalGpuGroups))
	copy(clone, fractionalGpuGroups)
	return clone
}
