// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package nvfractions

import (
	"context"
	"fmt"
	"strings"

	v1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/kai-scheduler/KAI-scheduler/pkg/admission/webhook/v1alpha2/gpucompute"
	"github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/scheduling/v1alpha2"
	"github.com/kai-scheduler/api/utilities/resources"
)

func (p *NvFractions) Validate(ctx context.Context, oldPod, pod *v1.Pod) error {
	if err := validateComputeImmutable(oldPod, pod); err != nil {
		return err
	}
	if err := p.validateDeviceAnnotations(ctx, oldPod, pod); err != nil {
		return err
	}
	return resources.ValidateGPUFractionRequest(pod)
}

// validateComputeImmutable rejects, from creation on, changes to the compute request keys and to the compute sharing
// mode of a fractional pod, and a pod turning fractional. A GPU group runs one mode, derived by the scheduler from its
// pods' annotations, and the runtime cannot resize a running container. The applied key may change.
func validateComputeImmutable(oldPod, pod *v1.Pod) error {
	if oldPod == nil {
		return nil
	}
	changed := func(key string) bool {
		oldValue, oldFound := oldPod.Annotations[key]
		value, found := pod.Annotations[key]
		return oldFound != found || oldValue != value
	}
	for _, annotations := range []map[string]string{oldPod.Annotations, pod.Annotations} {
		for key := range annotations {
			if gpucompute.IsRequestKey(key) && changed(key) {
				return fmt.Errorf("%s is immutable after pod creation", key)
			}
		}
	}

	oldFractional := resources.RequestsGPUFraction(oldPod)
	if !oldFractional && resources.RequestsGPUFraction(pod) {
		return fmt.Errorf("a pod cannot request a GPU fraction after creation")
	}
	if !oldFractional {
		return nil
	}
	for _, annotations := range []map[string]string{oldPod.Annotations, pod.Annotations} {
		for key := range annotations {
			if gpucompute.IsModeKey(key) && computeSharingMode(oldPod, key) != computeSharingMode(pod, key) {
				return fmt.Errorf("%s is immutable after pod creation", key)
			}
		}
	}
	return nil
}

// computeSharingMode returns the effective mode of a container's mode key, which defaults to time-slicing.
func computeSharingMode(pod *v1.Pod, key string) v1alpha2.GPUComputeSharingMode {
	return v1alpha2.DefaultGPUComputeSharingMode(v1alpha2.GPUComputeSharingMode(pod.Annotations[key]))
}

func (p *NvFractions) validateDeviceAnnotations(ctx context.Context, oldPod, pod *v1.Pod) error {
	for key := range pod.Annotations {
		if !isDeviceAnnotation(key) {
			continue
		}
		if err := validateDeviceAnnotationTargets(pod); err != nil {
			return err
		}
		if oldPod == nil || annotationAddedOrChanged(key, oldPod, pod) {
			return p.authorizeDeviceAnnotationChange(ctx)
		}
	}
	return nil
}

func (p *NvFractions) authorizeDeviceAnnotationChange(ctx context.Context) error {
	if p.binderServiceAccountUsername == "" {
		return fmt.Errorf("binder service account username is not configured, cannot validate nvfractions device annotations change")
	}

	request, err := admission.RequestFromContext(ctx)
	if err != nil {
		return fmt.Errorf("failed to extract admission request: %w", err)
	}
	if request.UserInfo.Username != p.binderServiceAccountUsername {
		return fmt.Errorf("%s annotations may only be modified by %s",
			constants.NvFractionsVisibleDevicesSuffix, p.binderServiceAccountUsername)
	}
	return nil
}

func annotationAddedOrChanged(key string, oldPod, pod *v1.Pod) bool {
	oldValue, found := oldPod.Annotations[key]
	return !found || oldValue != pod.Annotations[key]
}

func isDeviceAnnotation(key string) bool {
	return strings.HasPrefix(key, constants.NvFractionsAnnotationPrefix) &&
		strings.HasSuffix(key, constants.NvFractionsVisibleDevicesSuffix)
}

func validateDeviceAnnotationTargets(pod *v1.Pod) error {
	containerName, _, err := resources.GetNvFractionsContainerName(pod.Annotations)
	if err != nil {
		return err
	}
	for _, container := range pod.Spec.Containers {
		if container.Name == containerName {
			return nil
		}
	}
	for _, container := range pod.Spec.InitContainers {
		if container.Name == containerName {
			return nil
		}
	}
	return fmt.Errorf("container %s not found in pod spec, but a fractional annotation referencing it was found", containerName)
}
