// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package metrics

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/metrics/metricstest"
	"github.com/kai-scheduler/api/constants"
)

func TestBinderMetricsAreServedOnTheControllerRuntimeRegistry(t *testing.T) {
	RecordBindRequest(ResultFailed, ReasonBindFailed)
	IncBindRetries()
	ObserveBindRequestToBound(time.Second)
	ObserveReservationPodAllocation(ReservationTimeout, time.Minute)

	families, err := ctrlmetrics.Registry.Gather()
	require.NoError(t, err)
	names := map[string]bool{}
	for _, family := range families {
		names[family.GetName()] = true
	}

	for _, name := range []string{
		"kai_binder_bind_attempts_total",
		"kai_binder_bind_retries_total",
		"kai_binder_bind_request_bound_duration_seconds",
		"kai_binder_reservation_pod_allocation_duration_seconds",
	} {
		assert.True(t, names[name], "metric %s is not registered", name)
	}
}

func TestBinderMetricsRecordValues(t *testing.T) {
	requestsBefore := metricstest.BindRequestsCount(ResultSucceeded, ReasonAlreadyBound)
	retriesBefore := metricstest.BindRetriesCount()
	toBoundBefore := metricstest.BindRequestToBoundSampleCount()
	allocatedBefore := metricstest.ReservationPodAllocationSampleCount(ReservationAllocated)
	errorBefore := metricstest.ReservationPodAllocationSampleCount(ReservationError)

	RecordBindRequest(ResultSucceeded, ReasonAlreadyBound)
	RecordBindRequest(ResultSucceeded, ReasonAlreadyBound)
	IncBindRetries()
	ObserveBindRequestToBound(30 * time.Millisecond)
	ObserveReservationPodAllocation(ReservationAllocated, 2*time.Second)

	assert.Equal(t, requestsBefore+2, metricstest.BindRequestsCount(ResultSucceeded, ReasonAlreadyBound))
	assert.Equal(t, retriesBefore+1, metricstest.BindRetriesCount())
	assert.Equal(t, toBoundBefore+1, metricstest.BindRequestToBoundSampleCount())
	assert.Equal(t, allocatedBefore+1, metricstest.ReservationPodAllocationSampleCount(ReservationAllocated))
	assert.Equal(t, errorBefore, metricstest.ReservationPodAllocationSampleCount(ReservationError))
}

func TestInitMetricsUsesTheGivenNamespace(t *testing.T) {
	InitMetrics("custom")
	t.Cleanup(func() { InitMetrics(constants.DefaultMetricsNamespace) })

	RecordBindRequest(ResultSucceeded, ReasonBound)

	families, err := ctrlmetrics.Registry.Gather()
	require.NoError(t, err)
	names := map[string]bool{}
	for _, family := range families {
		names[family.GetName()] = true
	}
	assert.True(t, names["custom_binder_bind_attempts_total"])
	assert.False(t, names["kai_binder_bind_attempts_total"])
}
