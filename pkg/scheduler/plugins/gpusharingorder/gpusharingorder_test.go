// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package gpusharingorder

import (
	"testing"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/scores"
)

// A node with one shared GPU that has half its memory in use and nothing releasing.
func nodeWithUsedSharedGpu() *node_info.NodeInfo {
	return &node_info.NodeInfo{
		Name:                   "n1",
		MemoryOfEveryGpuOnNode: node_info.DefaultGpuMemory,
		GpuSharingNodeInfo: node_info.GpuSharingNodeInfo{
			ReleasingSharedGPUs:       map[string]bool{},
			UsedSharedGPUsMemory:      map[string]int64{"0": node_info.DefaultGpuMemory / 2},
			ReleasingSharedGPUsMemory: map[string]int64{},
			AllocatedSharedGPUsMemory: map[string]int64{"0": node_info.DefaultGpuMemory / 2},
		},
	}
}

func TestNodeOrderFn(t *testing.T) {
	plugin := &gpuSharingOrderPlugin{}
	node := nodeWithUsedSharedGpu()

	fractionPod := &pod_info.PodInfo{
		ResourceRequestType: pod_info.RequestTypeFraction,
		GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(0.5, 0),
	}
	score, err := plugin.nodeOrderFn(fractionPod, node)
	if err != nil || score != scores.GpuSharing {
		t.Fatalf("fraction pod: expected score %v on a node with a shared GPU it fits, got %v (err %v)", scores.GpuSharing, score, err)
	}

	cpuOnlyPod := &pod_info.PodInfo{
		ResourceRequestType: pod_info.RequestTypeRegular,
		GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(0, 0),
	}
	score, err = plugin.nodeOrderFn(cpuOnlyPod, node)
	if err != nil || score != 0 {
		t.Fatalf("cpu-only pod: expected score 0 on a node with shared GPUs, got %v (err %v)", score, err)
	}

	wholeGpuPod := &pod_info.PodInfo{
		ResourceRequestType: pod_info.RequestTypeRegular,
		GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(1, 0),
	}
	score, err = plugin.nodeOrderFn(wholeGpuPod, node)
	if err != nil || score != 0 {
		t.Fatalf("whole-gpu pod: expected score 0 on a node with shared GPUs, got %v (err %v)", score, err)
	}

	tooLargeFractionPod := &pod_info.PodInfo{
		ResourceRequestType: pod_info.RequestTypeFraction,
		GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(0.75, 0),
	}
	score, err = plugin.nodeOrderFn(tooLargeFractionPod, node)
	if err != nil || score != 0 {
		t.Fatalf("too-large fraction pod: expected score 0 when it does not fit the used GPU group, got %v (err %v)", score, err)
	}

	gpuMemoryPod := &pod_info.PodInfo{
		ResourceRequestType: pod_info.RequestTypeGpuMemory,
		GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(0, node_info.DefaultGpuMemory/2),
	}
	score, err = plugin.nodeOrderFn(gpuMemoryPod, node)
	if err != nil || score != scores.GpuSharing {
		t.Fatalf("gpu-memory pod: expected score %v on a node with a shared GPU it fits, got %v (err %v)", scores.GpuSharing, score, err)
	}

	tooLargeGpuMemoryPod := &pod_info.PodInfo{
		ResourceRequestType: pod_info.RequestTypeGpuMemory,
		GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(0, node_info.DefaultGpuMemory),
	}
	score, err = plugin.nodeOrderFn(tooLargeGpuMemoryPod, node)
	if err != nil || score != 0 {
		t.Fatalf("too-large gpu-memory pod: expected score 0 when it does not fit the used GPU group, got %v (err %v)", score, err)
	}

	emptyNode := &node_info.NodeInfo{
		Name:                   "n2",
		MemoryOfEveryGpuOnNode: node_info.DefaultGpuMemory,
		GpuSharingNodeInfo: node_info.GpuSharingNodeInfo{
			ReleasingSharedGPUs:       map[string]bool{},
			UsedSharedGPUsMemory:      map[string]int64{},
			ReleasingSharedGPUsMemory: map[string]int64{},
			AllocatedSharedGPUsMemory: map[string]int64{},
		},
	}
	score, err = plugin.nodeOrderFn(fractionPod, emptyNode)
	if err != nil || score != 0 {
		t.Fatalf("fraction pod on a node with no used shared GPUs: expected score 0, got %v (err %v)", score, err)
	}
}

func TestNodeOrderFnGpuGroups(t *testing.T) {
	plugin := &gpuSharingOrderPlugin{}
	pod := &pod_info.PodInfo{
		ResourceRequestType: pod_info.RequestTypeFraction,
		GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(0.5, 0),
	}

	node := nodeWithUsedSharedGpu()
	node.UsedSharedGPUsMemory["1"] = node_info.DefaultGpuMemory
	node.AllocatedSharedGPUsMemory["1"] = node_info.DefaultGpuMemory
	score, err := plugin.nodeOrderFn(pod, node)
	if err != nil || score != scores.GpuSharing {
		t.Fatalf("expected score %v when another shared GPU group fits, got %v (err %v)", scores.GpuSharing, score, err)
	}

	releasedNode := nodeWithUsedSharedGpu()
	releasedNode.ReleasingSharedGPUsMemory["0"] = node_info.DefaultGpuMemory / 2
	score, err = plugin.nodeOrderFn(pod, releasedNode)
	if err != nil || score != 0 {
		t.Fatalf("expected score 0 when the used GPU group is fully released, got %v (err %v)", score, err)
	}
}

func TestPluginLifecycle(t *testing.T) {
	plugin := New(framework.PluginArguments{})
	if plugin.Name() != "gpusharingorder" {
		t.Fatalf("expected plugin name %q, got %q", "gpusharingorder", plugin.Name())
	}

	ssn := &framework.Session{}
	plugin.OnSessionOpen(ssn)
	if len(ssn.NodeOrderFns) != 1 {
		t.Fatalf("expected one node order fn registered, got %d", len(ssn.NodeOrderFns))
	}

	ssn.NodeOrderFns[0](&pod_info.PodInfo{}, &node_info.NodeInfo{})
	plugin.OnSessionClose(ssn)
}
