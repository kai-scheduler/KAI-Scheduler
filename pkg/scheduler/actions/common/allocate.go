// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"fmt"
	"slices"
	"sort"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/gpu_sharing"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
)

func AllocateJob(ssn *framework.Session, stmt *framework.Statement, nodes []*node_info.NodeInfo,
	job *podgroup_info.PodGroupInfo, allocationMode podgroup_info.TaskAllocationMode) bool {
	ssn.PreJobAllocation(job)

	tasksToAllocate := podgroup_info.GetTasksToAllocate(
		job, ssn.SubGroupOrderFn, ssn.TaskOrderForAllocation(allocationMode), allocationMode)
	if len(tasksToAllocate) == 0 {
		return false
	}
	// A resize stand-in's target size is already charged on its node, and start-time checks do not apply.
	if job.IsResizeStandIn() {
		return isResizeStandInAllocatable(nodes, tasksToAllocate)
	}

	result := ssn.IsJobOverQueueCapacityFn(job, tasksToAllocate)
	if !result.IsSchedulable {
		if allocationMode == podgroup_info.RealTaskAllocation {
			job.AddJobFitError(common_info.NewJobFitErrorWithQueueContext(
				job.Name, podgroup_info.DefaultSubGroup, job.Namespace,
				result.Reason, result.Message, result.Details))
		}
		return false
	}
	return allocateSubGroupSet(ssn, stmt, nodes, job, job.RootSubGroupSet, tasksToAllocate, allocationMode)
}

func allocateSubGroupSet(ssn *framework.Session, stmt *framework.Statement, nodes []*node_info.NodeInfo,
	job *podgroup_info.PodGroupInfo, subGroupSet *subgroup_info.SubGroupSet, subtreeTasksToAllocate []*pod_info.PodInfo,
	allocationMode podgroup_info.TaskAllocationMode,
) bool {
	if len(subtreeTasksToAllocate) == 0 {
		return true
	}
	relevantPodSets := subtreePodSetsContainingTasks(subGroupSet, subtreeTasksToAllocate)
	nodeSets, err := ssn.SubsetNodesFn(job, &subGroupSet.SubGroupInfo, relevantPodSets, subtreeTasksToAllocate, nodes)
	if err != nil {
		log.InfraLogger.Errorf(
			"Failed to run SubsetNodes on job <%s/%s>: %v", job.Namespace, job.Name, err)
		return false
	}

	for _, nodeSet := range nodeSets {
		cp := stmt.Checkpoint()
		if allocateMembersOnNodes(ssn, stmt, nodeSet, job, subGroupSet, subtreeTasksToAllocate, allocationMode) {
			return true
		}
		if err := stmt.Rollback(cp); err != nil {
			log.InfraLogger.Errorf("Failed to rollback statement in session %v, err: %v", ssn.ID, err)
		}
	}

	return false
}

// allocateMembersOnNodes allocates the tasks that appear in subtreeTasksToAllocate by traversing the subtree rooted at subGroupSet.
// The tasks in subtreeTasksToAllocate are the required tasks to satisfy the next step of allocation - either part of the min required subgroup or extra tasks from a satisfied subgroup.
// All members that do have tasks must succeed for this function to return true.
func allocateMembersOnNodes(ssn *framework.Session, stmt *framework.Statement, nodes node_info.NodeSet,
	job *podgroup_info.PodGroupInfo, subGroupSet *subgroup_info.SubGroupSet, subtreeTasksToAllocate []*pod_info.PodInfo,
	allocationMode podgroup_info.TaskAllocationMode,
) bool {
	for _, memberGeneric := range orderedMembers(ssn, subGroupSet.GetMembers()) {
		switch member := memberGeneric.(type) {
		case *subgroup_info.PodSet:
			if !allocatePodSet(ssn, stmt, nodes, job, member,
				filterTasksForPodSet(member, subtreeTasksToAllocate), allocationMode) {
				return false
			}
		case *subgroup_info.SubGroupSet:
			if !allocateSubGroupSet(ssn, stmt, nodes, job, member,
				filterTasksForPodSets(member.GetDescendantPodSets(), subtreeTasksToAllocate), allocationMode) {
				return false
			}
		}
	}
	return true
}

// subtreePodSetsContainingTasks returns only the PodSets that are a descendant of the given SubGroupSet and that have at least one task in the list.
func subtreePodSetsContainingTasks(subGroupSet *subgroup_info.SubGroupSet, tasks []*pod_info.PodInfo) map[string]*subgroup_info.PodSet {
	allPodSets := subGroupSet.GetDescendantPodSets()
	result := make(map[string]*subgroup_info.PodSet)
	for _, task := range tasks {
		name := task.SubGroupName
		if len(name) == 0 {
			name = podgroup_info.DefaultSubGroup
		}
		if ps, ok := allPodSets[name]; ok {
			result[name] = ps
		}
	}
	return result
}

func allocatePodSet(ssn *framework.Session, stmt *framework.Statement, nodes node_info.NodeSet,
	job *podgroup_info.PodGroupInfo, podSet *subgroup_info.PodSet, podsetTasksToAllocate []*pod_info.PodInfo,
	allocationMode podgroup_info.TaskAllocationMode,
) bool {
	if len(podsetTasksToAllocate) == 0 {
		return true
	}
	podSets := map[string]*subgroup_info.PodSet{
		podSet.GetName(): podSet,
	}
	nodeSets, err := ssn.SubsetNodesFn(job, &podSet.SubGroupInfo, podSets, podsetTasksToAllocate, nodes)
	if err != nil {
		log.InfraLogger.Errorf(
			"Failed to run SubsetNodes on job <%s/%s>: %v", job.Namespace, job.Name, err)
		return false
	}

	for _, nodeSet := range nodeSets {
		cp := stmt.Checkpoint()
		if allocateTasksOnNodeSet(ssn, stmt, nodeSet, job, podsetTasksToAllocate, allocationMode) {
			return true
		}
		if err := stmt.Rollback(cp); err != nil {
			log.InfraLogger.Errorf("Failed to rollback statement in session %v, err: %v", ssn.ID, err)
		}
	}
	return false
}

func allocateTasksOnNodeSet(ssn *framework.Session, stmt *framework.Statement, nodes node_info.NodeSet,
	job *podgroup_info.PodGroupInfo, tasksToAllocate []*pod_info.PodInfo, allocationMode podgroup_info.TaskAllocationMode) bool {
	for index, task := range tasksToAllocate {
		success := allocateTask(ssn, stmt, nodes, task, allocationMode)
		if !success {
			handleFailedTaskAllocation(job, task, index)
			return false
		}
	}
	return true
}

func allocateTask(ssn *framework.Session, stmt *framework.Statement, nodes []*node_info.NodeInfo,
	task *pod_info.PodInfo, allocationMode podgroup_info.TaskAllocationMode) (success bool) {
	job := ssn.ClusterInfo.PodGroupInfos[task.Job]
	if job == nil {
		log.InfraLogger.Errorf("Failed to find job <%s> in session <%s>", task.Job, ssn.ID)
		return false
	}
	err := ssn.PrePredicateFn(task, job)
	if err != nil {
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof("pre-predicates failed on task %s/%s. Error: %v",
				task.Namespace, task.Name, err)
		})

		fitErrors := common_info.NewFitErrors()
		fitErrors.SetError(err.Error())
		job.AddTaskFitErrors(task, fitErrors)
		return false
	}

	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Looking for best node for task - Task: <%s/%s>, init requested: <%v>.",
			task.Namespace, task.Name, task.ResReqVector)
	})

	isSimulation := allocationMode != podgroup_info.RealTaskAllocation
	if allocationMode == podgroup_info.VictimReallocationPreferOriginalNode &&
		returnVictimToOwnNode(ssn, stmt, nodes, task, isSimulation) {
		return true
	}

	orderedNodes := ssn.OrderedNodesByTask(nodes, task)
	for _, node := range orderedNodes {
		fits, mustPipeline := ssn.FittingNode(task, node, isSimulation)
		if !fits {
			continue
		}
		success = allocateTaskToNode(ssn, stmt, task, node, isSimulation, mustPipeline)
		if success {
			break
		}

		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof("Failed to allocate or pipeline task: <%v/%v> to node: %v",
				task.Namespace, task.Name, node.Name)
		})
	}

	if success {
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof("Allocation succeeded for task: <%v/%v>", task.Namespace, task.Name)
		})
	} else {
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof("Failed statement allocate for task: <%v/%v>", task.Namespace, task.Name)
		})
	}

	return success
}

// returnVictimToOwnNode places a virtually evicted task back on the node it runs on, if it still fits there.
// Any other node means a real eviction.
func returnVictimToOwnNode(ssn *framework.Session, stmt *framework.Statement, nodes []*node_info.NodeInfo,
	task *pod_info.PodInfo, isSimulation bool) bool {
	if task.Status != pod_status.Releasing || !task.IsVirtualStatus {
		return false
	}
	node := ssn.ClusterInfo.Nodes[task.NodeName]
	if node == nil || !slices.Contains(nodes, node) {
		return false
	}
	fits, mustPipeline := ssn.FittingNode(task, node, isSimulation)
	return fits && allocateTaskToNode(ssn, stmt, task, node, isSimulation, mustPipeline)
}

func allocateTaskToNode(ssn *framework.Session, stmt *framework.Statement, task *pod_info.PodInfo, node *node_info.NodeInfo,
	isSimulation, mustPipeline bool) bool {
	if !mustPipeline {
		return placeTaskOnNode(ssn, stmt, task, node, isSimulation, mustPipeline)
	}
	// The fit may rely on what the terminating pods release (NUMA zones, DRA devices), so place the
	// task in the same view the fit was checked in.
	var success bool
	ssn.WithoutTerminatingPods(task, node, func() {
		success = placeTaskOnNode(ssn, stmt, task, node, isSimulation, mustPipeline)
	})
	return success
}

func placeTaskOnNode(ssn *framework.Session, stmt *framework.Statement, task *pod_info.PodInfo, node *node_info.NodeInfo,
	isSimulation, mustPipeline bool) bool {
	placement, err := ssn.GetNumaPlacement(task, node)
	if err != nil {
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof("Failed to solve NUMA placement for task <%s/%s> on node %s: %v", task.Namespace, task.Name, node.Name, err)
		})
		return false
	}
	task.NUMAPlacement = placement

	if task.IsFractionRequest() || task.IsGpuMemoryRequest() {
		return gpu_sharing.AllocateFractionalGPUTaskToNode(ssn, stmt, task, node, isSimulation, mustPipeline)
	}

	if canBind := !isSimulation && !mustPipeline && node.IsTaskAllocatable(task); canBind {
		return bindTaskToNode(ssn, stmt, task, node)
	}
	return pipelineTaskToNode(ssn, stmt, task, node, isSimulation)
}

func bindTaskToNode(ssn *framework.Session, stmt *framework.Statement, task *pod_info.PodInfo, node *node_info.NodeInfo) bool {
	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Binding Task <%v/%v> to node <%v>, requires resources: %v",
			task.Namespace, task.Name, node.Name, task.ResReqVector)
	})

	if err := stmt.Allocate(task, node.Name); err != nil {
		log.InfraLogger.Errorf("Failed to bind Task %v on %v in Session %v, err: %v", task.UID, node.Name, ssn.ID, err)
		return false
	}
	return true
}

func pipelineTaskToNode(ssn *framework.Session, stmt *framework.Statement, task *pod_info.PodInfo, node *node_info.NodeInfo, canUndoEviction bool) bool {
	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Pipelining Task <%v/%v> to node <%v>, requires resources: %v",
			task.Namespace, task.Name, node.Name, task.ResReqVector)
	})

	if err := stmt.Pipeline(task, node.Name, canUndoEviction); err != nil {
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof("Failed to pipeline Task %v on %v in Session %v", task.UID, node.Name, ssn.ID)
		})
		return false
	}
	return true
}

func handleFailedTaskAllocation(job *podgroup_info.PodGroupInfo, unschedulableTask *pod_info.PodInfo, numSchedulableTasks int) {
	allocationError, found := job.TasksFitErrors[unschedulableTask.UID]

	if !found {
		allocationError = common_info.NewFitErrors()
		allocationError.SetError(common_info.DefaultPodError)
	}

	gangScheduling := isGangScheduling(job)
	taskSubGroupName := podgroup_info.DefaultSubGroup
	if len(unschedulableTask.SubGroupName) != 0 {
		taskSubGroupName = unschedulableTask.SubGroupName
	}
	taskSubGroup := job.GetAllPodSets()[taskSubGroupName]

	if !gangScheduling || taskSubGroup.GetNumActiveUsedTasks() >= int(taskSubGroup.GetMinAvailable()) {
		job.AddSimpleJobFitError(
			podgroup_info.PodSchedulingErrors,
			fmt.Sprintf("Resources were not found for pod %s/%s due to: %s",
				unschedulableTask.Namespace, unschedulableTask.Name, allocationError.Error()))
		return
	}

	if len(job.GetAllPodSets()) == 1 && taskSubGroup.GetName() == podgroup_info.DefaultSubGroup {
		job.AddSimpleJobFitError(
			podgroup_info.PodSchedulingErrors,
			fmt.Sprintf("Resources were found for %d pods while %d are required for gang scheduling. "+
				"Additional pods cannot be scheduled due to: %s",
				numSchedulableTasks, taskSubGroup.GetMinAvailable(), allocationError.Error()))
		return
	}
	job.AddSimpleJobFitError(
		podgroup_info.PodSchedulingErrors,
		fmt.Sprintf("Resources were found for %d pods from all sub-groups while sub-group %s requires %d pods for gang scheduling. "+
			"Additional pods cannot be scheduled in this sub-group due to: %s",
			numSchedulableTasks, taskSubGroup.GetName(), taskSubGroup.GetMinAvailable(), allocationError.Error()))
}

func isGangScheduling(job *podgroup_info.PodGroupInfo) bool {
	for _, subGroup := range job.GetAllPodSets() {
		if subGroup.GetMinAvailable() > 1 {
			return true
		}
	}
	return false
}

func filterTasksForPodSet(podSet *subgroup_info.PodSet, tasks []*pod_info.PodInfo) []*pod_info.PodInfo {
	return filterTasksForPodSets(map[string]*subgroup_info.PodSet{podSet.GetName(): podSet}, tasks)
}

func filterTasksForPodSets(podSets map[string]*subgroup_info.PodSet, tasks []*pod_info.PodInfo) []*pod_info.PodInfo {
	var result []*pod_info.PodInfo
	for _, task := range tasks {
		subGroupName := task.SubGroupName
		if len(subGroupName) == 0 {
			subGroupName = podgroup_info.DefaultSubGroup
		}
		if _, found := podSets[subGroupName]; found {
			result = append(result, task)
		}
	}
	return result
}

func orderedMembers(ssn *framework.Session, subGroupMembers []subgroup_info.SubGroupMember) []subgroup_info.SubGroupMember {
	sort.SliceStable(subGroupMembers, func(i, j int) bool {
		return ssn.SubGroupOrderFn(subGroupMembers[i], subGroupMembers[j])
	})
	return subGroupMembers
}

func isResizeStandInAllocatable(nodes []*node_info.NodeInfo, tasks []*pod_info.PodInfo) bool {
	for _, task := range tasks {
		if !slices.ContainsFunc(nodes, func(node *node_info.NodeInfo) bool {
			return node.IsInPlaceResizeAllocatable(task)
		}) {
			return false
		}
	}
	return true
}
