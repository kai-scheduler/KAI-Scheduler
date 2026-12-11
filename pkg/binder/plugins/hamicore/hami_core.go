// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package hamicore

import (
	"context"
	"fmt"
	"strconv"

	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/apis/scheduling/v1alpha2"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins/state"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/constants"
)

type Plugin struct{}

func New() *Plugin { return &Plugin{} }

func (p *Plugin) Name() string {
	return "hamicore"
}

func (p *Plugin) PreBind(
	_ context.Context, pod *v1.Pod, node *v1.Node, bindRequest *v1alpha2.BindRequest, bindingState *state.BindingState,
) error {
	if !common.IsSharedGPUAllocation(bindRequest) {
		return nil
	}
	// The hami plugin depends on the gpu-sharing plugin, which should run first.
	if bindingState == nil || bindingState.FractionalBindingData == nil {
		return fmt.Errorf("fractional binding data was not prepared before hamicore for pod %s/%s", pod.Namespace, pod.Name)
	}

	cudaDeviceMemoryLimit, err := calculateCudaDeviceMemoryLimit(node, bindRequest)
	if err != nil {
		return fmt.Errorf("failed to calculate CUDA_DEVICE_MEMORY_LIMIT for pod <%s/%s>: %w",
			pod.Namespace, pod.Name, err)
	}

	fractionalData := bindingState.FractionalBindingData
	if fractionalData.EnvVars == nil {
		fractionalData.EnvVars = map[string]string{}
	}
	fractionalData.EnvVars[common.CudaDeviceMemoryLimit] = cudaDeviceMemoryLimit
	return nil
}

func calculateCudaDeviceMemoryLimit(node *v1.Node, bindRequest *v1alpha2.BindRequest) (string, error) {
	if node == nil || bindRequest == nil || bindRequest.Spec.ReceivedGPU == nil {
		return "", fmt.Errorf("missing data for CUDA_DEVICE_MEMORY_LIMIT calculation")
	}

	memoryLabel, found := node.Labels[constants.NvidiaGpuMemory]
	if !found {
		return "", fmt.Errorf("node does not include %s label", constants.NvidiaGpuMemory)
	}

	totalGPUMemoryMib, err := strconv.ParseInt(memoryLabel, 10, 64)
	if err != nil || totalGPUMemoryMib <= 0 {
		return "", fmt.Errorf("invalid %s label value %q", constants.NvidiaGpuMemory, memoryLabel)
	}

	gpuPortion, err := strconv.ParseFloat(bindRequest.Spec.ReceivedGPU.Portion, 64)
	if err != nil || gpuPortion <= 0 {
		return "", fmt.Errorf("invalid received gpu portion %q", bindRequest.Spec.ReceivedGPU.Portion)
	}

	allocatedMemoryMib := int64(float64(totalGPUMemoryMib) * gpuPortion)
	if allocatedMemoryMib <= 0 {
		return "", fmt.Errorf("calculated allocated gpu memory is zero")
	}

	return fmt.Sprintf("%dm", allocatedMemoryMib), nil
}

func (p *Plugin) PostBind(
	context.Context, *v1.Pod, *v1.Node, *v1alpha2.BindRequest, *state.BindingState,
) {
}

func (p *Plugin) Rollback(
	context.Context, *v1.Pod, *v1.Node, *v1alpha2.BindRequest, *state.BindingState,
) error {
	return nil
}
