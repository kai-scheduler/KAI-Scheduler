// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package hamicore

import (
	"testing"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/apis/scheduling/v1alpha2"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins/state"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/constants"
)

func TestPreBindFailsClosedWhenMemoryLimitCannotBeCalculated(t *testing.T) {
	pod := &v1.Pod{
		Spec: v1.PodSpec{
			Containers: []v1.Container{{Name: "c"}},
		},
	}
	node := &v1.Node{} // missing constants.NvidiaGpuMemory label
	bindRequest := &v1alpha2.BindRequest{
		Spec: v1alpha2.BindRequestSpec{
			ReceivedResourceType: common.ReceivedTypeFraction,
			ReceivedGPU:          &v1alpha2.ReceivedGPU{Portion: "0.5"},
		},
	}

	plugin := New()
	err := plugin.PreBind(t.Context(), pod, node, bindRequest, nil)

	if err == nil {
		t.Fatalf("expected PreBind to fail closed when node lacks %s label, got nil error",
			constants.NvidiaGpuMemory)
	}
}

func TestPreBindAddsMemoryLimitWithoutConfigMapMetadata(t *testing.T) {
	pod := &v1.Pod{}
	node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{constants.NvidiaGpuMemory: "1000"}}}
	request := &v1alpha2.BindRequest{Spec: v1alpha2.BindRequestSpec{
		ReceivedResourceType: common.ReceivedTypeFraction,
		ReceivedGPU:          &v1alpha2.ReceivedGPU{Portion: "0.5"},
	}}
	bindingState := &state.BindingState{FractionalBindingData: &state.FractionalBindingData{}}

	if err := New().PreBind(t.Context(), pod, node, request, bindingState); err != nil {
		t.Fatal(err)
	}
	if got := bindingState.FractionalBindingData.EnvVars[common.CudaDeviceMemoryLimit]; got != "500m" {
		t.Fatalf("expected memory limit 500m, got %q", got)
	}
}
