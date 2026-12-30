// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale

import (
	"context"
	"fmt"
	"math"
	"time"

	promapi "github.com/prometheus/client_golang/api"
	promv1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	v1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	testcontext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
)

// Supplement the trace after timing ends. Event delivery is best effort. Record
// only reasons and times, never object names, raw error strings or messages.
func (r *reclaimTrace) afterReclaim(ctx context.Context, tc *testcontext.TestContext, ns string) map[string]any {
	d := r.details(ctx, tc)
	read, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var events v1.EventList
	if err := tc.ControllerClient.List(read, &events, client.InNamespace(ns)); err == nil {
		d["event_first_by_second"] = r.eventTimes(events.Items)
	} else {
		d["event_list_failed"] = true
	}
	// Query the Prometheus installed by setup-scale-test-env.sh. Use a range
	// selector to retain actual scrape times, including a pre-test binder baseline.
	prom, err := promapi.NewClient(promapi.Config{Address: "http://prometheus-operated.monitoring.svc:9090"})
	if err == nil {
		now := time.Now()
		window := int(now.Sub(r.start).Seconds()) + 75
		query := fmt.Sprintf(`{namespace="kai-scheduler",pod=~"(kai-scheduler-default|binder)-.+",__name__=~"(.+_)?((open_session|close_session|action_scheduling|e2e_scheduling)_latency_seconds_(sum|count)|podgroups_scheduled_by_action(_total)?|scenario_search_jobs_total|scenario_search_duration_seconds_sum|binder_bind_attempts_total|binder_bind_retries_total|task_bind_latency_milliseconds_(count|sum))|process_(start_time_seconds|resident_memory_bytes|cpu_seconds_total)"}[%ds]`, window)
		if value, _, e := promv1.NewAPI(prom).Query(read, query, now); e == nil {
			if matrix, ok := value.(model.Matrix); ok {
				d["prometheus"] = r.compactMetrics(matrix)
				return d
			}
		}
	}
	d["metrics_read_failed"] = true
	return d
}

func (r *reclaimTrace) eventTimes(events []v1.Event) map[string]map[int64]int {
	counts := map[string]map[int64]int{}
	for i := range events {
		e := &events[i]
		switch e.Reason {
		case "Scheduled", "Pipelined", "BindingError", "Bound", "FailedBinding", "FailedScheduling", "Unschedulable":
		default:
			continue
		}
		t := e.FirstTimestamp.Time
		if t.IsZero() {
			t = e.EventTime.Time
		}
		if t.IsZero() {
			t = e.CreationTimestamp.Time
		}
		if counts[e.Reason] == nil {
			counts[e.Reason] = map[int64]int{}
		}
		counts[e.Reason][t.Unix()-r.start.Unix()]++
	}
	return counts
}

type reclaimSeries struct {
	Metric string            `json:"metric"`
	Labels map[string]string `json:"labels"`
	Values map[int64]float64 `json:"values"`
}

func (r *reclaimTrace) compactMetrics(matrix model.Matrix) []reclaimSeries {
	series := []reclaimSeries{}
	for _, stream := range matrix {
		s := reclaimSeries{Metric: string(stream.Metric[model.MetricNameLabel]), Labels: map[string]string{}, Values: map[int64]float64{}}
		for _, key := range []string{"action", "generator", "result", "reason", "reduced_budget"} {
			if v := stream.Metric[model.LabelName(key)]; v != "" {
				s.Labels[key] = string(v)
			}
		}
		for _, p := range stream.Values {
			v := float64(p.Value)
			if math.IsInf(v, 0) || math.IsNaN(v) {
				continue
			}
			s.Values[p.Timestamp.Unix()-r.start.Unix()] = v
		}
		if len(s.Values) > 0 {
			series = append(series, s)
		}
	}
	return series
}
