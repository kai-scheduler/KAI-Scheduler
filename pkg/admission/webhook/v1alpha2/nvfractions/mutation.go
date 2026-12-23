// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package nvfractions

import (
	"fmt"
	"strconv"
	"strings"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/scheduling/v1alpha2"
	"github.com/kai-scheduler/api/utilities/resources"
)

func (p *NvFractions) Mutate(pod *v1.Pod) error {
	clearShareable(pod)
	if len(pod.Spec.Containers) == 0 || !resources.RequestsGPUFraction(pod) {
		return nil
	}

	containerRef, err := resources.GetFractionContainerRef(pod)
	if err != nil {
		return fmt.Errorf("failed to get fraction container ref: %w", err)
	}

	err = translateLegacyMemory(pod, containerRef.Container.Name)
	if err != nil {
		return err
	}
	err = translateLegacyMemoryLimit(pod, containerRef.Container.Name)
	if err != nil {
		return err
	}
	err = translateLegacyGpuFractionLimit(pod, containerRef.Container.Name)
	if err != nil {
		return err
	}
	setComputeShareable(pod, containerRef.Container.Name)
	return nil
}

// clearShareable drops any .gpu-compute.shareable on the incoming pod, which admission owns: it is set again below
// from the request and limit, so whatever arrives (a user value, or admission's own on a webhook reinvocation) is
// recomputed.
func clearShareable(pod *v1.Pod) {
	for key := range pod.Annotations {
		if strings.HasPrefix(key, constants.NvFractionsAnnotationPrefix) &&
			strings.HasSuffix(key, constants.GpuComputeShareableSuffix) {
			delete(pod.Annotations, key)
		}
	}
}

func setComputeShareable(pod *v1.Pod, containerName string) {
	if shareable, ok := deriveShareable(pod, containerName); ok {
		pod.Annotations[shareableKey(containerName)] = shareable
	}
}

// deriveShareable returns the MPS partition setting for an sm-sharing container with a compute request: it can lend
// idle SMs unless request equals limit. It is unset for time-slicing and memory-only containers. Invalid compute is
// left to validation.
func deriveShareable(pod *v1.Pod, containerName string) (string, bool) {
	data, err := resources.ExtractNvFractionsData(pod)
	if err != nil {
		return "", false
	}
	compute := data[containerName].Compute
	if compute == nil || compute.Mode != v1alpha2.GPUComputeSharingModeSMSharing {
		return "", false
	}
	return strconv.FormatBool(compute.Limit == nil || *compute.Limit != compute.Request), true
}

func shareableKey(containerName string) string {
	return constants.NvFractionsAnnotationPrefix + containerName + constants.GpuComputeShareableSuffix
}

func translateLegacyMemory(pod *v1.Pod, containerName string) error {
	memory, found, err := legacyMemoryRequest(pod.Annotations)
	if err != nil || !found {
		return err
	}
	target := resources.CalcGpuFractionAnnotationForContainer(containerName)
	if _, exists := pod.Annotations[target]; !exists {
		pod.Annotations[target] = memory.String()
	} else {
		existing, err := resource.ParseQuantity(pod.Annotations[target])
		if err != nil {
			return fmt.Errorf("failed to parse %s annotation: %w", target, err)
		}
		if existing.Cmp(*memory) != 0 {
			return fmt.Errorf("gpu-memory annotation conflicts with %s annotation", target)
		}
	}
	return nil
}

func legacyMemoryRequest(annotations map[string]string) (*resource.Quantity, bool, error) {
	value, found := annotations[constants.GpuMemory]
	if !found {
		return nil, false, nil
	}

	memoryMiB, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return nil, true, fmt.Errorf("failed to parse gpu memory annotation value: %w", err)
	}

	return resources.GpuMemoryAnnotationToNvFractionsMemoryRequest(memoryMiB), true, nil
}

func translateLegacyMemoryLimit(pod *v1.Pod, containerName string) error {
	value, found := pod.Annotations[constants.GpuMemoryLimit]
	if !found {
		return nil
	}

	target := resources.CalcGpuFractionLimitAnnotationForContainer(containerName)
	if _, exists := pod.Annotations[target]; !exists {
		pod.Annotations[target] = value
	} else if pod.Annotations[target] != value {
		return fmt.Errorf("gpu-memory.limit annotation conflicts with %s annotation", target)
	}
	return nil
}

func translateLegacyGpuFractionLimit(pod *v1.Pod, containerName string) error {
	value, found := pod.Annotations[constants.GpuFractionLimit]
	if !found {
		return nil
	}

	target := resources.CalcGpuMemoryPortionLimitAnnotationForContainer(containerName)
	if _, exists := pod.Annotations[target]; !exists {
		pod.Annotations[target] = value
	} else if pod.Annotations[target] != value {
		return fmt.Errorf("gpu-fraction.limit annotation conflicts with %s annotation", target)
	}
	return nil
}
