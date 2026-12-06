// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package contractcheck

import (
	"math"
	"testing"
)

func performanceExample() PerformanceSeries {
	return PerformanceSeries{Workload: "gang", Configuration: "default", Budget: "unlimited", Host: "same-host",
		Samples: []PerformanceSample{{100, 100, 10}, {100, 100, 10}, {10000, 10000, 1000}}}
}

func TestPerformanceReviewUsesMedianAndStrictThreshold(t *testing.T) {
	baseline := performanceExample()
	replacement := baseline
	replacement.Samples = []PerformanceSample{{110, 110, 100}, {110, 110, 100}, {99999, 99999, 100}}
	review, err := ComparePerformance(baseline, replacement)
	if err != nil || review.Required() || review.Replacement.Allocations != 100 {
		t.Fatalf("exact 10%% is not over threshold; allocations informational: %+v %v", review, err)
	}
	replacement.Samples[0].Nanoseconds, replacement.Samples[1].Nanoseconds = 111, 111
	review, err = ComparePerformance(baseline, replacement)
	if err != nil || !review.RuntimeRegression || review.BytesRegression {
		t.Fatalf("runtime-only review trigger: %+v %v", review, err)
	}
	replacement.Samples[0].AllocatedBytes, replacement.Samples[1].AllocatedBytes = 111, 111
	review, err = ComparePerformance(baseline, replacement)
	if err != nil || !review.BytesRegression {
		t.Fatalf("memory review trigger: %+v %v", review, err)
	}
}

func TestPerformanceReviewRejectsIncomparableOrInvalidRuns(t *testing.T) {
	baseline := performanceExample()
	for _, mutate := range []func(*PerformanceSeries){
		func(s *PerformanceSeries) { s.Workload = "other" },
		func(s *PerformanceSeries) { s.Configuration = "other" },
		func(s *PerformanceSeries) { s.Budget = "other" },
		func(s *PerformanceSeries) { s.Host = "other" },
		func(s *PerformanceSeries) { s.Samples = s.Samples[:1] },
		func(s *PerformanceSeries) { s.Samples = []PerformanceSample{{0, 1, 1}, {1, 1, 1}} },
		func(s *PerformanceSeries) { s.Samples = []PerformanceSample{{1, -1, 1}, {1, 1, 1}} },
	} {
		candidate := performanceExample()
		mutate(&candidate)
		if _, err := ComparePerformance(baseline, candidate); err == nil {
			t.Fatal("accepted incomparable/invalid run")
		}
	}
	baseline.Workload = ""
	if _, err := ComparePerformance(baseline, performanceExample()); err == nil {
		t.Fatal("accepted missing reference identity")
	}
}

func TestPerformanceMedianDoesNotOverflow(t *testing.T) {
	series := performanceExample()
	series.Samples = []PerformanceSample{{math.MaxInt64, 0, 0}, {math.MaxInt64, 0, 0}}
	review, err := ComparePerformance(series, series)
	if err != nil || review.Required() || review.Baseline.Nanoseconds <= 0 {
		t.Fatalf("overflow in even-sized median: %+v %v", review, err)
	}
}
