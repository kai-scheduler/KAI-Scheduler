// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package gpusharing

import (
	"context"
	"fmt"

	"strconv"

	v1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/admission/webhook/v1alpha2/gpucompute"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common/gpusharingconfigmap"
	"github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/utilities/resources"
)

const (
	CdiDeviceNameBase = "k8s.device-plugin.nvidia.com/gpu=%s"
)

type GPUSharing struct {
	kubeClient        client.Client
	gpuSharingEnabled bool
	nriPluginEnabled  bool
}

func New(kubeClient client.Client, gpuSharingEnabled bool, nriPluginEnabled bool) *GPUSharing {
	return &GPUSharing{
		kubeClient:        kubeClient,
		gpuSharingEnabled: gpuSharingEnabled,
		nriPluginEnabled:  nriPluginEnabled,
	}
}

func (p *GPUSharing) Name() string {
	return "gpusharing"
}

func (p *GPUSharing) Validate(_ context.Context, oldPod, pod *v1.Pod) error {
	var oldAnnotations map[string]string
	if oldPod != nil {
		oldAnnotations = oldPod.Annotations
	}
	for key, value := range pod.Annotations {
		if !gpucompute.IsComputeKey(key) {
			continue
		}
		// A key already on the pod is not rejected again on update, so the pod can still be changed and deleted.
		if oldValue, found := oldAnnotations[key]; found && oldValue == value {
			continue
		}
		return fmt.Errorf("%s: GPU compute fractions require the NvFractions GPU sharing mode", key)
	}
	if !p.gpuSharingEnabled && resources.RequestsGPUFraction(pod) {
		return fmt.Errorf(
			"attempting to create a pod %s/%s with gpu sharing request, while GPU sharing is disabled",
			pod.Namespace, pod.Name,
		)
	}
	return resources.ValidateGPUFractionRequest(pod)
}

func (p *GPUSharing) Mutate(pod *v1.Pod) error {
	if len(pod.Spec.Containers) == 0 {
		return nil
	}

	if !resources.RequestsGPUFraction(pod) {
		return nil
	}

	containerRef, err := resources.GetFractionContainerRef(pod)
	if err != nil {
		return fmt.Errorf("failed to get fraction container ref: %w", err)
	}

	err = adjustFractionalMemoryAnnotations(pod, containerRef)
	if err != nil {
		return err
	}

	capabilitiesConfigMapName := gpusharingconfigmap.SetGpuCapabilitiesConfigMapName(pod, containerRef)
	directEnvVarsMapName, err := gpusharingconfigmap.ExtractDirectEnvVarsConfigMapName(pod, containerRef)
	if err != nil {
		return err
	}

	addGPUSharingEnvVars(containerRef.Container, capabilitiesConfigMapName, !p.nriPluginEnabled)
	setConfigMapVolume(pod, capabilitiesConfigMapName)
	addDirectEnvVarsConfigMapSource(containerRef.Container, directEnvVarsMapName)

	return nil
}

// adjustFractionalMemoryAnnotations adjusts the old fractional memory annotations to NvFractions format
func adjustFractionalMemoryAnnotations(pod *v1.Pod, containerRef *resources.PodContainerRef) error {
	gpuMemoryRequestMiB, foundGPUMemory := pod.Annotations[constants.GpuMemory]
	if foundGPUMemory {
		gpuMemoryRequestMiB, err := strconv.ParseUint(gpuMemoryRequestMiB, 10, 64)
		if err != nil {
			return fmt.Errorf("failed to parse gpu memory annotation value: %w", err)
		}
		memoryQuantity := resources.GpuMemoryAnnotationToNvFractionsMemoryRequest(gpuMemoryRequestMiB)
		pod.Annotations[resources.CalcGpuFractionAnnotationForContainer(containerRef.Container.Name)] = memoryQuantity.String()
	}
	return nil
}
