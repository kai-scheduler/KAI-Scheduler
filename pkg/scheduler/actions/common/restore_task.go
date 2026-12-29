// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/gpu_sharing"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
)

// PlaceTaskOnRecordedDevices places the task on the node, on the GPU groups and DRA devices already recorded on it. It
// binds the task if its room is free now, and pipelines it if the room is free once the terminating pods leave.
func PlaceTaskOnRecordedDevices(ssn *framework.Session, stmt *framework.Statement, job *podgroup_info.PodGroupInfo,
	task *pod_info.PodInfo, node *node_info.NodeInfo) bool {
	if err := ssn.PrePredicateFn(task, job); err != nil {
		log.InfraLogger.V(4).Infof("Pre-predicates failed for the saved placement of task <%s/%s>: %v",
			task.Namespace, task.Name, err)
		return false
	}
	fits, mustPipeline := ssn.FittingNode(task, node, false)
	if !fits {
		return false
	}
	if !mustPipeline && ssn.RecordedDevicesFit(task, job, node) == nil {
		return placeOnRecordedDevices(ssn, stmt, task, node, false)
	}

	success := false
	ssn.WithoutTerminatingPods(task, node, func() {
		if err := ssn.RecordedDevicesFit(task, job, node); err != nil {
			log.InfraLogger.V(4).Infof("The saved devices of task <%s/%s> on node <%s> do not fit: %v",
				task.Namespace, task.Name, node.Name, err)
			return
		}
		success = placeOnRecordedDevices(ssn, stmt, task, node, true)
	})
	return success
}

// PlaceTaskOnNode places the task on the node and picks its devices, like an ordinary allocation.
func PlaceTaskOnNode(ssn *framework.Session, stmt *framework.Statement, task *pod_info.PodInfo, node *node_info.NodeInfo) bool {
	return allocateTask(ssn, stmt, []*node_info.NodeInfo{node}, task, false)
}

func placeOnRecordedDevices(ssn *framework.Session, stmt *framework.Statement, task *pod_info.PodInfo,
	node *node_info.NodeInfo, mustPipeline bool) bool {
	if len(task.FractionalGpuGroups) == 0 {
		return placeTaskOnNode(ssn, stmt, task, node, false, mustPipeline)
	}
	placement, err := ssn.GetNumaPlacement(task, node)
	if err != nil {
		return false
	}
	task.NUMAPlacement = placement
	return gpu_sharing.AllocateRecordedGPUGroups(ssn, stmt, task, node, mustPipeline)
}
