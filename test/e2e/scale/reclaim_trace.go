// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	v1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings"
	testcontext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/testconfig"
	"github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

// The ordered scale suite runs one spec at a time. The local Job controller
// outlives the spec, so publish the active observer only for the measured batch.
var currentReclaim atomic.Pointer[reclaimTrace]

type reclaimTrace struct {
	start   time.Time
	queue   string
	mu      sync.Mutex
	events  map[string]map[int64]int
	polls   []map[string]int
	lag     map[int64]int
	stamped map[int64]int
}

func startReclaimTrace(queue string) *reclaimTrace {
	trace := &reclaimTrace{queue: queue, events: map[string]map[int64]int{}, lag: map[int64]int{}}
	trace.start = time.Now()
	currentReclaim.Store(trace)
	return trace
}

func (r *reclaimTrace) observe(event string, at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.events[event] == nil {
		r.events[event] = map[int64]int{}
	}
	r.events[event][at.Unix()-r.start.Unix()]++
}

func (r *reclaimTrace) scheduled(pods []v1.Pod) {
	for i := range pods {
		p := &pods[i]
		when, err := getPodScheduledTime(p)
		if err != nil {
			continue
		}
		r.observe("scheduled", when)
		allocated, err := time.Parse(time.RFC3339Nano, p.Annotations[bindings.AllocatedAt])
		if err != nil {
			r.observe("missing_allocation", when)
			continue
		}
		r.observe("allocated", allocated)
		r.lag[when.Unix()-allocated.Unix()]++
	}
}

func (r *reclaimTrace) poll(groups []v2alpha2.PodGroup, listErr error) {
	stamps := map[int64]int{}
	counts := map[string]int{"elapsed_s": int(time.Since(r.start).Seconds()), "matched": len(groups)}
	if listErr != nil {
		counts["list_error"] = 1
	}
	for i := range groups {
		pg := &groups[i]
		stamp := pg.Annotations[constants.LastStartTimeStamp]
		if stamp == "" {
			counts["missing"]++
			continue
		}
		when, err := time.Parse(time.RFC3339, stamp)
		if err != nil {
			counts["invalid"]++
			continue
		}
		counts["valid"]++
		stamps[when.Unix()-r.start.Unix()]++
	}
	if listErr == nil {
		r.stamped = stamps
	}
	r.polls = append(r.polls, counts)
}

// No extra API calls until the timing and the regular stamp collection have finished.
func (r *reclaimTrace) details(ctx context.Context, tc *testcontext.TestContext) map[string]any {
	currentReclaim.CompareAndSwap(r, nil)
	r.mu.Lock()
	defer r.mu.Unlock()
	// Copy under the lock in case a controller worker already loaded this observer.
	events := make(map[string]map[int64]int)
	for event, hist := range r.events {
		events[event] = map[int64]int{}
		for s, n := range hist {
			events[event][s] = n
		}
	}
	d := map[string]any{"start_utc": r.start.UTC().Format(time.RFC3339Nano), "events_by_second": events, "stamp_polls": r.polls, "paired_bind_lag_seconds": r.lag, "last_observed_stamps_by_second": r.stamped}
	read, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	list := &v1.PodList{}
	cfg := testconfig.GetConfig()
	if err := tc.ControllerClient.List(read, list, client.InNamespace(cfg.SystemPodsNamespace)); err != nil {
		d["component_list_failed"] = true
		return d
	}
	components := map[string][]map[string]any{}
	for _, p := range list.Items {
		app := p.Labels[constants.AppLabelName]
		if app != cfg.SchedulerDeploymentName && app != "binder" && app != "podgrouper" {
			continue
		}
		for _, cs := range p.Status.ContainerStatuses {
			state := map[string]any{"restarts": cs.RestartCount}
			if term := cs.LastTerminationState.Terminated; term != nil {
				state["reason"] = term.Reason
				state["terminated_s"] = term.FinishedAt.Unix() - r.start.Unix()
			}
			if cur := cs.State.Running; cur != nil {
				state["started_s"] = cur.StartedAt.Unix() - r.start.Unix()
			}
			components[app] = append(components[app], state)
		}
	}
	d["components"] = components
	return d
}
