// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func stampedPodGroup(stamp time.Time) v2alpha2.PodGroup {
	return v2alpha2.PodGroup{ObjectMeta: metav1.ObjectMeta{
		Annotations: map[string]string{constants.LastStartTimeStamp: stamp.UTC().Format(time.RFC3339)},
	}}
}

func TestPodGroupLatencyDetails(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var podGroups []v2alpha2.PodGroup
	for i := 1; i <= 20; i++ {
		podGroups = append(podGroups, stampedPodGroup(start.Add(time.Duration(i)*time.Second)))
	}

	details := podGroupLatencyDetails(podGroups, referenceFixed(start))

	want := map[string]interface{}{
		"podgroups":                    20,
		"podgroup_latency_p50_seconds": 10.0,
		"podgroup_latency_p95_seconds": 19.0,
		"podgroup_latency_max_seconds": 20.0,
	}
	for key, value := range want {
		if details[key] != value {
			t.Errorf("%s = %v, want %v", key, details[key], value)
		}
	}
}

func TestPodGroupLatencyDetailsClampsNegativeToZero(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	details := podGroupLatencyDetails(
		[]v2alpha2.PodGroup{stampedPodGroup(start.Add(-2 * time.Second))}, referenceFixed(start))
	if details["podgroup_latency_max_seconds"] != 0.0 {
		t.Errorf("max = %v, want 0", details["podgroup_latency_max_seconds"])
	}
}

func TestPodGroupLatencyDetailsOmittedWhenAnyPodGroupIsUnstamped(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	podGroups := []v2alpha2.PodGroup{stampedPodGroup(start.Add(time.Second)), {}}
	if details := podGroupLatencyDetails(podGroups, referenceFixed(start)); details != nil {
		t.Errorf("expected nil for a partial set, got %v", details)
	}
	if details := podGroupLatencyDetails(nil, referenceFixed(start)); details != nil {
		t.Errorf("expected nil for no PodGroups, got %v", details)
	}
}

func TestPodGroupLatencyDetailsUsesCreationReference(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	pg := stampedPodGroup(start.Add(5 * time.Second))
	pg.CreationTimestamp = metav1.NewTime(start.Add(3 * time.Second))
	details := podGroupLatencyDetails([]v2alpha2.PodGroup{pg}, referenceCreation)
	if details["podgroup_latency_p50_seconds"] != 2.0 {
		t.Errorf("p50 = %v, want 2", details["podgroup_latency_p50_seconds"])
	}
}

func TestSampleLatencyDetails(t *testing.T) {
	var samples []time.Duration
	for i := 1; i <= 10; i++ {
		samples = append(samples, time.Duration(i)*time.Second)
	}
	details := sampleLatencyDetails(samples)
	if details["samples"] != 10 || details["sample_latency_p50_seconds"] != 5.0 ||
		details["sample_latency_p95_seconds"] != 10.0 {
		t.Errorf("unexpected details %v", details)
	}
}
