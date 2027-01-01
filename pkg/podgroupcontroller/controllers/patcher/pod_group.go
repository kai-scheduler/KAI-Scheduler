// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package patcher

import (
	"context"

	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/podgroupcontroller/controllers/metadata"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func ShouldUpdatePodGroupStatus(
	podGroup *v2alpha2.PodGroup, podGroupMetadata *metadata.PodGroupMetadata,
) bool {
	updatedStatus := getStatusWithMetadata(podGroupMetadata, podGroup.Status)
	return !equality.Semantic.DeepEqual(&podGroup.Status, updatedStatus)
}

func UpdatePodGroupStatus(
	ctx context.Context, podGroup *v2alpha2.PodGroup, podGroupMetadata *metadata.PodGroupMetadata,
	kubeClient client.Client,
) error {
	updatedPodGroup := podGroup.DeepCopy()
	updatedPodGroup.Status = *getStatusWithMetadata(podGroupMetadata, podGroup.Status)

	return kubeClient.Status().Patch(ctx, updatedPodGroup, client.MergeFrom(podGroup))
}

func getStatusWithMetadata(
	metaData *metadata.PodGroupMetadata, originalStatus v2alpha2.PodGroupStatus,
) *v2alpha2.PodGroupStatus {
	updatedStatus := originalStatus.DeepCopy()

	updatedStatus.ResourcesStatus.Requested = metaData.Requested
	updatedStatus.ResourcesStatus.Allocated = metaData.Allocated

	// A semi-preemptible pod group protects only its core; the scheduler is the source of truth for
	// which pods those are, so the controller sums exactly the set it published.
	switch metaData.Preemptibility {
	case v2alpha2.SemiPreemptible:
		updatedStatus.ResourcesStatus.AllocatedNonPreemptible = metaData.CoreAllocated
	case v2alpha2.NonPreemptible:
		updatedStatus.ResourcesStatus.AllocatedNonPreemptible = metaData.Allocated
	default:
		updatedStatus.ResourcesStatus.AllocatedNonPreemptible = nil
	}

	return updatedStatus
}
