// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package hamicore

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins/state"
	"github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/scheduling/v1alpha2"
)

const (
	cudaDriverVersionFullLabel = "nvidia.com/cuda.driver-version.full"
	// minDriverMemoryLimitMajor is the NVIDIA driver branch that first supports
	// cgroup GPU memory limits through NVIDIA_GPU_MEMORY_REQUEST and
	// NVIDIA_GPU_MEMORY_LIMIT (CUDA 13.4 / NVML SetMemoryLimits_v1). It is an
	// NVIDIA driver requirement, not a HAMi version. See the NVIDIA Container
	// Toolkit 1.20.1 release notes and the CUDA 13.4 release notes:
	// https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/1.20.1/release-notes.html
	// https://docs.nvidia.com/cuda/archive/13.4.1/cuda-toolkit-release-notes/index.html
	minDriverMemoryLimitMajor = 615
	libvgpuPath               = "/usr/local/vgpu/libvgpu.so"
	cgroupFallbackAnnotation  = "kai-resource-isolator.io/cgroup-fallback"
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

	allocatedMemoryMib, err := calculateAllocatedMemoryMib(node, bindRequest)
	if err != nil {
		return fmt.Errorf("failed to calculate GPU memory limit for pod <%s/%s>: %w",
			pod.Namespace, pod.Name, err)
	}
	useDriverLimit, err := nodeSupportsDriverMemoryLimit(node)
	if err != nil {
		return fmt.Errorf("failed to read driver version for pod <%s/%s>: %w", pod.Namespace, pod.Name, err)
	}

	fractionalData := bindingState.FractionalBindingData
	if fractionalData.EnvVars == nil {
		fractionalData.EnvVars = map[string]string{}
	}
	if useDriverLimit {
		limit := strconv.FormatInt(allocatedMemoryMib, 10)
		fractionalData.EnvVars[common.NvidiaGPUMemoryRequest] = limit
		fractionalData.EnvVars[common.NvidiaGPUMemoryLimit] = limit
		return nil
	}
	allowed, err := cgroupFallbackAllowed(pod)
	if err != nil {
		return fmt.Errorf("failed to read cgroup fallback policy for pod <%s/%s>: %w",
			pod.Namespace, pod.Name, err)
	}
	if !allowed {
		return fmt.Errorf("node %q cannot enforce NVIDIA cgroup GPU memory limits (%s=%s, requires major >= %d) and %s=false",
			node.Name, cudaDriverVersionFullLabel, driverVersionLabel(node), minDriverMemoryLimitMajor, cgroupFallbackAnnotation)
	}
	fractionalData.EnvVars[common.CudaDeviceMemoryLimit] = fmt.Sprintf("%dm", allocatedMemoryMib)
	fractionalData.EnvVars[common.LDPreload] = libvgpuPath
	return nil
}

func cgroupFallbackAllowed(pod *v1.Pod) (bool, error) {
	if pod == nil || pod.Annotations == nil {
		return true, nil
	}
	raw, found := pod.Annotations[cgroupFallbackAnnotation]
	if !found {
		return true, nil
	}
	allowed, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		return false, fmt.Errorf("invalid %s annotation value %q", cgroupFallbackAnnotation, raw)
	}
	return allowed, nil
}

func driverVersionLabel(node *v1.Node) string {
	if node == nil || node.Labels == nil {
		return "missing"
	}
	raw := strings.TrimSpace(node.Labels[cudaDriverVersionFullLabel])
	if raw == "" {
		return "missing"
	}
	return raw
}

func nodeSupportsDriverMemoryLimit(node *v1.Node) (bool, error) {
	if node == nil || node.Labels == nil {
		return false, nil
	}
	raw := strings.TrimSpace(node.Labels[cudaDriverVersionFullLabel])
	if raw == "" {
		return false, nil
	}
	majorStr := raw
	if dot := strings.IndexByte(raw, '.'); dot >= 0 {
		majorStr = raw[:dot]
	}
	major, err := strconv.Atoi(majorStr)
	if err != nil {
		return false, fmt.Errorf("invalid %s label value %q", cudaDriverVersionFullLabel, raw)
	}
	return major >= minDriverMemoryLimitMajor, nil
}

func calculateAllocatedMemoryMib(node *v1.Node, bindRequest *v1alpha2.BindRequest) (int64, error) {
	if node == nil || bindRequest == nil || bindRequest.Spec.ReceivedGPU == nil {
		return 0, fmt.Errorf("missing data for GPU memory limit calculation")
	}

	memoryLabel, found := node.Labels[constants.NvidiaGpuMemory]
	if !found {
		return 0, fmt.Errorf("node does not include %s label", constants.NvidiaGpuMemory)
	}

	totalGPUMemoryMib, err := strconv.ParseInt(memoryLabel, 10, 64)
	if err != nil || totalGPUMemoryMib <= 0 {
		return 0, fmt.Errorf("invalid %s label value %q", constants.NvidiaGpuMemory, memoryLabel)
	}

	gpuPortion, err := strconv.ParseFloat(bindRequest.Spec.ReceivedGPU.Portion, 64)
	if err != nil || gpuPortion <= 0 {
		return 0, fmt.Errorf("invalid received gpu portion %q", bindRequest.Spec.ReceivedGPU.Portion)
	}

	allocatedMemoryMib := int64(float64(totalGPUMemoryMib) * gpuPortion)
	if allocatedMemoryMib <= 0 {
		return 0, fmt.Errorf("calculated allocated gpu memory is zero")
	}

	return allocatedMemoryMib, nil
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
