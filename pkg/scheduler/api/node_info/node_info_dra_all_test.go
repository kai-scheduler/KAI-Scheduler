// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package node_info

import (
	"testing"

	"github.com/stretchr/testify/assert"
	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
)

const draGPUDeviceClass = "gpu.nvidia.com"

// podWithUnallocatedAllClaim returns a pod whose only claim is an unallocated "All" GPU request,
// with 8 devices recorded for node-a.
func podWithUnallocatedAllClaim(status pod_status.PodStatus) *pod_info.PodInfo {
	claim := &resourceapi.ResourceClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "all-gpus", Namespace: "ns1"},
		Spec: resourceapi.ResourceClaimSpec{
			Devices: resourceapi.DeviceClaim{
				Requests: []resourceapi.DeviceRequest{{
					Name: "gpus",
					Exactly: &resourceapi.ExactDeviceRequest{
						DeviceClassName: draGPUDeviceClass,
						AllocationMode:  resourceapi.DeviceAllocationModeAll,
					},
				}},
			},
		},
	}
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{UID: "pod-uid", Name: "p1", Namespace: "ns1"},
		Spec: v1.PodSpec{
			Containers:     []v1.Container{{}},
			ResourceClaims: []v1.PodResourceClaim{{Name: "gpus", ResourceClaimName: ptr.To(claim.Name)}},
		},
	}
	task := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap(), pod_info.TaskInfoOptions{
		DraPodClaims: []*resourceapi.ResourceClaim{claim},
	})
	task.Status = status
	task.SetDraGpusOnNode("node-a", map[string]int64{draGPUDeviceClass: 8})
	return task
}

func TestGetRequiredInitQuota_DRAGpusOnNode(t *testing.T) {
	task := podWithUnallocatedAllClaim(pod_status.Pending)

	for node, expectedGPUs := range map[string]float64{"node-a": 8, "node-b": 1} {
		ni := &NodeInfo{Name: node, MemoryOfEveryGpuOnNode: DefaultGpuMemory}
		assert.Equal(t, expectedGPUs, ni.GetRequiredInitQuota(task).Get(resource_info.GPUIndex), "node %s", node)
	}
}

func TestSetAcceptedResources_DRAGpusOnNode(t *testing.T) {
	tests := []struct {
		name         string
		status       pod_status.PodStatus
		node         string
		expectedGPUs float64
	}{
		{name: "allocated in this session on the recorded node", status: pod_status.Allocated, node: "node-a", expectedGPUs: 8},
		{name: "pipelined in this session on the recorded node", status: pod_status.Pipelined, node: "node-a", expectedGPUs: 8},
		{name: "allocated in this session on another node", status: pod_status.Allocated, node: "node-b", expectedGPUs: 1},
		{name: "running: the snapshot count applies", status: pod_status.Running, node: "node-a", expectedGPUs: 1},
		{name: "releasing: the snapshot count applies", status: pod_status.Releasing, node: "node-a", expectedGPUs: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			task := podWithUnallocatedAllClaim(tt.status)
			ni := &NodeInfo{Name: tt.node}

			ni.setAcceptedResources(task)

			assert.Equal(t, int64(tt.expectedGPUs), task.AcceptedGpuRequirement.GetDraGpusCount())
			assert.Equal(t, tt.expectedGPUs, task.AcceptedResourceVector.Get(resource_info.GPUIndex))
		})
	}
}
