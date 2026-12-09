// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func TestCaptureTaskStateCopiesMutablePlacement(t *testing.T) {
	task := &pod_info.PodInfo{
		Status:              pod_status.Running,
		NodeName:            "node0",
		FractionalGpuGroups: []schedulingv1alpha2.FractionalGpuGroup{{ID: "gpu0"}},
		NUMAPlacement: pod_info.NUMAPlacement{Zones: []pod_info.ZonePlacement{{ZoneIndex: 0,
			Amount: v1.ResourceList{v1.ResourceCPU: resource.MustParse("1")}}}},
		ResourceClaimInfo: bindrequest_info.ResourceClaimInfo{
			"claim": {Name: "claim", Allocation: newMockAllocation("gpu0")},
		},
	}
	previous := captureTaskState(task)

	task.Status = pod_status.Releasing
	task.NodeName = "node1"
	task.IsVirtualStatus = true
	task.FractionalGpuGroups[0].ID = "gpu1"
	task.NUMAPlacement.Zones[0].ZoneIndex = 1
	task.NUMAPlacement.Zones[0].Amount[v1.ResourceCPU] = resource.MustParse("2")
	task.ResourceClaimInfo["claim"].Allocation.Devices.Results[0].Device = "gpu1"

	assert.Equal(t, pod_status.Running, previous.status)
	assert.Equal(t, "node0", previous.nodeName)
	assert.False(t, previous.isVirtualStatus)
	assert.Equal(t, "gpu0", previous.fractionalGpuGroups[0].ID)
	assert.Equal(t, 0, previous.numaPlacement.Zones[0].ZoneIndex)
	assert.Equal(t, resource.MustParse("1"), previous.numaPlacement.Zones[0].Amount[v1.ResourceCPU])
	assert.Equal(t, "gpu0", previous.resourceClaimInfo["claim"].Allocation.Devices.Results[0].Device)
}

func TestStatementEvictNodeUpdateFailureDoesNotNotifyOrRecord(t *testing.T) {
	ssn, task, node, _ := deferredTestSession(pod_status.Running)
	delete(node.PodInfos, pod_info.PodKey(task.Pod))
	deallocated := 0
	ssn.eventHandlers = append(ssn.eventHandlers, &EventHandler{
		DeallocateFunc: func(*Event) { deallocated++ },
	})
	statement := deferredTestStatement(ssn)

	require.Error(t, statement.Evict(task, "reclaim", eviction_info.EvictionMetadata{}))
	assert.Equal(t, pod_status.Running, task.Status)
	assert.False(t, task.IsVirtualStatus)
	assert.Zero(t, deallocated)
	assert.Empty(t, statement.operations)
	assert.Empty(t, ssn.actionJournal.effects)
}
