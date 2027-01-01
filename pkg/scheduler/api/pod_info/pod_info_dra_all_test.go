// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package pod_info

import (
	"fmt"
	"testing"

	"gotest.tools/assert"
	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

const testGPUDeviceClass = "gpu.nvidia.com"

func allModeGPUClaim(name string) *resourceapi.ResourceClaim {
	return &resourceapi.ResourceClaim{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns1"},
		Spec: resourceapi.ResourceClaimSpec{
			Devices: resourceapi.DeviceClaim{
				Requests: []resourceapi.DeviceRequest{{
					Name: "gpus",
					Exactly: &resourceapi.ExactDeviceRequest{
						DeviceClassName: testGPUDeviceClass,
						AllocationMode:  resourceapi.DeviceAllocationModeAll,
					},
				}},
			},
		},
	}
}

func gpuAllocation(request string, devices int) *resourceapi.AllocationResult {
	allocation := &resourceapi.AllocationResult{}
	for i := range devices {
		allocation.Devices.Results = append(allocation.Devices.Results, resourceapi.DeviceRequestAllocationResult{
			Request: request,
			Driver:  testGPUDeviceClass,
			Pool:    "node-a",
			Device:  fmt.Sprintf("gpu-%d", i),
		})
	}
	return allocation
}

func podWithClaim(claimName string) *v1.Pod {
	return &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{UID: types.UID("pod-uid"), Name: "p1", Namespace: "ns1"},
		Spec: v1.PodSpec{
			Containers:     []v1.Container{{}},
			ResourceClaims: []v1.PodResourceClaim{{Name: "gpus", ResourceClaimName: ptr.To(claimName)}},
		},
		Status: v1.PodStatus{Phase: v1.PodPending},
	}
}

func TestNewTaskInfo_DRAAllClaim(t *testing.T) {
	tests := []struct {
		name            string
		claimAllocation *resourceapi.AllocationResult
		bindRequest     *bindrequest_info.BindRequestInfo
		expectedDraGpus int64
	}{
		{
			name:            "unallocated claim is counted as one device",
			expectedDraGpus: 1,
		},
		{
			name:            "allocated claim is counted by its allocated devices",
			claimAllocation: gpuAllocation("gpus", 8),
			expectedDraGpus: 8,
		},
		{
			name: "claim allocated by a bind request is counted by the bind request devices",
			bindRequest: &bindrequest_info.BindRequestInfo{
				Name:      "p1",
				Namespace: "ns1",
				BindRequest: &schedulingv1alpha2.BindRequest{
					Spec: schedulingv1alpha2.BindRequestSpec{
						PodName:      "p1",
						SelectedNode: "node-a",
						ResourceClaimAllocations: []schedulingv1alpha2.ResourceClaimAllocation{
							{Name: "gpus", Allocation: gpuAllocation("gpus", 8)},
						},
					},
				},
			},
			expectedDraGpus: 8,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claim := allModeGPUClaim("all-gpus")
			claim.Status.Allocation = tt.claimAllocation

			pi := NewTaskInfo(podWithClaim(claim.Name), resource_info.NewResourceVectorMap(), TaskInfoOptions{
				BindRequest:  tt.bindRequest,
				DraPodClaims: []*resourceapi.ResourceClaim{claim},
			})

			assert.Equal(t, pi.GpuRequirement.GetDraGpusCount(), tt.expectedDraGpus)
			assert.Equal(t, pi.ResReqVector.Get(resource_info.GPUIndex), float64(tt.expectedDraGpus))
			assert.Assert(t, claim.Status.Allocation == tt.claimAllocation, "the session's claim must not be modified")
		})
	}
}

func TestDraGpusOnNode(t *testing.T) {
	pi := NewTaskInfo(podWithClaim("all-gpus"), resource_info.NewResourceVectorMap(), TaskInfoOptions{
		DraPodClaims: []*resourceapi.ResourceClaim{allModeGPUClaim("all-gpus")},
	})
	requested := map[string]int64{testGPUDeviceClass: 1}
	assert.DeepEqual(t, pi.DraGpusOnNode("node-a"), requested)

	pi.SetDraGpusOnNode("node-a", map[string]int64{testGPUDeviceClass: 8})
	assert.DeepEqual(t, pi.DraGpusOnNode("node-a"), map[string]int64{testGPUDeviceClass: 8})
	assert.DeepEqual(t, pi.DraGpusOnNode("node-b"), requested)
	assert.DeepEqual(t, pi.Clone().DraGpusOnNode("node-a"), map[string]int64{testGPUDeviceClass: 8})

	pi.SetDraGpusOnNode("node-a", nil)
	assert.DeepEqual(t, pi.DraGpusOnNode("node-a"), requested)
}

func TestNewTaskInfo_DRAAllTemplateClaimAllocatedByBindRequest(t *testing.T) {
	claim := allModeGPUClaim("p1-gpus-abcde")
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{UID: types.UID("pod-uid"), Name: "p1", Namespace: "ns1"},
		Spec: v1.PodSpec{
			Containers:     []v1.Container{{}},
			ResourceClaims: []v1.PodResourceClaim{{Name: "gpus", ResourceClaimTemplateName: ptr.To("gpus-template")}},
		},
		Status: v1.PodStatus{
			Phase:                 v1.PodPending,
			ResourceClaimStatuses: []v1.PodResourceClaimStatus{{Name: "gpus", ResourceClaimName: ptr.To(claim.Name)}},
		},
	}
	bindRequest := &bindrequest_info.BindRequestInfo{
		Name:      "p1",
		Namespace: "ns1",
		BindRequest: &schedulingv1alpha2.BindRequest{
			Spec: schedulingv1alpha2.BindRequestSpec{
				PodName:      "p1",
				SelectedNode: "node-a",
				ResourceClaimAllocations: []schedulingv1alpha2.ResourceClaimAllocation{
					{Name: "gpus", Allocation: gpuAllocation("gpus", 8)},
				},
			},
		},
	}

	pi := NewTaskInfo(pod, resource_info.NewResourceVectorMap(), TaskInfoOptions{
		BindRequest:  bindRequest,
		DraPodClaims: []*resourceapi.ResourceClaim{claim},
	})

	assert.Equal(t, pi.GpuRequirement.GetDraGpusCount(), int64(8))
}
