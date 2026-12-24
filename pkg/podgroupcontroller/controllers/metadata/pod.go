// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package metadata

import (
	"context"
	"fmt"
	"maps"

	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	resourcehelpers "k8s.io/component-helpers/resource"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	commonpod "github.com/kai-scheduler/KAI-scheduler/pkg/common/pod"
	kairesources "github.com/kai-scheduler/KAI-scheduler/pkg/common/resources"
	"github.com/kai-scheduler/KAI-scheduler/pkg/podgroupcontroller/controllers/resources"
	"github.com/kai-scheduler/api/constants"
	commonresources "github.com/kai-scheduler/api/utilities/resources"
)

type PodMetadata struct {
	RequestedResources v1.ResourceList
	AllocatedResources v1.ResourceList
}

func GetPodMetadata(
	ctx context.Context, pod *v1.Pod, kubeClient client.Client, draAPIVersion string,
) (*PodMetadata, error) {
	var err error

	if isTerminalPod(pod) {
		// DRA ResourceClaims of terminal pods are deleted by the DRA driver, and
		// the pod no longer requests or holds any resources, so skip the lookup.
		return &PodMetadata{
			RequestedResources: v1.ResourceList{},
			AllocatedResources: v1.ResourceList{},
		}, nil
	}

	draClaims, err := commonresources.FetchPodResourceClaims(ctx, pod, kubeClient, draAPIVersion)
	if err != nil {
		return nil, err
	}

	requestedResources := v1.ResourceList{}
	if isActivePod(pod) {
		requestedResources, err = calculateRequestedResources(ctx, pod, kubeClient, draClaims)
		if err != nil {
			return nil, err
		}
	}

	allocatedResources := v1.ResourceList{}
	if commonpod.IsAllocated(pod) {
		allocatedResources, err = calculatedAllocatedResources(ctx, pod, kubeClient, draClaims)
		if err != nil {
			return nil, err
		}
	}

	return &PodMetadata{
		RequestedResources: requestedResources,
		AllocatedResources: allocatedResources,
	}, nil
}

func isActivePod(pod *v1.Pod) bool {
	return pod.Status.Phase == v1.PodPending || pod.Status.Phase == v1.PodRunning
}

func isTerminalPod(pod *v1.Pod) bool {
	return pod.Status.Phase == v1.PodSucceeded || pod.Status.Phase == v1.PodFailed
}

func calculatedAllocatedResources(
	ctx context.Context, pod *v1.Pod, kubeClient client.Client, draClaims []*resourceapi.ResourceClaim,
) (v1.ResourceList, error) {
	// Same aggregation the scheduler charges internally (KEP-753 sidecar formula,
	// KEP-1287 effective requests, KEP-2837 pod-level resources), keeping queue
	// status consistent with the resize webhook's delta baseline.
	allocatedResources := resourcehelpers.PodRequests(pod, resourcehelpers.PodResourcesOptions{
		UseStatusResources: true,
		ExcludeOverhead:    true,
	})
	allocatedResources = resources.SumResources(allocatedResources, overheadWithoutGPUs(pod))

	gpuSharingReceivedResources, err := resources.ExtractGPUSharingReceivedResources(ctx, pod, kubeClient)
	if err != nil {
		logger := log.FromContext(ctx)
		logger.Error(err, fmt.Sprintf("failed to calculate GPU sharing received resources for pod %s/%s",
			pod.Namespace, pod.Name))
		return nil, err
	}
	allocatedResources = resources.SumResources(allocatedResources, gpuSharingReceivedResources)

	draGPUAllocated := commonresources.DRAGPUResourceListFromClaims(draClaims)
	allocatedResources = resources.SumResources(allocatedResources, draGPUAllocated)

	return allocatedResources, nil
}

func calculateRequestedResources(
	ctx context.Context, pod *v1.Pod, kubeClient client.Client, draClaims []*resourceapi.ResourceClaim,
) (v1.ResourceList, error) {
	requestedResources := resourcehelpers.PodRequests(pod, resourcehelpers.PodResourcesOptions{
		ExcludeOverhead: true,
	})
	requestedResources = resources.SumResources(requestedResources, overheadWithoutGPUs(pod))
	gpuSharingRequestedResources, err := resources.ExtractGPUSharingRequestedResources(pod)
	if err != nil {
		return nil, err
	}
	requestedResources = resources.SumResources(requestedResources, gpuSharingRequestedResources)

	draGPURequested := commonresources.DRAGPUResourceListFromClaims(draClaims)
	requestedResources = resources.SumResources(requestedResources, draGPURequested)

	return requestedResources, nil
}

// overheadWithoutGPUs matches the scheduler, which charges the pod overhead but not its GPUs.
func overheadWithoutGPUs(pod *v1.Pod) v1.ResourceList {
	overhead := maps.Clone(pod.Spec.Overhead)
	maps.DeleteFunc(overhead, func(name v1.ResourceName, _ resource.Quantity) bool {
		return name == constants.NvidiaGpuResource || name == kairesources.AmdGpuResource ||
			commonresources.IsMigResource(string(name))
	})
	return overhead
}
