// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package contractcheck

import "fmt"

// VictimBatch identifies one retained-policy removal. Separate surplus and core
// batches can belong to the same job without sharing task identities.
type VictimBatch struct {
	JobUID   string
	TaskUIDs []string
}

func validateVictimBatches(problem ComparisonCase, tasks map[string]TaskState) error {
	seen := map[string]bool{}
	for index, batch := range problem.VictimBatches {
		if batch.JobUID == "" || batch.JobUID == problem.PendingJobUID || len(batch.TaskUIDs) == 0 {
			return fmt.Errorf("invalid victim batch %d", index)
		}
		for _, uid := range batch.TaskUIDs {
			task, exists := tasks[uid]
			if uid == "" || !exists || seen[uid] || task.JobUID != batch.JobUID || !task.Active || task.Location.Node == "" {
				return fmt.Errorf("invalid victim batch %d task %q", index, uid)
			}
			seen[uid] = true
		}
	}
	return nil
}
