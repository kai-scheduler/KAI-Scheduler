// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"time"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
)

// RecordJobStart updates the start time and metrics of a job whose first pods were just bound.
func RecordJobStart(ssn *framework.Session, job *podgroup_info.PodGroupInfo) {
	if job.LastStartTimestamp == nil {
		observeTimeToFirstAllocation(ssn, job)
	}
	timeNow := time.Now()
	job.LastStartTimestamp = &timeNow
}

func observeTimeToFirstAllocation(ssn *framework.Session, job *podgroup_info.PodGroupInfo) {
	queue, found := ssn.ClusterInfo.Queues[job.Queue]
	if !found || job.CreationTimestamp.IsZero() {
		return
	}
	metrics.ObservePodGroupTimeToFirstAllocation(queue.Name, string(queue.UID), queue.DisplayName,
		time.Since(job.CreationTimestamp.Time))
}
