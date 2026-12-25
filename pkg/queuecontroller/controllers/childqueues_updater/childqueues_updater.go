// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package childqueues_updater

import (
	"context"
	"fmt"
	"slices"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/queuecontroller/common"
	v2 "github.com/kai-scheduler/api/scheduling/v2"
)

type ChildQueuesUpdater struct {
	client.Client
}

func (ru *ChildQueuesUpdater) UpdateQueue(ctx context.Context, queue *v2.Queue) error {
	childrenQueue := &v2.QueueList{}
	err := ru.List(ctx, childrenQueue, client.MatchingFields{common.ParentQueueIndexName: queue.Name})
	if err != nil {
		return fmt.Errorf("failed to list child queues: %v", err)
	}

	var childrenQueueNames []string
	for _, childQueue := range childrenQueue.Items {
		if childQueue.Spec.ParentQueue != queue.Name {
			continue
		}

		childrenQueueNames = append(childrenQueueNames, childQueue.Name)
	}
	// The cache lists index matches in map order; an unsorted list would rewrite the status on every reconcile.
	slices.Sort(childrenQueueNames)
	queue.Status.ChildQueues = childrenQueueNames

	return nil
}
