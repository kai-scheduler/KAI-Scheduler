// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

// PlaceTaskOnNode places the task on the node like an ordinary allocation: it picks the devices, binds the task if its
// room is free now, and pipelines it if the room is free once the terminating pods leave.
func PlaceTaskOnNode(ssn *framework.Session, stmt *framework.Statement, task *pod_info.PodInfo, node *node_info.NodeInfo) bool {
	return allocateTask(ssn, stmt, []*node_info.NodeInfo{node}, task, false)
}
