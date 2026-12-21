// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package shadow

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
)

type VerdictKind string

const (
	// FitsFree means the job is placed without evicting anything.
	FitsFree VerdictKind = "FitsFree"
	// FitsWithEviction means the job is placed only after the listed victims are evicted or moved.
	FitsWithEviction VerdictKind = "FitsWithEviction"
	// NoFit means the job is not placed.
	NoFit VerdictKind = "NoFit"
)

const allocateAction = "allocate"

// Victim is a pod the session evicted to place the job. A moved victim is re-placed on another node
// in the same session (consolidation).
type Victim struct {
	Namespace string `json:"namespace"`
	PodGroup  string `json:"podGroup"`
	Pod       string `json:"pod"`
	Node      string `json:"node,omitempty"`
	Action    string `json:"action"`
	Priority  int32  `json:"priority"`
	GPUs      int64  `json:"gpus"`
	Moved     bool   `json:"moved,omitempty"`
}

// Verdict is the outcome of placing one projected job in a scheduling session.
type Verdict struct {
	Kind VerdictKind `json:"verdict"`
	// PlacedBy is the action that placed the job.
	PlacedBy string `json:"placedBy,omitempty"`
	// Placement counts the job's pods per node.
	Placement map[string]int `json:"placement,omitempty"`
	Victims   []Victim       `json:"victims,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	SessionAt time.Time      `json:"sessionAt"`
}

// Summary is a one-line description of the verdict.
func (v *Verdict) Summary() string {
	switch v.Kind {
	case FitsFree:
		return fmt.Sprintf("FitsFree on %s", formatPlacement(v.Placement))
	case FitsWithEviction:
		var gpus int64
		for _, victim := range v.Victims {
			gpus += victim.GPUs
		}
		return fmt.Sprintf("FitsWithEviction (%s): %d victim pods, %d GPUs, on %s",
			v.PlacedBy, len(v.Victims), gpus, formatPlacement(v.Placement))
	default:
		return fmt.Sprintf("NoFit: %s", v.Reason)
	}
}

func (c *recordingCache) verdictFor(job *ProjectedJob, sessionJob *podgroup_info.PodGroupInfo, now time.Time) Verdict {
	c.mu.Lock()
	defer c.mu.Unlock()

	jobID := job.PodGroupID()
	placement := map[string]int{}
	bound, pipelined := 0, 0
	for _, bind := range c.binds {
		if bind.job == jobID {
			placement[bind.node]++
			bound++
		}
	}
	pipelinedPods := map[string]bool{}
	for _, pipe := range c.pipelined {
		pipelinedPods[pipe.pod] = true
		if pipe.job == jobID {
			placement[pipe.node]++
			pipelined++
		}
	}

	minMember := max(job.MinMember, 1)
	if int32(bound+pipelined) < minMember {
		return Verdict{Kind: NoFit, Reason: fitErrors(sessionJob), SessionAt: now}
	}

	var victims []Victim
	for _, eviction := range c.evictions {
		if eviction.preemptor != string(jobID) {
			continue
		}
		victim := eviction.victim
		victim.Moved = pipelinedPods[eviction.victimPod]
		victims = append(victims, victim)
	}

	if len(victims) == 0 {
		// Pods pipelined without victims of their own wait for capacity that is already being released.
		return Verdict{Kind: FitsFree, PlacedBy: allocateAction, Placement: placement, SessionAt: now}
	}
	return Verdict{
		Kind:      FitsWithEviction,
		PlacedBy:  victims[0].Action,
		Placement: placement,
		Victims:   victims,
		SessionAt: now,
	}
}

func fitErrors(job *podgroup_info.PodGroupInfo) string {
	if job == nil {
		return "the projected job was not part of the session"
	}
	var messages []string
	for _, jobErr := range job.JobFitErrors {
		messages = append(messages, jobErr.Messages()...)
	}
	for _, taskErr := range job.TasksFitErrors {
		messages = append(messages, taskErr.Error())
	}
	if len(messages) == 0 {
		return "not placed in the session"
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

func formatPlacement(placement map[string]int) string {
	nodes := make([]string, 0, len(placement))
	for node, count := range placement {
		nodes = append(nodes, fmt.Sprintf("%s×%d", node, count))
	}
	sort.Strings(nodes)
	return strings.Join(nodes, ", ")
}
