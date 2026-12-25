// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package resource_updater

import (
	"context"
	"fmt"

	v1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/queuecontroller/common"
	v2 "github.com/kai-scheduler/api/scheduling/v2"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
	"github.com/kai-scheduler/api/utilities/resources"
)

type ResourceUpdater struct {
	client.Client
}

// PodGroupCounts holds the number of PodGroups in a queue by scheduling state.
type PodGroupCounts struct {
	Running int
	Pending int
}

func (ru *ResourceUpdater) UpdateQueue(ctx context.Context, queue *v2.Queue) (PodGroupCounts, error) {
	queue.Status.Requested = v1.ResourceList{}
	queue.Status.Allocated = v1.ResourceList{}
	queue.Status.AllocatedNonPreemptible = v1.ResourceList{}

	counts := PodGroupCounts{}
	err := ru.sumChildQueueResources(ctx, queue)
	if err != nil {
		return counts, fmt.Errorf("failed to update queue resources status: %v", err)
	}

	counts, err = ru.sumPodGroupsResources(ctx, queue)
	if err != nil {
		return counts, fmt.Errorf("failed to update queue resources status: %v", err)
	}

	return counts, nil
}

func (ru *ResourceUpdater) sumChildQueueResources(ctx context.Context, queue *v2.Queue) error {
	children := v2.QueueList{}
	err := ru.Client.List(ctx, &children, client.MatchingFields{common.ParentQueueIndexName: queue.Name})
	if err != nil {
		return err
	}

	for _, q := range children.Items {
		if q.Spec.ParentQueue != queue.Name {
			continue
		}

		queue.Status.Allocated = resources.SumResources(q.Status.Allocated, queue.Status.Allocated)
		queue.Status.AllocatedNonPreemptible = resources.SumResources(q.Status.AllocatedNonPreemptible, queue.Status.AllocatedNonPreemptible)
		queue.Status.Requested = resources.SumResources(q.Status.Requested, queue.Status.Requested)

	}
	return nil
}

func (ru *ResourceUpdater) sumPodGroupsResources(ctx context.Context, queue *v2.Queue) (PodGroupCounts, error) {
	queuePodGroups := v2alpha2.PodGroupList{}
	err := ru.Client.List(ctx, &queuePodGroups, client.MatchingFields{
		common.PodGroupQueueIndexName: queue.Name,
	})
	if err != nil {
		return PodGroupCounts{}, err
	}

	counts := PodGroupCounts{}
	for _, pg := range queuePodGroups.Items {
		queue.Status.Allocated = resources.SumResources(pg.Status.ResourcesStatus.Allocated, queue.Status.Allocated)
		queue.Status.AllocatedNonPreemptible = resources.SumResources(pg.Status.ResourcesStatus.AllocatedNonPreemptible,
			queue.Status.AllocatedNonPreemptible)
		queue.Status.Requested = resources.SumResources(pg.Status.ResourcesStatus.Requested, queue.Status.Requested)
		if podGroupHasAllocatedResources(&pg) {
			counts.Running++
		} else {
			counts.Pending++
		}
	}

	return counts, nil
}

func podGroupHasAllocatedResources(podGroup *v2alpha2.PodGroup) bool {
	for _, quantity := range podGroup.Status.ResourcesStatus.Allocated {
		if !quantity.IsZero() {
			return true
		}
	}
	for _, quantity := range podGroup.Status.ResourcesStatus.AllocatedNonPreemptible {
		if !quantity.IsZero() {
			return true
		}
	}
	return false
}
