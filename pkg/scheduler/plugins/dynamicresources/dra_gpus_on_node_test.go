// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package dynamicresources

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
)

const gpuDeviceClass = "gpu.nvidia.com"

func gpuClaim(mode resourceapi.DeviceAllocationMode, count int64) *resourceapi.ResourceClaim {
	return &resourceapi.ResourceClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "gpus", Namespace: "ns1"},
		Spec: resourceapi.ResourceClaimSpec{
			Devices: resourceapi.DeviceClaim{
				Requests: []resourceapi.DeviceRequest{{
					Name: "gpus",
					Exactly: &resourceapi.ExactDeviceRequest{
						DeviceClassName: gpuDeviceClass,
						AllocationMode:  mode,
						Count:           count,
					},
				}},
			},
		},
	}
}

func allocated(claim *resourceapi.ResourceClaim, devices int) *resourceapi.ResourceClaim {
	allocatedClaim := claim.DeepCopy()
	allocatedClaim.Status.Allocation = &resourceapi.AllocationResult{}
	for i := range devices {
		allocatedClaim.Status.Allocation.Devices.Results = append(allocatedClaim.Status.Allocation.Devices.Results,
			resourceapi.DeviceRequestAllocationResult{
				Request: "gpus", Driver: gpuDeviceClass, Pool: "node-a", Device: fmt.Sprintf("gpu-%d", i),
			})
	}
	return allocatedClaim
}

// podWithClaim builds the pod as the session snapshot does, from its claim as it was then.
func podWithClaim(snapshotClaim *resourceapi.ResourceClaim) *pod_info.PodInfo {
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{UID: "pod-uid", Name: "p1", Namespace: "ns1"},
		Spec: v1.PodSpec{
			Containers:     []v1.Container{{}},
			ResourceClaims: []v1.PodResourceClaim{{Name: "gpus", ResourceClaimName: ptr.To(snapshotClaim.Name)}},
		},
	}
	return pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap(), pod_info.TaskInfoOptions{
		DraPodClaims: []*resourceapi.ResourceClaim{snapshotClaim},
	})
}

func TestCheckDraGpusOnNode(t *testing.T) {
	allClaim := gpuClaim(resourceapi.DeviceAllocationModeAll, 0)
	exactClaim := gpuClaim(resourceapi.DeviceAllocationModeExactCount, 2)

	tests := []struct {
		name          string
		snapshotClaim *resourceapi.ResourceClaim
		claimOnNode   *resourceapi.ResourceClaim
		previousCount map[string]int64 // recorded by an earlier check on the node
		overCapacity  bool
		expectErr     bool
		expectChecked bool
		expectOnNode  map[string]int64
	}{
		{
			name:          "ExactCount claim gets what it requests: nothing recorded or checked",
			snapshotClaim: exactClaim,
			claimOnNode:   allocated(exactClaim, 2),
			expectOnNode:  map[string]int64{gpuDeviceClass: 2},
		},
		{
			name:          "unallocated All claim: its devices on the node are recorded and checked",
			snapshotClaim: allClaim,
			claimOnNode:   allocated(allClaim, 8),
			expectChecked: true,
			expectOnNode:  map[string]int64{gpuDeviceClass: 8},
		},
		{
			name:          "unallocated All claim over the queue capacity does not fit",
			snapshotClaim: allClaim,
			claimOnNode:   allocated(allClaim, 8),
			overCapacity:  true,
			expectErr:     true,
			expectChecked: true,
			expectOnNode:  map[string]int64{gpuDeviceClass: 8},
		},
		{
			name:          "All claim allocated at the snapshot and re-placed on its node: already counted, nothing recorded",
			snapshotClaim: allocated(allClaim, 8),
			claimOnNode:   allocated(allClaim, 8),
			expectOnNode:  map[string]int64{gpuDeviceClass: 8},
		},
		{
			name:          "a count recorded earlier is cleared once it matches the request",
			snapshotClaim: allClaim,
			claimOnNode:   allocated(allClaim, 1),
			previousCount: map[string]int64{gpuDeviceClass: 8},
			expectOnNode:  map[string]int64{gpuDeviceClass: 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkedGPUs := -1.0
			drap := &draPlugin{
				isTaskAllocationOnNodeOverCapacity: func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo,
					node *node_info.NodeInfo) *api.SchedulableResult {
					checkedGPUs = node.GetRequiredInitQuota(task).Get(resource_info.GPUIndex)
					return &api.SchedulableResult{IsSchedulable: !tt.overCapacity, Message: "queue limit"}
				},
			}
			task := podWithClaim(tt.snapshotClaim)
			node := &node_info.NodeInfo{Name: "node-a", MemoryOfEveryGpuOnNode: node_info.DefaultGpuMemory}
			if tt.previousCount != nil {
				task.SetDraGpusOnNode(node.Name, tt.previousCount)
			}
			requestedGPUs := task.ResReqVector.Get(resource_info.GPUIndex)

			err := drap.checkDraGpusOnNode(task, &podgroup_info.PodGroupInfo{}, node,
				[]*resourceapi.ResourceClaim{tt.claimOnNode})

			assert.Equal(t, tt.expectErr, err != nil, "error: %v", err)
			if tt.expectChecked {
				assert.Equal(t, float64(tt.expectOnNode[gpuDeviceClass]), checkedGPUs,
					"the capacity check sees the devices the pod gets on the node")
			} else {
				assert.Equal(t, -1.0, checkedGPUs, "no capacity check expected")
			}
			assert.Equal(t, tt.expectOnNode, task.DraGpusOnNode(node.Name))
			assert.Equal(t, requestedGPUs, task.ResReqVector.Get(resource_info.GPUIndex), "the pod request is unchanged")
		})
	}
}
