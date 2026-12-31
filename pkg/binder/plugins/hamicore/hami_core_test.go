// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package hamicore

import (
	"strings"
	"testing"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins/state"
	"github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/scheduling/v1alpha2"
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
	env := bindingState.FractionalBindingData.EnvVars
	if got := env[common.CudaDeviceMemoryLimit]; got != "500m" {
		t.Fatalf("expected CUDA_DEVICE_MEMORY_LIMIT 500m, got %q", got)
	}
	if got := env[common.LDPreload]; got != libvgpuPath {
		t.Fatalf("expected LD_PRELOAD %s, got %q", libvgpuPath, got)
	}
	if env[common.NvidiaGPUMemoryLimit] != "" || env[common.NvidiaGPUMemoryRequest] != "" {
		t.Fatalf("old driver path should not set NVIDIA_GPU_MEMORY_* env, got %#v", env)
	}
}

func TestPreBindUsesDriverMemoryLimitWhenDriverSupportsIt(t *testing.T) {
	pod := &v1.Pod{}
	node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{
		constants.NvidiaGpuMemory:  "1000",
		cudaDriverVersionFullLabel: "620.73.04",
	}}}
	request := &v1alpha2.BindRequest{Spec: v1alpha2.BindRequestSpec{
		ReceivedResourceType: common.ReceivedTypeFraction,
		ReceivedGPU:          &v1alpha2.ReceivedGPU{Portion: "0.5"},
	}}
	bindingState := &state.BindingState{FractionalBindingData: &state.FractionalBindingData{}}

	if err := New().PreBind(t.Context(), pod, node, request, bindingState); err != nil {
		t.Fatal(err)
	}
	env := bindingState.FractionalBindingData.EnvVars
	if env[common.NvidiaGPUMemoryRequest] != "500" || env[common.NvidiaGPUMemoryLimit] != "500" {
		t.Fatalf("expected NVIDIA_GPU_MEMORY_REQUEST and LIMIT 500, got %#v", env)
	}
	if env[common.CudaDeviceMemoryLimit] != "" || env[common.LDPreload] != "" {
		t.Fatalf("driver limit path should not set HAMi env, got %#v", env)
	}
}

func TestPreBindUsesHamiWhenDriverIsOlderThan615(t *testing.T) {
	pod := &v1.Pod{}
	node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{
		constants.NvidiaGpuMemory:  "1000",
		cudaDriverVersionFullLabel: "580.178.04",
	}}}
	request := &v1alpha2.BindRequest{Spec: v1alpha2.BindRequestSpec{
		ReceivedResourceType: common.ReceivedTypeFraction,
		ReceivedGPU:          &v1alpha2.ReceivedGPU{Portion: "0.5"},
	}}
	bindingState := &state.BindingState{FractionalBindingData: &state.FractionalBindingData{}}

	if err := New().PreBind(t.Context(), pod, node, request, bindingState); err != nil {
		t.Fatal(err)
	}
	env := bindingState.FractionalBindingData.EnvVars
	if env[common.CudaDeviceMemoryLimit] != "500m" || env[common.LDPreload] != libvgpuPath {
		t.Fatalf("expected HAMi env for driver 580, got %#v", env)
	}
}

func TestPreBindCgroupFallback(t *testing.T) {
	cases := []struct {
		name       string
		annotation string
		driver     string
		wantDriver bool
		wantErr    string
	}{
		{name: "old driver rejected", annotation: "false", driver: "580.178.04", wantErr: cgroupFallbackAnnotation + "=false"},
		{name: "new driver still limited", annotation: "false", driver: "620.73.04", wantDriver: true},
		{name: "invalid annotation", annotation: "sometimes", driver: "580.178.04", wantErr: "sometimes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				cgroupFallbackAnnotation: tc.annotation,
			}}}
			node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gpu-node", Labels: map[string]string{
				constants.NvidiaGpuMemory:  "1000",
				cudaDriverVersionFullLabel: tc.driver,
			}}}
			bindingState := &state.BindingState{FractionalBindingData: &state.FractionalBindingData{}}

			err := New().PreBind(t.Context(), pod, node, fractionRequest(), bindingState)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			env := bindingState.FractionalBindingData.EnvVars
			if tc.wantDriver && (env[common.NvidiaGPUMemoryRequest] != "500" || env[common.NvidiaGPUMemoryLimit] != "500" || env[common.LDPreload] != "") {
				t.Fatalf("env = %#v", env)
			}
		})
	}
}

func fractionRequest() *v1alpha2.BindRequest {
	return &v1alpha2.BindRequest{Spec: v1alpha2.BindRequestSpec{
		ReceivedResourceType: common.ReceivedTypeFraction,
		ReceivedGPU:          &v1alpha2.ReceivedGPU{Portion: "0.5"},
	}}
}
