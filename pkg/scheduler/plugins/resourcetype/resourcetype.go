// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package resourcetype

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/scores"
)

type resourceType struct{}

func New(_ framework.PluginArguments) framework.Plugin {
	return &resourceType{}
}

func (pp *resourceType) Name() string {
	return "resourcetype"
}

func (pp *resourceType) OnSessionOpen(ssn *framework.Session) {
	ssn.AddSharedNodeOrderFn(pp.nodeOrderFn(), nil)
}

func (pp *resourceType) nodeOrderFn() api.NodeOrderFn {
	return func(task *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
		score := 0.0
		isCPUOnlyTask := task.IsCPUOnlyRequest()
		if isCPUOnlyTask && node.IsCPUOnlyNode() {
			score = scores.ResourceType
		}
		log.InfraLogger.V(7).Do(func() {
			log.InfraLogger.Infof(
				"Task %s requests GPU: %t. On node with %f total allocatable GPU. Score: %f",
				task.Name, !isCPUOnlyTask, node.AllocatableVector.Get(resource_info.GPUIndex), score)
		})
		return score, nil
	}
}

func (pp *resourceType) OnSessionClose(_ *framework.Session) {}
