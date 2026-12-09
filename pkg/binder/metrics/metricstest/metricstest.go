// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Package metricstest reads binder metrics from the controller-runtime registry. It is meant for
// tests that check how much a metric changed, and only test code imports it, so it is not built
// into the binder.
package metricstest

import (
	"strings"

	dto "github.com/prometheus/client_model/go"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

// BindRequestsCount returns the value of binder_bind_attempts_total for the given labels.
func BindRequestsCount(result, reason string) float64 {
	m := find("binder_bind_attempts_total", map[string]string{"result": result, "reason": reason})
	return m.GetCounter().GetValue()
}

// BindRetriesCount returns the value of binder_bind_retries_total.
func BindRetriesCount() float64 {
	return find("binder_bind_retries_total", nil).GetCounter().GetValue()
}

// BindRequestToBoundSampleCount returns the number of observations of
// binder_bind_request_bound_duration_seconds.
func BindRequestToBoundSampleCount() uint64 {
	return find("binder_bind_request_bound_duration_seconds", nil).GetHistogram().GetSampleCount()
}

// ReservationPodAllocationSampleCount returns the number of observations of
// binder_reservation_pod_allocation_duration_seconds for the given result.
func ReservationPodAllocationSampleCount(result string) uint64 {
	m := find("binder_reservation_pod_allocation_duration_seconds", map[string]string{"result": result})
	return m.GetHistogram().GetSampleCount()
}

// find returns the series of the binder metric with the given name (without the metrics
// namespace prefix) and labels, or nil when nothing was recorded for it yet. The getters on a nil
// series return zero, which is the value of a series that was never touched.
func find(name string, labels map[string]string) *dto.Metric {
	families, err := ctrlmetrics.Registry.Gather()
	if err != nil {
		panic(err)
	}
	for _, family := range families {
		if !strings.HasSuffix(family.GetName(), "_"+name) {
			continue
		}
		for _, m := range family.GetMetric() {
			if hasLabels(m, labels) {
				return m
			}
		}
	}
	return nil
}

func hasLabels(m *dto.Metric, labels map[string]string) bool {
	if len(m.GetLabel()) != len(labels) {
		return false
	}
	for _, pair := range m.GetLabel() {
		if value, ok := labels[pair.GetName()]; !ok || value != pair.GetValue() {
			return false
		}
	}
	return true
}
