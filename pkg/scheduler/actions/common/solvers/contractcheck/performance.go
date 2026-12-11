// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package contractcheck

import (
	"fmt"
	"slices"
)

// PerformanceSample records one comparable benchmark run, not per-job latency.
type PerformanceSample struct {
	Nanoseconds, AllocatedBytes, Allocations int64
}

// PerformanceSeries must have the same measurement boundary, workload, config,
// budget and host identity on both sides. These keys are caller attestations.
type PerformanceSeries struct {
	Workload, Configuration, Budget, Host string
	Samples                               []PerformanceSample
}

type PerformanceMedians struct {
	Nanoseconds, AllocatedBytes, Allocations float64
}

// PerformanceReview is separate from validity, coverage and solution quality.
// A trigger requires investigation, not automatic rejection or an allowed trade.
type PerformanceReview struct {
	Baseline, Replacement              PerformanceMedians
	RuntimeRegression, BytesRegression bool
}

func (r PerformanceReview) Required() bool { return r.RuntimeRegression || r.BytesRegression }

// ComparePerformance applies the user-approved provisional >10% median trigger.
// Repeated samples alone do not establish host stability or statistical confidence.
func ComparePerformance(baseline, replacement PerformanceSeries) (PerformanceReview, error) {
	if baseline.Workload == "" || baseline.Configuration == "" || baseline.Budget == "" || baseline.Host == "" {
		return PerformanceReview{}, fmt.Errorf("performance comparison lacks workload/configuration/budget/host identity")
	}
	if baseline.Workload != replacement.Workload || baseline.Configuration != replacement.Configuration ||
		baseline.Budget != replacement.Budget || baseline.Host != replacement.Host {
		return PerformanceReview{}, fmt.Errorf("performance series are not comparable")
	}
	left, err := performanceMedians(baseline.Samples)
	if err != nil {
		return PerformanceReview{}, fmt.Errorf("baseline: %w", err)
	}
	right, err := performanceMedians(replacement.Samples)
	if err != nil {
		return PerformanceReview{}, fmt.Errorf("replacement: %w", err)
	}
	return PerformanceReview{
		Baseline: left, Replacement: right,
		RuntimeRegression: right.Nanoseconds > left.Nanoseconds*1.1,
		BytesRegression:   right.AllocatedBytes > left.AllocatedBytes*1.1,
	}, nil
}

func performanceMedians(samples []PerformanceSample) (PerformanceMedians, error) {
	if len(samples) < 2 {
		return PerformanceMedians{}, fmt.Errorf("repeated benchmark samples required")
	}
	times, bytes, allocations := make([]int64, len(samples)), make([]int64, len(samples)), make([]int64, len(samples))
	for i, sample := range samples {
		if sample.Nanoseconds <= 0 || sample.AllocatedBytes < 0 || sample.Allocations < 0 {
			return PerformanceMedians{}, fmt.Errorf("invalid benchmark sample")
		}
		times[i], bytes[i], allocations[i] = sample.Nanoseconds, sample.AllocatedBytes, sample.Allocations
	}
	median := func(values []int64) float64 {
		slices.Sort(values)
		mid := len(values) / 2
		if len(values)%2 == 1 {
			return float64(values[mid])
		}
		return float64(values[mid-1])/2 + float64(values[mid])/2
	}
	return PerformanceMedians{median(times), median(bytes), median(allocations)}, nil
}
