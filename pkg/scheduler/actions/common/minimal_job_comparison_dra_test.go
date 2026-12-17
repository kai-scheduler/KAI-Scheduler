// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"fmt"
	"testing"

	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
)

func TestDRAJobComparisons(t *testing.T) {
	request := func(class string, count int64) resourceapi.DeviceRequest {
		return resourceapi.DeviceRequest{Exactly: &resourceapi.ExactDeviceRequest{
			DeviceClassName: class, AllocationMode: resourceapi.DeviceAllocationModeExactCount, Count: count,
		}}
	}
	gpu := request("gpu", 2)
	//smaller := request("gpu", 1)
	//larger := request("gpu", 3)
	//nic := request("nic", 2)
	capacity := gpu.DeepCopy()
	capacity.Exactly.Capacity = &resourceapi.CapacityRequirements{
		Requests: map[resourceapi.QualifiedName]resource.Quantity{"memory": resource.MustParse("1Gi")},
	}
	otherCapacity := capacity.DeepCopy()
	otherCapacity.Exactly.Capacity.Requests["memory"] = resource.MustParse("2Gi")
	selector := gpu.DeepCopy()
	selector.Exactly.Selectors = []resourceapi.DeviceSelector{{CEL: &resourceapi.CELDeviceSelector{Expression: `device.driver == "gpu.example.com"`}}}
	admin := gpu.DeepCopy()
	enabled := true
	admin.Exactly.AdminAccess = &enabled
	all := gpu.DeepCopy()
	all.Exactly.AllocationMode = resourceapi.DeviceAllocationModeAll
	all.Exactly.Count = 0
	toleration := gpu.DeepCopy()
	toleration.Exactly.Tolerations = []resourceapi.DeviceToleration{{Key: "dedicated", Operator: resourceapi.DeviceTolerationOpExists}}

	tests := []struct {
		name                   string
		first, second          [][]resourceapi.DeviceRequest
		easier, smallerOrEqual bool
	}{
		/*{
			"equal requests",
			[][]resourceapi.DeviceRequest{{gpu}},
			[][]resourceapi.DeviceRequest{{gpu}},
			false, true,
		},
		{
			"smaller count",
			[][]resourceapi.DeviceRequest{{smaller}},
			[][]resourceapi.DeviceRequest{{gpu}},
			true, true,
		},
		{
			"larger count",
			[][]resourceapi.DeviceRequest{{larger}},
			[][]resourceapi.DeviceRequest{{gpu}},
			false, false,
		},
		{
			"different device class",
			[][]resourceapi.DeviceRequest{{gpu}},
			[][]resourceapi.DeviceRequest{{nic}},
			true, false,
		},
		{
			"different selectors",
			[][]resourceapi.DeviceRequest{{*selector}},
			[][]resourceapi.DeviceRequest{{gpu}},
			true, false,
		},
		{
			"different admin access",
			[][]resourceapi.DeviceRequest{{*admin}},
			[][]resourceapi.DeviceRequest{{gpu}},
			true, false,
		},
		{
			"different allocation mode",
			[][]resourceapi.DeviceRequest{{*all}},
			[][]resourceapi.DeviceRequest{{gpu}},
			true, false,
		},
		{
			"different tolerations",
			[][]resourceapi.DeviceRequest{{*toleration}},
			[][]resourceapi.DeviceRequest{{gpu}},
			true, false,
		},
		{
			"equal capacity",
			[][]resourceapi.DeviceRequest{{*capacity}},
			[][]resourceapi.DeviceRequest{{*capacity.DeepCopy()}},
			false, true,
		},
		{
			"different capacity",
			[][]resourceapi.DeviceRequest{{*capacity}},
			[][]resourceapi.DeviceRequest{{*otherCapacity}},
			true, false,
		},
		{
			"capacity versus nil",
			[][]resourceapi.DeviceRequest{{*capacity}},
			[][]resourceapi.DeviceRequest{{gpu}},
			true, false,
		},
		{
			"nil versus capacity",
			[][]resourceapi.DeviceRequest{{gpu}},
			[][]resourceapi.DeviceRequest{{*capacity}},
			true, false,
		},
		{
			"mixed count directions",
			[][]resourceapi.DeviceRequest{{smaller, request("nic", 3)}},
			[][]resourceapi.DeviceRequest{{gpu, nic}},
			false, false,
		},
		{
			"reversed mixed count directions",
			[][]resourceapi.DeviceRequest{{gpu, nic}},
			[][]resourceapi.DeviceRequest{{smaller, request("nic", 3)}},
			false, false,
		},
		{
			"all counts smaller",
			[][]resourceapi.DeviceRequest{{smaller, request("nic", 1)}},
			[][]resourceapi.DeviceRequest{{gpu, nic}},
			true, true,
		},
		{
			"all counts larger",
			[][]resourceapi.DeviceRequest{{larger, request("nic", 3)}},
			[][]resourceapi.DeviceRequest{{gpu, nic}},
			false, false,
		},
		{
			"request order",
			[][]resourceapi.DeviceRequest{{nic, gpu}},
			[][]resourceapi.DeviceRequest{{gpu, nic}},
			false, true,
		},
		{
			"additional request",
			[][]resourceapi.DeviceRequest{{gpu, nic}},
			[][]resourceapi.DeviceRequest{{gpu}},
			true, false,
		},
		{
			"missing request",
			[][]resourceapi.DeviceRequest{{gpu}},
			[][]resourceapi.DeviceRequest{{gpu, nic}},
			true, false,
		},
		{
			"pod order",
			[][]resourceapi.DeviceRequest{{nic}, {gpu}},
			[][]resourceapi.DeviceRequest{{gpu}, {nic}},
			false, true,
		},
		{
			"mixed DRA and non DRA pods",
			[][]resourceapi.DeviceRequest{{}, {gpu}},
			[][]resourceapi.DeviceRequest{{gpu}, {}},
			false, true,
		},
		{
			"no DRA requests",
			[][]resourceapi.DeviceRequest{{}},
			[][]resourceapi.DeviceRequest{{}},
			false, true,
		},
		{
			"DRA versus no DRA",
			[][]resourceapi.DeviceRequest{{gpu}},
			[][]resourceapi.DeviceRequest{{}},
			false, false,
		},*/
		{
			"no DRA versus DRA",
			[][]resourceapi.DeviceRequest{{}},
			[][]resourceapi.DeviceRequest{{gpu}},
			true, false,
		},
		{
			"more pending pods",
			[][]resourceapi.DeviceRequest{{gpu}, {gpu}},
			[][]resourceapi.DeviceRequest{{gpu}},
			false, false,
		},
		{
			"fewer pending pods",
			[][]resourceapi.DeviceRequest{{gpu}},
			[][]resourceapi.DeviceRequest{{gpu}, {gpu}},
			true, true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			first, second := jobWithDRARequests(tt.first), jobWithDRARequests(tt.second)
			t.Run("jobEasierToScheduleComparison", func(t *testing.T) {
				if got := jobEasierToScheduleComparison(first, second); got != tt.easier {
					t.Errorf("got %t, want %t", got, tt.easier)
				}
			})
			t.Run("isPodGroupFootprintSmaller", func(t *testing.T) {
				if got := isPodGroupFootprintSmaller(first, second); got != tt.smallerOrEqual {
					t.Errorf("got %t, want %t", got, tt.smallerOrEqual)
				}
			})
		})
	}
}

func jobWithDRARequests(pods [][]resourceapi.DeviceRequest) *podgroup_info.PodGroupInfo {
	tasks := make([]*pod_info.PodInfo, 0, len(pods))
	for i, requests := range pods {
		pod := jobFromRequirements(v1.ResourceList{v1.ResourceCPU: resource.MustParse("1")}).GetPendingTasks()[0]
		pod.UID = common_info.PodID(fmt.Sprintf("pod-%d", i))
		if len(requests) > 0 {
			pod.DraPodClaims = []*resourceapi.ResourceClaim{{Spec: resourceapi.ResourceClaimSpec{
				Devices: resourceapi.DeviceClaim{Requests: requests},
			}}}
		}
		tasks = append(tasks, pod)
	}
	return podgroup_info.NewPodGroupInfo("test", tasks...)
}
