// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale

import (
	"context"
	"math"
	"sort"
	"time"

	. "github.com/onsi/ginkgo/v2"
	runtimeClient "sigs.k8s.io/controller-runtime/pkg/client"

	testcontext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd/queue"
	"github.com/kai-scheduler/api/constants"
	v2 "github.com/kai-scheduler/api/scheduling/v2"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

const podGroupStampWait = 2 * time.Minute

// podGroupReference returns the instant a PodGroup's latency is measured from.
type podGroupReference func(pg *v2alpha2.PodGroup) time.Time

// referenceFixed measures every PodGroup from the same instant (scheduler disabled while submitting).
func referenceFixed(t time.Time) podGroupReference {
	return func(*v2alpha2.PodGroup) time.Time { return t }
}

// referenceCreation measures each PodGroup from its own creation (scheduler running while submitting).
func referenceCreation(pg *v2alpha2.PodGroup) time.Time { return pg.CreationTimestamp.Time }

// podGroupLatencyDetails returns podgroups and p50/p95/max latency in seconds, taken from the scheduler's
// last-start-timestamp annotation (1s resolution). Negative values (clock skew) are clamped to 0. It returns nil unless
// every PodGroup is stamped, so a result is never computed from a partial set.
func podGroupLatencyDetails(podGroups []v2alpha2.PodGroup, reference podGroupReference) map[string]interface{} {
	if len(podGroups) == 0 {
		return nil
	}
	latencies := make([]float64, 0, len(podGroups))
	unclampedMin := math.Inf(1)
	for i := range podGroups {
		stamp, err := time.Parse(time.RFC3339, podGroups[i].Annotations[constants.LastStartTimeStamp])
		if err != nil {
			return nil
		}
		raw := stamp.Sub(reference(&podGroups[i])).Seconds()
		unclampedMin = math.Min(unclampedMin, raw)
		latencies = append(latencies, math.Max(raw, 0))
	}
	if unclampedMin < 0 {
		GinkgoLogr.Info("PodGroup latency clamped to 0, runner and scheduler clocks may differ",
			"unclampedMinSeconds", unclampedMin)
	}
	sort.Float64s(latencies)
	return map[string]interface{}{
		"podgroups":                    len(latencies),
		"podgroup_latency_p50_seconds": percentile(latencies, 50),
		"podgroup_latency_p95_seconds": percentile(latencies, 95),
		"podgroup_latency_max_seconds": latencies[len(latencies)-1],
	}
}

// sampleLatencyDetails summarises per-sample durations of the sample-based tests.
func sampleLatencyDetails(samples []time.Duration) map[string]interface{} {
	seconds := make([]float64, len(samples))
	for i, sample := range samples {
		seconds[i] = sample.Seconds()
	}
	sort.Float64s(seconds)
	return map[string]interface{}{
		"samples":                    len(seconds),
		"sample_latency_p50_seconds": percentile(seconds, 50),
		"sample_latency_p95_seconds": percentile(seconds, 95),
	}
}

// measurePodGroupLatency waits (bounded) until all expected PodGroups of testQueue, narrowed by extra list options,
// carry the scheduler's start stamp (it is written asynchronously), then lists once and reports latency.
// On timeout it logs and returns nil: the fields are omitted rather than reported partially.
func measurePodGroupLatency(
	ctx context.Context, testCtx *testcontext.TestContext, testQueue *v2.Queue, expected int,
	reference podGroupReference, extra ...runtimeClient.ListOption,
) map[string]interface{} {
	opts := append([]runtimeClient.ListOption{
		runtimeClient.InNamespace(queue.GetConnectedNamespaceToQueue(testQueue)),
	}, extra...)

	deadline := time.Now().Add(podGroupStampWait)
	for {
		list := &v2alpha2.PodGroupList{}
		err := testCtx.ControllerClient.List(ctx, list, opts...)
		var measured []v2alpha2.PodGroup
		if err == nil {
			for _, pg := range list.Items {
				if pg.Spec.Queue == testQueue.Name {
					measured = append(measured, pg)
				}
			}
		}
		if trace := currentReclaim.Load(); trace != nil && trace.queue == testQueue.Name {
			trace.poll(measured, err)
		}
		if err == nil {
			if len(measured) == expected {
				if details := podGroupLatencyDetails(measured, reference); details != nil {
					return details
				}
			}
		}
		if time.Now().After(deadline) {
			GinkgoLogr.Info("PodGroup latency omitted: not all PodGroups were stamped in time",
				"queue", testQueue.Name, "expected", expected)
			return nil
		}
		time.Sleep(podsPollIntervalSeconds * time.Second)
	}
}

// mergeDetails adds extra fields into details and returns details. Nil extra is a no-op.
func mergeDetails(details, extra map[string]interface{}) map[string]interface{} {
	for key, value := range extra {
		details[key] = value
	}
	return details
}
