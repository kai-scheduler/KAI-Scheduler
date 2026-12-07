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
	ssn        *Session
	sessionID  string
	actionName string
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

	s.operations = s.operations[:cp]
	return nil
}

func (s *Statement) Evict(reclaimeeTask *pod_info.PodInfo, message string,
	evictionMetadata eviction_info.EvictionMetadata) error {
	return s.evict(reclaimeeTask, message, evictionMetadata, false)
}

func (s *Statement) evict(reclaimeeTask *pod_info.PodInfo, message string,
	evictionMetadata eviction_info.EvictionMetadata, simulateTermination bool) error {
	job, node, err := s.validateEviction(reclaimeeTask, simulateTermination)
	if err != nil {
		return err
	}
	s.ssn.CapturePlacementBaseline(reclaimeeTask)
	previous := captureTaskState(reclaimeeTask)
	if err := s.applyEviction(reclaimeeTask, job, node, previous); err != nil {
		return err
	}
	s.notifyDeallocated(reclaimeeTask)
	s.recordEviction(reclaimeeTask, node, previous, message, evictionMetadata)
	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Statement evicted task: <%v/%v> from node: <%v>",
			reclaimeeTask.Namespace, reclaimeeTask.Name, node.Name)
	})
	return nil
}

func (s *Statement) validateEviction(task *pod_info.PodInfo, simulateTermination bool) (*podgroup_info.PodGroupInfo, *node_info.NodeInfo, error) {
	s.ssn.initActionJournal()
	if s.ssn.actionJournal.closed || (!pod_status.IsActiveAllocatedStatus(task.Status) && !(simulateTermination && isTerminating(task))) {
		return nil, nil, fmt.Errorf("cannot evict task %s in status %s", task.Name, task.Status)
	}
	if task.Status == pod_status.Pipelined && !s.ssn.isCancellable(task) {
		accepted := s.ssn.actionJournal.effects[task.UID]
		if accepted != nil && accepted.kind == evict {
			return nil, nil, fmt.Errorf("Pod %s already has an eviction", task.Name)
		}
		if _, found := s.findValidOperation(task.UID, evict); found {
			return nil, nil, fmt.Errorf("Pod %s already has an eviction", task.Name)
		}
	}
	job, jobFound := s.ssn.ClusterInfo.PodGroupInfos[task.Job]
	if !jobFound {
		log.InfraLogger.Errorf("Failed to find Job <%s> in session <%s>",
			task.Job, s.sessionID)
		return nil, nil, fmt.Errorf("failed to find job <%s> in session", task.Job)
	}

	node, nodeFound := s.ssn.ClusterInfo.Nodes[task.NodeName]
	if !nodeFound {
		log.InfraLogger.Errorf("Failed to find node: %v", task.NodeName)
		return nil, nil, fmt.Errorf("node doesn't exist in sesssion: <%s>", task.NodeName)
	}
	return job, node, nil
}

func (s *Statement) applyEviction(task *pod_info.PodInfo, job *podgroup_info.PodGroupInfo,
	node *node_info.NodeInfo, previous *taskState) error {
	if err := job.UpdateTaskStatus(task, pod_status.Releasing); err != nil {
		log.InfraLogger.Errorf("Failed to update task <%v/%v> status to %v in Session <%v>: %v",
			task.Namespace, task.Name, pod_status.Releasing, s.sessionID, err)
		return fmt.Errorf("failed to update task status for <%v/%v>", task.Namespace, task.Name)
	}
	// Mark the eviction as this session's before re-indexing, so the node leaves the victim
	// out of its inter-pod affinity index (see node_info.excludedFromPodAffinity).
	task.IsVirtualStatus = true
	var updateErr error
	if s.ssn.isCancellable(task) {
		updateErr = node.RemoveTask(task)
	} else {
		updateErr = node.UpdateTask(task)
	}
	if err := updateErr; err != nil {
		_ = job.UpdateTaskStatus(task, previous.status)
		task.IsVirtualStatus = previous.isVirtualStatus
		log.InfraLogger.Errorf("Failed to update task <%v/%v> status to %v in Session <%v>: %v",
			task.Namespace, task.Name, pod_status.Releasing, s.sessionID, err)
		return fmt.Errorf("failed to update task <%v/%v>", task.Namespace, task.Name)
	}
	return nil
}

func (s *Statement) recordEviction(task *pod_info.PodInfo, node *node_info.NodeInfo,
	previous *taskState, message string, metadata eviction_info.EvictionMetadata) {
	s.operations = append(s.operations, evictOperation{
		previousState:    previous,
		taskInfo:         task,
		message:          message,
		evictionMetadata: metadata,
		reverseOperation: func() error {
			return s.unevict(task, node, previous)
		},
	})
}

func (s *Statement) unevict(reclaimee *pod_info.PodInfo, node *node_info.NodeInfo, previous *taskState) error {
	// Update status in session
	job, found := s.ssn.ClusterInfo.PodGroupInfos[reclaimee.Job]
	if found {
		if err := job.UpdateTaskStatus(reclaimee, previous.status); err != nil {
			log.InfraLogger.Errorf("Failed to update task <%v/%v> status to %v in Session <%v>: %v",
				reclaimee.Namespace, reclaimee.Name, pod_status.Releasing, s.sessionID, err)
		}
	} else {
		log.InfraLogger.Errorf("Failed to find Job <%s> in Session <%s> index when binding.",
			reclaimee.Job, s.sessionID)
	}
	reclaimee.FractionalGpuGroups = cloneFractionalGpuGroups(previous.fractionalGpuGroups)
	reclaimee.NUMAPlacement = previous.numaPlacement.Clone()
	reclaimee.IsVirtualStatus = previous.isVirtualStatus
	reclaimee.ResourceClaimInfo = previous.resourceClaimInfo.Clone()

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

	s.notifyAllocated(reclaimee)

	return nil
}

func (s *Statement) Pipeline(task *pod_info.PodInfo, hostname string, canUndoEviction bool) error {
	if err := s.validatePlacement(task, hostname, true); err != nil {
		return err
	}
	s.ssn.CapturePlacementBaseline(task)
	if canUndoEviction && s.ssn.restoresOriginalPlacement(task, hostname) {
		return s.Unevict(task)
	}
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
	if foundOnNode && canUndoEviction && s.ssn.isCancellable(task) && !gpuPlacementChanged && !numaPlacementChanged {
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
		if err := node.UpdateTask(task); err != nil {
			_ = job.UpdateTaskStatus(task, previousStatus)
			task.NodeName = previousNode
			log.InfraLogger.Errorf("Failed to update task <%v/%v> to node <%v> in Session <%v>: %v",
				task.Namespace, task.Name, hostname, s.sessionID, err)
			return err
		}
	} else if err := node.AddTask(task); err != nil {
		_ = job.UpdateTaskStatus(task, previousStatus)
		task.NodeName = previousNode
		log.InfraLogger.Errorf("Failed to pipeline task <%v/%v> to node <%v> in Session <%v>: %v",
			task.Namespace, task.Name, hostname, s.sessionID, err)
		return err
	}

	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("After pipelined Task <%v/%v> to Node <%v>: idle <%v>, used <%v>, releasing <%v>",
			task.Namespace, task.Name, node.Name, node.IdleVector, node.UsedVector, node.ReleasingVector)
	})

	s.notifyAllocated(task)

	s.operations = append(s.operations, pipelineOperation{
		taskInfo:                    task,
		previousStatus:              previousStatus,
		previousNode:                previousNode,
		previousFractionalGpuGroups: previousFractionalGpuGroups,
		previousNumaPlacement:       previousNumaPlacement,
		previousResourceClaimInfo:   previousResourceClaimInfo,
		nextNode:                    hostname,
		message:                     fmt.Sprintf("Pod %s/%s was pipelined to node %s", task.Namespace, task.Name, node.Name),
		reverseOperation: func() error {
			return s.unpipeline(
				task, previousNode, previousStatus, previousFractionalGpuGroups,
				previousNumaPlacement, previousResourceClaimInfo, previousIsVirtualStatus, replacedTaskOnNode)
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
	if err := s.validatePlacement(task, hostname, false); err != nil {
		return err
	}
	s.ssn.CapturePlacementBaseline(task)
	node := s.ssn.ClusterInfo.Nodes[hostname]
	previousStatus, previousNodeName := task.Status, task.NodeName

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
			_ = job.UpdateTaskStatus(task, previousStatus)
			task.NodeName = previousNodeName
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
	s.notifyAllocated(task)

	// Update status in session
	previousIsVirtualStatus := task.IsVirtualStatus
	s.operations = append(s.operations,
		allocateOperation{
			taskInfo: task.Clone(),
			nextNode: node.Name,
			reverseOperation: func() error {
				if err := s.unallocate(task, node.Name, previousNumaPlacement, previousIsVirtualStatus); err != nil {
					return err
				}
				if previousStatus == pod_status.Releasing {
					task.NodeName = previousNodeName
					return job.UpdateTaskStatus(task, previousStatus)
				}
				return nil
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

	s.notifyDeallocated(task)

	task.NodeName = ""
	task.NUMAPlacement = previousNumaPlacement.Clone()
	return nil
}

func (s *Statement) unpipeline(
	task *pod_info.PodInfo, previousNode string, previousStatus pod_status.PodStatus,
	previousFractionalGpuGroups []schedulingv1alpha2.FractionalGpuGroup,
	previousNumaPlacement pod_info.NUMAPlacement,
	previousResourceClaimInfo bindrequest_info.ResourceClaimInfo,
	previousIsVirtualStatus bool, replacedTaskOnNode *pod_info.PodInfo) error {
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

	if node, found := s.ssn.ClusterInfo.Nodes[hostname]; found {
		if err := node.RemoveTask(task); err != nil {
			log.InfraLogger.Errorf("Failed to unpipeline task <%v/%v> from node <%v> in Session <%v>: %v",
				task.Namespace, task.Name, hostname, s.sessionID, err)
		}
		if replacedTaskOnNode != nil {
			// ConsolidateSharedPodInfoToDifferentGPU never released the replaced record's resources, so only restore the record.
			node.PodInfos[pod_info.PodKey(replacedTaskOnNode.Pod)] = replacedTaskOnNode
		}
	} else {
		log.InfraLogger.Errorf("Failed to find Node <%s> in Session <%s> index when binding.",
			hostname, s.sessionID)
		return fmt.Errorf("node doesnt exist on cluster")
	}

	s.notifyDeallocated(task)

	task.NodeName = previousNode
	task.NUMAPlacement = previousNumaPlacement.Clone()

	return nil
}

func (s *Statement) Unevict(taskToUnevict *pod_info.PodInfo) error {
	s.ssn.initActionJournal()
	if s.ssn.actionJournal.closed {
		return fmt.Errorf("session action journal is closed")
	}
	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Unevicting task: %v", taskToUnevict.Name)
	})
	if index, found := s.findValidOperation(taskToUnevict.UID, evict); found {
		return s.undoOperation(index)
	}
	action := s.ssn.actionJournal.effects[taskToUnevict.UID]
	if action == nil || action.kind != evict || taskToUnevict.Status != pod_status.Releasing {
		return fmt.Errorf("no accepted eviction for %s", taskToUnevict.Name)
	}
	previous := action.previousState
	if err := s.validatePlacement(taskToUnevict, previous.nodeName, true); err != nil {
		return err
	}
	if initial := s.ssn.actionJournal.initial[taskToUnevict.UID]; initial != nil && initial.status != pod_status.Pending && !s.ssn.restoresOriginalPlacement(taskToUnevict, previous.nodeName) {
		return fmt.Errorf("cannot restore changed placement of %s", taskToUnevict.Name)
	}
	if err := s.unevict(taskToUnevict, s.ssn.ClusterInfo.Nodes[previous.nodeName], previous); err != nil {
		return err
	}
	s.operations = append(s.operations, restoreOperation{task: taskToUnevict, effect: action.previous,
		reverseOperation: func() error {
			before := len(s.operations)
			err := s.Evict(taskToUnevict, action.message, action.metadata)
			s.operations = s.operations[:before]
			return err
		}})
	return nil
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

	var newOperations []Operation
	for _, op := range s.operations {
		if !(op.TaskInfo().Job == jobID && op.Name() == allocate) {
			newOperations = append(newOperations, op)
		}
	}
	s.operations = newOperations

	return nil
}

func (s *Statement) clearOperations() {
	s.operations = []Operation{}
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

// CommitAllocation records an Allocate statement that may start the job.
func (s *Statement) CommitAllocation(job *podgroup_info.PodGroupInfo, startsJob bool) error {
	if err := s.Commit(); err != nil {
		return err
	}
	if startsJob {
		s.ssn.actionJournal.startBatches[s.ssn.actionJournal.nextBatch] = job.UID
	}
	return nil
}

func (s *Statement) Commit() error {
	s.ssn.initActionJournal()
	if s.ssn.actionJournal.closed {
		return fmt.Errorf("session action journal is closed")
	}
	s.ssn.actionJournal.nextBatch++
	batch := s.ssn.actionJournal.nextBatch
	for i, op := range s.operations {
		if !s.operationValid(i) {
			continue
		}
		s.ssn.acceptAction(op, s.actionName, batch)
	}
	s.clearOperations()
	return nil
}

func (s *Statement) undoOperation(index int) error {
	if !s.operationValid(index) {
		return nil
	}

	op := s.operations[index]

	taskToUndo := op.TaskInfo()
	if job := s.ssn.ClusterInfo.PodGroupInfos[taskToUndo.Job]; job != nil {
		if current := job.GetAllPodsMap()[taskToUndo.UID]; current != nil {
			taskToUndo = current
		}
	}
	var err error
	var redoOperation ReverseOperation
	switch op.(type) {
	case evictOperation:
		operation := op.(evictOperation)
		redoOperation = func() error {
			return s.evict(taskToUndo, operation.message, operation.evictionMetadata, operation.previousState.status == pod_status.Releasing)
		}
	case pipelineOperation:
		operation := op.(pipelineOperation)
		redoOperation = func() error {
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
	case restoreOperation:
		redoOperation = func() error { return s.Unevict(taskToUndo) }
	}

	if err = op.Reverse(); err != nil {
		return fmt.Errorf("failed to reverse operation %s: %v", op.Name(), err)
	}

	s.operations = append(s.operations,
		undoOperation{
			operationIndex:   index,
			reverseOperation: redoOperation,
		},
	)

	return err
}

func (s *Statement) operationValid(i int) bool {
	for undoIndex, operation := range s.operations {
		if operation.Name() != undo {
			continue
		}
		if operation.(undoOperation).operationIndex == i {
			return !s.operationValid(undoIndex)
		}
	}
	return true
}

func (s *Statement) findValidOperation(uid common_info.PodID, kind string) (int, bool) {
	for index, operation := range s.operations {
		if operation.Name() == kind && operation.TaskInfo().UID == uid && s.operationValid(index) {
			return index, true
		}
	}
	return 0, false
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
