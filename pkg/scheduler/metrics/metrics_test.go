// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package metrics

import (
	"fmt"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/utils/ptr"

	commonconstants "github.com/kai-scheduler/api/constants"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

// TestQueueLabels exercises the three queue identification labels emitted on
// scheduler queue metrics. The interesting case is a queue whose Spec.DisplayName
// differs from metadata.name: queue_name carries the legacy display-name-fallback
// value, while queue_metadata_name and queue_display_name disambiguate it.
func TestQueueLabels(t *testing.T) {
	cases := []struct {
		name              string
		queueName         string
		queueMetadataName string
		queueDisplayName  string
	}{
		{
			name:              "displayName set and different from metadata.name",
			queueName:         "Research Team A",
			queueMetadataName: "research-team-a",
			queueDisplayName:  "Research Team A",
		},
		{
			name:              "displayName unset falls back to metadata.name",
			queueName:         "research-team-a",
			queueMetadataName: "research-team-a",
			queueDisplayName:  "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			UpdateQueueFairShare(tc.queueName, tc.queueMetadataName, tc.queueDisplayName, 1.5, 2.5, 3)
			UpdateQueueUsage(tc.queueName, tc.queueMetadataName, tc.queueDisplayName, 0.5, 1.0, 2)

			labels := prometheus.Labels{
				"queue_name":          tc.queueName,
				"queue_metadata_name": tc.queueMetadataName,
				"queue_display_name":  tc.queueDisplayName,
			}

			assertGauge(t, queueFairShareCPU, labels, 1.5)
			assertGauge(t, queueFairShareMemory, labels, 2.5)
			assertGauge(t, queueFairShareGPU, labels, 3)
			assertGauge(t, queueCPUUsage, labels, 0.5)
			assertGauge(t, queueMemoryUsage, labels, 1.0)
			assertGauge(t, queueGPUUsage, labels, 2)

			ResetQueueFairShare()
			ResetQueueUsage()
		})
	}
}

func TestPodGroupEvictionMetricLifecycle(t *testing.T) {
	tag := fmt.Sprintf("%s-%d", t.Name(), time.Now().UnixNano())
	podGroup := &enginev2alpha2.PodGroup{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pg-" + tag,
			Namespace: "ns-" + tag,
			Labels:    map[string]string{"node-pool": "gpu"},
			Annotations: map[string]string{
				commonconstants.TopOwnerMetadataKey: "group: jobset.x-k8s.io\nkind: JobSet\nname: train-x\nuid: owner-uid\n",
			},
		},
		Spec: enginev2alpha2.PodGroupSpec{
			SubGroups: []enginev2alpha2.SubGroup{
				{Name: "pipeline", MinSubGroup: ptr.To(int32(2))},
				{Name: "prefill", Parent: ptr.To("pipeline"), MinMember: ptr.To(int32(1))},
				{Name: "decode", Parent: ptr.To("pipeline"), MinMember: ptr.To(int32(1))},
			},
		},
		Status: enginev2alpha2.PodGroupStatus{
			ResourcesStatus: enginev2alpha2.PodGroupResourcesStatus{
				Allocated: v1.ResourceList{
					commonconstants.NvidiaGpuResource: resource.MustParse("1"),
				},
			},
		},
	}
	evictionActionNames := []string{"preempt"}
	partition := labels.Everything()

	InitPodGroupEvictionMetrics(podGroup, partition, "node-pool", evictionActionNames)
	require.Equal(t, 2, countMetricsForPodGroup(t, "pod_group_evicted_pods_total", podGroup))
	require.Equal(t, 1, countMetricsForPodGroup(t, "pod_group_eviction_events_total", podGroup))
	require.Zero(t, metricValueForLabels(t, "pod_group_evicted_pods_total", map[string]string{
		"podgroup":  podGroup.Name,
		"namespace": podGroup.Namespace,
		"action":    "preempt",
		"subgroup":  "prefill",
	}))

	IncPodGroupEvictedPods(podGroup, "gpu", "preempt", "prefill")
	InitPodGroupEvictionMetrics(podGroup, partition, "node-pool", evictionActionNames)
	require.Equal(t, float64(1), metricValueForLabels(t, "pod_group_evicted_pods_total", map[string]string{
		"podgroup":  podGroup.Name,
		"namespace": podGroup.Namespace,
		"action":    "preempt",
		"subgroup":  "prefill",
	}))

	oldPodGroup := podGroup.DeepCopy()
	podGroup.Spec.SubGroups = append(podGroup.Spec.SubGroups,
		enginev2alpha2.SubGroup{Name: "postprocessor", Parent: ptr.To("pipeline"), MinMember: ptr.To(int32(1))})
	InitPodGroupEvictionMetricsOnUpdate(oldPodGroup, podGroup, partition, "node-pool", evictionActionNames)
	require.Equal(t, 3, countMetricsForPodGroup(t, "pod_group_evicted_pods_total", podGroup))
	require.Equal(t, float64(1), metricValueForLabels(t, "pod_group_evicted_pods_total", map[string]string{
		"podgroup":  podGroup.Name,
		"namespace": podGroup.Namespace,
		"action":    "preempt",
		"subgroup":  "prefill",
	}))

	DeletePodGroupEvictionMetrics(podGroup, partition, "node-pool", evictionActionNames)
	require.Zero(t, countMetricsForPodGroup(t, "pod_group_evicted_pods_total", podGroup))
	require.Zero(t, countMetricsForPodGroup(t, "pod_group_eviction_events_total", podGroup))
}

func TestPodGroupEvictionMetricsSkipOtherPartitions(t *testing.T) {
	partition := labels.SelectorFromSet(map[string]string{"node-pool": "gpu-a"})
	tag := fmt.Sprintf("%d", time.Now().UnixNano())
	foreignPodGroup := &enginev2alpha2.PodGroup{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "foreign-" + tag,
			Namespace: "ns-" + tag,
			Labels:    map[string]string{"node-pool": "gpu-b"},
		},
		Status: enginev2alpha2.PodGroupStatus{
			ResourcesStatus: enginev2alpha2.PodGroupResourcesStatus{
				Allocated: v1.ResourceList{
					commonconstants.NvidiaGpuResource: resource.MustParse("1"),
				},
			},
		},
	}

	InitPodGroupEvictionMetrics(foreignPodGroup, partition, "node-pool", []string{"preempt"})
	InitPodGroupEvictionMetricsOnUpdate(foreignPodGroup.DeepCopy(), foreignPodGroup, partition, "node-pool", []string{"preempt"})
	DeletePodGroupEvictionMetrics(foreignPodGroup, partition, "node-pool", []string{"preempt"})
	require.Zero(t, countMetricsForPodGroup(t, "pod_group_evicted_pods_total", foreignPodGroup))
	require.Zero(t, countMetricsForPodGroup(t, "pod_group_eviction_events_total", foreignPodGroup))

	localPodGroup := foreignPodGroup.DeepCopy()
	localPodGroup.Name = "local-" + tag
	localPodGroup.Labels["node-pool"] = "gpu-a"
	InitPodGroupEvictionMetrics(localPodGroup, partition, "node-pool", []string{"preempt"})
	require.Equal(t, 1, countMetricsForPodGroup(t, "pod_group_evicted_pods_total", localPodGroup))
	require.Equal(t, 1, countMetricsForPodGroup(t, "pod_group_eviction_events_total", localPodGroup))
	DeletePodGroupEvictionMetrics(localPodGroup, partition, "node-pool", []string{"preempt"})
}

func TestPodGroupEvictionMetricsSkipPendingPodGroups(t *testing.T) {
	partition := labels.Everything()
	tag := fmt.Sprintf("%d", time.Now().UnixNano())
	pending := &enginev2alpha2.PodGroup{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pending-" + tag,
			Namespace: "ns-" + tag,
			Labels:    map[string]string{"node-pool": "gpu"},
		},
	}

	InitPodGroupEvictionMetrics(pending, partition, "node-pool", []string{"preempt"})
	InitPodGroupEvictionMetricsOnUpdate(pending.DeepCopy(), pending, partition, "node-pool", []string{"preempt"})
	require.Zero(t, countMetricsForPodGroup(t, "pod_group_evicted_pods_total", pending))
	require.Zero(t, countMetricsForPodGroup(t, "pod_group_eviction_events_total", pending))

	allocated := pending.DeepCopy()
	allocated.Status.ResourcesStatus.Allocated = v1.ResourceList{
		commonconstants.NvidiaGpuResource: resource.MustParse("1"),
	}
	InitPodGroupEvictionMetricsOnUpdate(pending, allocated, partition, "node-pool", []string{"preempt"})
	require.Equal(t, 1, countMetricsForPodGroup(t, "pod_group_evicted_pods_total", allocated))
	require.Equal(t, 1, countMetricsForPodGroup(t, "pod_group_eviction_events_total", allocated))
	DeletePodGroupEvictionMetrics(allocated, partition, "node-pool", []string{"preempt"})
}

func TestPodGroupEvictionMetricsDeleteRemovedSubgroup(t *testing.T) {
	tag := fmt.Sprintf("%d", time.Now().UnixNano())
	podGroup := &enginev2alpha2.PodGroup{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pg-" + tag,
			Namespace: "ns-" + tag,
			Labels:    map[string]string{"node-pool": "gpu"},
		},
		Spec: enginev2alpha2.PodGroupSpec{
			SubGroups: []enginev2alpha2.SubGroup{
				{Name: "prefill", MinMember: ptr.To(int32(1))},
				{Name: "decode", MinMember: ptr.To(int32(1))},
			},
		},
		Status: enginev2alpha2.PodGroupStatus{
			ResourcesStatus: enginev2alpha2.PodGroupResourcesStatus{
				Allocated: v1.ResourceList{
					commonconstants.NvidiaGpuResource: resource.MustParse("1"),
				},
			},
		},
	}
	partition := labels.Everything()
	actions := []string{"preempt", "reclaim"}

	InitPodGroupEvictionMetrics(podGroup, partition, "node-pool", actions)
	require.Equal(t, 4, countMetricsForPodGroup(t, "pod_group_evicted_pods_total", podGroup))
	require.Equal(t, 2, countMetricsForPodGroup(t, "pod_group_eviction_events_total", podGroup))

	oldPodGroup := podGroup.DeepCopy()
	podGroup.Spec.SubGroups = []enginev2alpha2.SubGroup{
		{Name: "prefill", MinMember: ptr.To(int32(1))},
	}
	InitPodGroupEvictionMetricsOnUpdate(oldPodGroup, podGroup, partition, "node-pool", actions)
	require.Equal(t, 2, countMetricsForPodGroup(t, "pod_group_evicted_pods_total", podGroup))
	require.Equal(t, 2, countMetricsForPodGroup(t, "pod_group_eviction_events_total", podGroup))

	DeletePodGroupEvictionMetrics(podGroup, partition, "node-pool", actions)
	require.Zero(t, countMetricsForPodGroup(t, "pod_group_evicted_pods_total", podGroup))
	require.Zero(t, countMetricsForPodGroup(t, "pod_group_eviction_events_total", podGroup))
}

func countMetricsForPodGroup(t *testing.T, familyName string, podGroup *enginev2alpha2.PodGroup) int {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	count := 0
	for _, family := range families {
		if family.GetName() != familyName {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := labelsForMetric(metric)
			if labels["podgroup"] == podGroup.Name && labels["namespace"] == podGroup.Namespace {
				count++
			}
		}
	}
	return count
}

func metricValueForLabels(t *testing.T, familyName string, expected map[string]string) float64 {
	t.Helper()
	family := metricFamily(t, familyName)
	for _, metric := range family.GetMetric() {
		labels := labelsForMetric(metric)
		matches := true
		for name, value := range expected {
			if labels[name] != value {
				matches = false
				break
			}
		}
		if matches {
			return metric.GetCounter().GetValue()
		}
	}
	t.Fatalf("metric %s with labels %v not found", familyName, expected)
	return 0
}

func metricFamily(t *testing.T, name string) *dto.MetricFamily {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() == name {
			return family
		}
	}
	t.Fatalf("metric family %s not found", name)
	return nil
}

func labelsForMetric(metric *dto.Metric) map[string]string {
	labels := map[string]string{}
	for _, pair := range metric.GetLabel() {
		labels[pair.GetName()] = pair.GetValue()
	}
	return labels
}

func TestScenarioSearchMetricWrappersUseExpectedLabels(t *testing.T) {
	jobsLabels := map[string]string{
		"action":         "test-action-jobs",
		"result":         "solved",
		"reduced_budget": "true",
	}
	actionExhaustedLabels := map[string]string{
		"action": "test-action-exhausted",
	}
	scenariosLabels := map[string]string{
		"action":    "test-action-scenarios",
		"generator": "test-generator-labels",
		"state":     "emitted",
	}
	jobsBefore := counterValueOrZero(t, "scenario_search_jobs_total", jobsLabels)
	actionExhaustedBefore := counterValueOrZero(
		t, "scenario_search_action_budget_exhausted_total", actionExhaustedLabels,
	)
	scenariosBefore := counterValueOrZero(t, "scenario_search_scenarios_total", scenariosLabels)

	IncScenarioSearchJobs("test-action-jobs", "solved", true)
	IncScenarioSearchActionBudgetExhausted("test-action-exhausted")
	IncScenarioSearchScenario("test-action-scenarios", "test-generator-labels", "emitted")

	require.Equal(t, jobsBefore+1, counterValue(t, "scenario_search_jobs_total", jobsLabels))
	require.Equal(t, actionExhaustedBefore+1, counterValue(
		t, "scenario_search_action_budget_exhausted_total", actionExhaustedLabels,
	))
	require.Equal(t, scenariosBefore+1, counterValue(t, "scenario_search_scenarios_total", scenariosLabels))
}

func TestPodGroupTimeToFirstAllocationObservesSecondsPerQueue(t *testing.T) {
	labels := map[string]string{
		"queue_name":          "Research Team A",
		"queue_metadata_name": "research-team-a",
		"queue_display_name":  "Research Team A",
	}
	countBefore, sumBefore := histogramSnapshot(t, "pod_group_time_to_first_allocation_seconds", labels)

	ObservePodGroupTimeToFirstAllocation("Research Team A", "research-team-a", "Research Team A", 90*time.Second)

	countAfter, sumAfter := histogramSnapshot(t, "pod_group_time_to_first_allocation_seconds", labels)
	require.Equal(t, countBefore+1, countAfter)
	require.InEpsilon(t, sumBefore+90, sumAfter, 0.000001)
}

func TestScenarioSearchDurationMetricObservesSeconds(t *testing.T) {
	labels := map[string]string{
		"action":    "test-action-duration",
		"generator": "test-generator-duration",
		"result":    "generators_exhausted",
	}
	countBefore, sumBefore := histogramSnapshot(t, "scenario_search_duration_seconds", labels)

	ObserveScenarioSearchDuration(
		"test-action-duration", "test-generator-duration", "generators_exhausted", 2500*time.Millisecond,
	)

	countAfter, sumAfter := histogramSnapshot(t, "scenario_search_duration_seconds", labels)

	require.Equal(t, countBefore+1, countAfter)
	require.InEpsilon(t, sumBefore+2.5, sumAfter, 0.000001)
}

func TestUpdateActionDurationObservesHistogramAndSetsGauge(t *testing.T) {
	labels := map[string]string{"action": "test-action-latency"}
	countBefore, sumBefore := histogramSnapshot(t, "action_scheduling_latency_seconds", labels)

	UpdateActionDuration("test-action-latency", 1500*time.Millisecond)
	UpdateActionDuration("test-action-latency", 250*time.Millisecond)

	countAfter, sumAfter := histogramSnapshot(t, "action_scheduling_latency_seconds", labels)
	require.Equal(t, countBefore+2, countAfter)
	require.InEpsilon(t, sumBefore+1.75, sumAfter, 0.000001)
	require.Equal(t, 250.0, gaugeValue(t, "action_scheduling_latency_milliseconds", labels))
}

func TestUpdatePluginDurationObservesHistogramAndSetsGauge(t *testing.T) {
	labels := map[string]string{"plugin": "test-plugin-latency", "OnSession": OnSessionOpen}
	countBefore, sumBefore := histogramSnapshot(t, "plugin_scheduling_latency_seconds", labels)

	UpdatePluginDuration("test-plugin-latency", OnSessionOpen, 40*time.Millisecond)

	countAfter, sumAfter := histogramSnapshot(t, "plugin_scheduling_latency_seconds", labels)
	require.Equal(t, countBefore+1, countAfter)
	require.InEpsilon(t, sumBefore+0.04, sumAfter, 0.000001)
	require.Equal(t, 40.0, gaugeValue(t, "plugin_scheduling_latency_milliseconds", labels))
}

func TestSessionAndE2eDurationsObserveHistograms(t *testing.T) {
	for _, tc := range []struct {
		name   string
		update func(time.Time)
	}{
		{"e2e_scheduling_latency_seconds", UpdateE2eDuration},
		{"open_session_latency_seconds", UpdateOpenSessionDuration},
		{"close_session_latency_seconds", UpdateCloseSessionDuration},
	} {
		t.Run(tc.name, func(t *testing.T) {
			countBefore, sumBefore := histogramSnapshot(t, tc.name, nil)

			tc.update(time.Now().Add(-2 * time.Second))

			countAfter, sumAfter := histogramSnapshot(t, tc.name, nil)
			require.Equal(t, countBefore+1, countAfter)
			require.GreaterOrEqual(t, sumAfter-sumBefore, 2.0)
		})
	}
}

func TestScenarioSearchConfiguredBudgetMetricsAcceptUnlimitedZero(t *testing.T) {
	SetScenarioSearchActionBudget("test-action-zero-budget", 0)
	SetScenarioSearchJobBudget(0)
	SetScenarioSearchGeneratorBudget("test-generator-zero-budget", 0)

	require.Equal(t, 0.0, gaugeValue(t, "scenario_search_action_budget_configured_seconds", map[string]string{
		"action": "test-action-zero-budget",
	}))
	require.Equal(t, 0.0, gaugeValue(t, "scenario_search_job_budget_configured_seconds", nil))
	require.Equal(t, 0.0, gaugeValue(t, "scenario_search_generator_budget_configured_seconds", map[string]string{
		"generator": "test-generator-zero-budget",
	}))
}

type gaugeCheck struct {
	gauge  *prometheus.GaugeVec
	labels prometheus.Labels
	want   float64
}

func TestGPULedgerMetrics(t *testing.T) {
	t.Cleanup(ResetGPULedger)

	cases := []struct {
		name   string
		update func()
		checks []gaugeCheck
	}{
		{
			name: "node GPU counts",
			update: func() {
				UpdateNodeGPUs("node-a", "pool-a", 4, 1, 1)
			},
			checks: []gaugeCheck{
				{gauge: nodeGPUsAllocatable, labels: prometheus.Labels{"node": "node-a", "nodepool": "pool-a"}, want: 4},
				{gauge: nodeGPUsAllocated, labels: prometheus.Labels{"node": "node-a", "nodepool": "pool-a", "mode": "whole"}, want: 1},
				{gauge: nodeGPUsAllocated, labels: prometheus.Labels{"node": "node-a", "nodepool": "pool-a", "mode": "fractional"}, want: 1},
				{gauge: nodeGPUsFree, labels: prometheus.Labels{"node": "node-a", "nodepool": "pool-a"}, want: 2},
			},
		},
		{
			name: "node free GPUs floor at zero",
			update: func() {
				UpdateNodeGPUs("node-b", "pool-a", 1, 2, 1)
			},
			checks: []gaugeCheck{
				{gauge: nodeGPUsAllocatable, labels: prometheus.Labels{"node": "node-b", "nodepool": "pool-a"}, want: 1},
				{gauge: nodeGPUsAllocated, labels: prometheus.Labels{"node": "node-b", "nodepool": "pool-a", "mode": "whole"}, want: 2},
				{gauge: nodeGPUsAllocated, labels: prometheus.Labels{"node": "node-b", "nodepool": "pool-a", "mode": "fractional"}, want: 1},
				{gauge: nodeGPUsFree, labels: prometheus.Labels{"node": "node-b", "nodepool": "pool-a"}, want: 0},
			},
		},
		{
			name: "node GPU memory capacity",
			update: func() {
				UpdateNodeGPUMemoryCapacity("node-c", "pool-c", 17179869184)
			},
			checks: []gaugeCheck{
				{gauge: nodeGPUMemoryCapacityBytes, labels: prometheus.Labels{"node": "node-c", "nodepool": "pool-c"}, want: 17179869184},
			},
		},
		{
			name: "shared GPU memory split",
			update: func() {
				UpdateGPUMemory("node-d", "pool-d", "GPU-d", 21474836480, 5368709120)
			},
			checks: []gaugeCheck{
				{gauge: gpuMemoryCapacityBytes, labels: prometheus.Labels{"node": "node-d", "nodepool": "pool-d", "gpu_uuid": "GPU-d"}, want: 21474836480},
				{gauge: gpuMemoryAllocatedBytes, labels: prometheus.Labels{"node": "node-d", "nodepool": "pool-d", "gpu_uuid": "GPU-d"}, want: 5368709120},
				{gauge: gpuMemoryFreeBytes, labels: prometheus.Labels{"node": "node-d", "nodepool": "pool-d", "gpu_uuid": "GPU-d"}, want: 16106127360},
			},
		},
		{
			name: "shared GPU free memory floors at zero",
			update: func() {
				UpdateGPUMemory("node-e", "pool-e", "GPU-e", 100, 150)
			},
			checks: []gaugeCheck{
				{gauge: gpuMemoryCapacityBytes, labels: prometheus.Labels{"node": "node-e", "nodepool": "pool-e", "gpu_uuid": "GPU-e"}, want: 100},
				{gauge: gpuMemoryAllocatedBytes, labels: prometheus.Labels{"node": "node-e", "nodepool": "pool-e", "gpu_uuid": "GPU-e"}, want: 150},
				{gauge: gpuMemoryFreeBytes, labels: prometheus.Labels{"node": "node-e", "nodepool": "pool-e", "gpu_uuid": "GPU-e"}, want: 0},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ResetGPULedger()
			tc.update()
			for _, check := range tc.checks {
				assertGauge(t, check.gauge, check.labels, check.want)
			}
		})
	}

	t.Run("reset removes all series", func(t *testing.T) {
		UpdateNodeGPUs("node-f", "pool-f", 4, 1, 1)
		UpdateNodeGPUMemoryCapacity("node-f", "pool-f", 21474836480)
		UpdateGPUMemory("node-f", "pool-f", "GPU-f", 21474836480, 5368709120)

		ResetGPULedger()

		collectors := map[string]prometheus.Collector{
			"node_gpus_allocatable":          nodeGPUsAllocatable,
			"node_gpus_free":                 nodeGPUsFree,
			"node_gpus_allocated":            nodeGPUsAllocated,
			"node_gpu_memory_capacity_bytes": nodeGPUMemoryCapacityBytes,
			"gpu_memory_capacity_bytes":      gpuMemoryCapacityBytes,
			"gpu_memory_allocated_bytes":     gpuMemoryAllocatedBytes,
			"gpu_memory_free_bytes":          gpuMemoryFreeBytes,
		}
		for name, collector := range collectors {
			require.Zero(t, testutil.CollectAndCount(collector), name)
		}
	})
}

func assertGauge(t *testing.T, gauge *prometheus.GaugeVec, labels prometheus.Labels, expected float64) {
	t.Helper()
	g, err := gauge.GetMetricWith(labels)
	if err != nil {
		t.Fatalf("GetMetricWith(%v) failed: %v", labels, err)
	}
	if got := testutil.ToFloat64(g); got != expected {
		t.Errorf("metric value for labels %v: got %v, want %v", labels, got, expected)
	}
}

func counterValue(t *testing.T, metricName string, labels map[string]string) float64 {
	t.Helper()

	metric := findMetric(t, metricName, labels)
	require.NotNil(t, metric.GetCounter())
	return metric.GetCounter().GetValue()
}

func counterValueOrZero(t *testing.T, metricName string, labels map[string]string) float64 {
	t.Helper()

	metric := findMetricOrNil(t, metricName, labels)
	if metric == nil || metric.GetCounter() == nil {
		return 0
	}
	return metric.GetCounter().GetValue()
}

func gaugeValue(t *testing.T, metricName string, labels map[string]string) float64 {
	t.Helper()

	metric := findMetric(t, metricName, labels)
	require.NotNil(t, metric.GetGauge())
	return metric.GetGauge().GetValue()
}

func histogramSnapshot(t *testing.T, metricName string, labels map[string]string) (uint64, float64) {
	t.Helper()

	metric := findMetricOrNil(t, metricName, labels)
	if metric == nil || metric.GetHistogram() == nil {
		return 0, 0
	}
	histogram := metric.GetHistogram()
	return histogram.GetSampleCount(), histogram.GetSampleSum()
}

func findMetric(t *testing.T, metricName string, labels map[string]string) *dto.Metric {
	t.Helper()

	family := findMetricFamily(t, metricName)
	for _, metric := range family.GetMetric() {
		if metricHasLabels(metric, labels) {
			return metric
		}
	}
	t.Fatalf("metric %q with labels %v not found", metricName, labels)
	return nil
}

func findMetricOrNil(t *testing.T, metricName string, labels map[string]string) *dto.Metric {
	t.Helper()

	family := findMetricFamilyOrNil(t, metricName)
	if family == nil {
		return nil
	}
	for _, metric := range family.GetMetric() {
		if metricHasLabels(metric, labels) {
			return metric
		}
	}
	return nil
}

func findMetricFamily(t *testing.T, metricName string) *dto.MetricFamily {
	t.Helper()

	if family := findMetricFamilyOrNil(t, metricName); family != nil {
		return family
	}
	t.Fatalf("metric family %q not found", metricName)
	return nil
}

func findMetricFamilyOrNil(t *testing.T, metricName string) *dto.MetricFamily {
	t.Helper()

	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() == metricName {
			return family
		}
	}
	return nil
}

func metricHasLabels(metric *dto.Metric, labels map[string]string) bool {
	if len(metric.GetLabel()) != len(labels) {
		return false
	}
	for _, label := range metric.GetLabel() {
		expectedValue, found := labels[label.GetName()]
		if !found || expectedValue != label.GetValue() {
			return false
		}
	}
	return true
}
