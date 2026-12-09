// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	deferredActions    *prometheus.CounterVec
	deferredQueueDepth prometheus.Gauge
	deferredWorkers    prometheus.Gauge
	deferredLatency    *prometheus.HistogramVec
)

func initDeferredMetrics(namespace string) {
	deferredActions = promauto.NewCounterVec(prometheus.CounterOpts{Namespace: namespace, Name: "session_actions_total", Help: "Deferred action outcomes and API retries."}, []string{"kind", "action", "outcome"})
	deferredQueueDepth = promauto.NewGauge(prometheus.GaugeOpts{Namespace: namespace, Name: "session_action_queue_depth", Help: "Number of surviving session API effects awaiting dispatch."})
	deferredWorkers = promauto.NewGauge(prometheus.GaugeOpts{Namespace: namespace, Name: "session_action_workers", Help: "Session API worker count."})
	deferredLatency = promauto.NewHistogramVec(prometheus.HistogramOpts{Namespace: namespace, Name: "session_action_duration_seconds", Help: "Deferred action queue, API and drain latency.", Buckets: prometheus.DefBuckets}, []string{"kind", "action", "stage"})
}

func CurrentAction() string { return currentAction }
func RecordSessionAction(kind, action, outcome string) {
	deferredActions.WithLabelValues(kind, action, outcome).Inc()
}
func SetSessionActionQueue(depth, workers int) {
	deferredQueueDepth.Set(float64(depth))
	deferredWorkers.Set(float64(workers))
}
func ObserveSessionActionDuration(kind, action, stage string, started time.Time) {
	deferredLatency.WithLabelValues(kind, action, stage).Observe(time.Since(started).Seconds())
}
