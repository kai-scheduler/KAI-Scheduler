// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"testing"

	"github.com/stretchr/testify/assert"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func TestCaptureTaskStateCopiesMutablePlacement(t *testing.T) {
	task := &pod_info.PodInfo{
		Status:              pod_status.Running,
		NodeName:            "node0",
		FractionalGpuGroups: []schedulingv1alpha2.FractionalGpuGroup{{ID: "gpu0"}},
		NUMAPlacement: pod_info.NUMAPlacement{{ZoneIndex: 0,
			Amount: v1.ResourceList{v1.ResourceCPU: resource.MustParse("1")}}},
		ResourceClaimInfo: bindrequest_info.ResourceClaimInfo{
			"claim": {Name: "claim", Allocation: newMockAllocation("gpu0")},
		},
	}
	previous := captureTaskState(task)

	task.Status = pod_status.Releasing
	task.NodeName = "node1"
	task.IsVirtualStatus = true
	task.FractionalGpuGroups[0].ID = "gpu1"
	task.NUMAPlacement[0].ZoneIndex = 1
	task.NUMAPlacement[0].Amount[v1.ResourceCPU] = resource.MustParse("2")
	task.ResourceClaimInfo["claim"].Allocation.Devices.Results[0].Device = "gpu1"

	assert.Equal(t, pod_status.Running, previous.status)
	assert.Equal(t, "node0", previous.nodeName)
	assert.False(t, previous.isVirtualStatus)
	assert.Equal(t, "gpu0", previous.fractionalGpuGroups[0].ID)
	assert.Equal(t, 0, previous.numaPlacement[0].ZoneIndex)
	assert.Equal(t, resource.MustParse("1"), previous.numaPlacement[0].Amount[v1.ResourceCPU])
	assert.Equal(t, "gpu0", previous.resourceClaimInfo["claim"].Allocation.Devices.Results[0].Device)
}
