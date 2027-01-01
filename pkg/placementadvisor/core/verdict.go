// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
)

type VerdictKind string

const (
	// FitsFree means the workload is placed without evicting or moving other pods.
	FitsFree VerdictKind = "FitsFree"
	// FitsWithEviction means the workload is placed only by evicting or moving other pods,
	// through preempt, reclaim or consolidation.
	FitsWithEviction VerdictKind = "FitsWithEviction"
	// NoFit means the workload is not placed.
	NoFit VerdictKind = "NoFit"
)

// Verdict is the outcome of one evaluation.
type Verdict struct {
	Kind VerdictKind `json:"kind"`
	// Reason explains NoFit, from the scheduler's fit errors.
	Reason string `json:"reason,omitempty"`
	// SnapshotTime is when the evaluated snapshot was taken.
	SnapshotTime time.Time `json:"snapshotTime"`
}

func (v Verdict) String() string {
	if v.Kind == NoFit {
		return fmt.Sprintf("%s: %s", v.Kind, v.Reason)
	}
	return string(v.Kind)
}

func (c *recordingCache) verdictFor(podGroup *podgroup_info.PodGroupInfo, minMember int32, snapshotTime time.Time) Verdict {
	c.mu.Lock()
	defer c.mu.Unlock()

	if podGroup == nil {
		return Verdict{Kind: NoFit, Reason: "the workload was not part of the cycle", SnapshotTime: snapshotTime}
	}

	placed := 0
	for _, record := range c.placements {
		if record.job == podGroup.UID {
			placed++
		}
	}
	if int32(placed) < max(minMember, 1) {
		return Verdict{Kind: NoFit, Reason: fitErrors(podGroup), SnapshotTime: snapshotTime}
	}

	for _, preemptor := range c.preemptors {
		if preemptor == string(podGroup.UID) {
			return Verdict{Kind: FitsWithEviction, SnapshotTime: snapshotTime}
		}
	}
	// Pods pipelined without evictions of their own wait for capacity that is already being released.
	return Verdict{Kind: FitsFree, SnapshotTime: snapshotTime}
}

func fitErrors(job *podgroup_info.PodGroupInfo) string {
	var messages []string
	for _, jobErr := range job.JobFitErrors {
		messages = append(messages, jobErr.Messages()...)
	}
	for _, taskErr := range job.TasksFitErrors {
		messages = append(messages, taskErr.Error())
	}
	if len(messages) == 0 {
		return "not placed in the cycle"
	}
	sort.Strings(messages)
	return strings.Join(dedupe(messages), "; ")
}

func dedupe(sorted []string) []string {
	out := sorted[:0]
	for i, message := range sorted {
		if i == 0 || message != sorted[i-1] {
			out = append(out, message)
		}
	}
	return out
}
