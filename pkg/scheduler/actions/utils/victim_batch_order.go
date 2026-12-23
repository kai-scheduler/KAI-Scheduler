// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package utils

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
)

// VictimBatch identifies one atomic removal in retained victim queue order.
// Separate batches can share JobUID when elastic surplus precedes the core.
type VictimBatch struct {
	JobUID   common_info.PodGroupID
	TaskUIDs []common_info.PodID
}

// DrainVictimBatches consumes an owned queue, including residual jobs requeued
// after each elastic removal. Clone the queue first to preserve its traversal.
// Empty removals are omitted so protected cores cannot prevent exhaustion.
func (jo *JobsOrderByQueues) DrainVictimBatches() []VictimBatch {
	batches, _ := jo.DrainVictimBatchesUntil(nil)
	return batches
}

// DrainVictimBatchesUntil preserves cooperative job deadlines during rank
// capture. Incomplete capture leaves the remaining owned queue available.
func (jo *JobsOrderByQueues) DrainVictimBatchesUntil(stopped func() bool) ([]VictimBatch, bool) {
	var batches []VictimBatch
	if jo == nil {
		return batches, true
	}
	for !jo.IsEmpty() {
		if stopped != nil && stopped() {
			return batches, false
		}
		job := jo.PopNextJob()
		if job == nil {
			break
		}
		tasks, more := podgroup_info.GetTasksToEvict(job, jo.ssn.SubGroupOrderFn, jo.ssn.TaskOrderFn)
		if len(tasks) == 0 {
			continue
		}
		batch := VictimBatch{JobUID: job.UID, TaskUIDs: make([]common_info.PodID, 0, len(tasks))}
		selected := make(map[common_info.PodID]bool, len(tasks))
		for _, task := range tasks {
			batch.TaskUIDs = append(batch.TaskUIDs, task.UID)
			selected[task.UID] = true
		}
		batches = append(batches, batch)
		if more {
			remaining := make([]*pod_info.PodInfo, 0, len(job.GetAllPodsMap())-len(tasks))
			for uid, task := range job.GetAllPodsMap() {
				if !selected[uid] {
					remaining = append(remaining, task)
				}
			}
			if len(remaining) > 0 {
				jo.PushJob(job.CloneWithTasks(remaining))
			}
		}
	}
	return batches, true
}
