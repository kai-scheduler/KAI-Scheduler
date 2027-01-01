/*
Copyright 2018 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package metrics

import (
	"math"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto" // auto-registry collectors in default registry
	"gopkg.in/yaml.v3"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/utils"
	commonconstants "github.com/kai-scheduler/api/constants"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

var cycleDurationBuckets = prometheus.ExponentialBuckets(0.0001, 2, 21)

const (
	// OnSessionOpen label
	OnSessionOpen = "OnSessionOpen"

	// OnSessionClose label
	OnSessionClose = "OnSessionClose"
)

var (
	currentAction                                  string
	e2eSchedulingLatency                           prometheus.Gauge
	openSessionLatency                             prometheus.Gauge
	closeSessionLatency                            prometheus.Gauge
	pluginSchedulingLatency                        *prometheus.GaugeVec
	actionSchedulingLatency                        *prometheus.GaugeVec
	e2eSchedulingDurationSeconds                   prometheus.Histogram
	openSessionDurationSeconds                     prometheus.Histogram
	closeSessionDurationSeconds                    prometheus.Histogram
	pluginSchedulingDurationSeconds                *prometheus.HistogramVec
	actionSchedulingDurationSeconds                *prometheus.HistogramVec
	taskSchedulingLatency                          prometheus.Histogram
	taskBindLatency                                prometheus.Histogram
	podgroupsScheduledByAction                     *prometheus.CounterVec
	podgroupsConsideredByAction                    *prometheus.CounterVec
	scenariosSimulatedByAction                     *prometheus.CounterVec
	scenariosFilteredByAction                      *prometheus.CounterVec
	preemptionAttempts                             prometheus.Counter
	queueFairShareCPU                              *prometheus.GaugeVec
	queueFairShareMemory                           *prometheus.GaugeVec
	queueFairShareGPU                              *prometheus.GaugeVec
	queueCPUUsage                                  *prometheus.GaugeVec
	queueMemoryUsage                               *prometheus.GaugeVec
	queueGPUUsage                                  *prometheus.GaugeVec
	usageQueryLatency                              *prometheus.HistogramVec
	podGroupEvictedPodsTotal                       *prometheus.CounterVec
	podGroupTimeToFirstAllocationSeconds           *prometheus.HistogramVec
	podGroupEvictionEventsTotal                    *prometheus.CounterVec
	scenarioSearchJobsTotal                        *prometheus.CounterVec
	scenarioSearchActionBudgetConfiguredSeconds    *prometheus.GaugeVec
	scenarioSearchJobBudgetConfiguredSeconds       prometheus.Gauge
	scenarioSearchGeneratorBudgetConfiguredSeconds *prometheus.GaugeVec
	scenarioSearchActionBudgetExhaustedTotal       *prometheus.CounterVec
	scenarioSearchDurationSeconds                  *prometheus.HistogramVec
	scenarioSearchScenariosTotal                   *prometheus.CounterVec
	nodeGPUsAllocatable                            *prometheus.GaugeVec
	nodeGPUsFree                                   *prometheus.GaugeVec
	nodeGPUsAllocated                              *prometheus.GaugeVec
	nodeGPUMemoryCapacityBytes                     *prometheus.GaugeVec
	gpuMemoryCapacityBytes                         *prometheus.GaugeVec
	gpuMemoryAllocatedBytes                        *prometheus.GaugeVec
	gpuMemoryFreeBytes                             *prometheus.GaugeVec
)

func init() {
	InitMetrics("")
}

func InitMetrics(namespace string) {
	e2eSchedulingLatency = promauto.NewGauge(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "e2e_scheduling_latency_milliseconds",
			Help:      "E2e scheduling latency in milliseconds (scheduling algorithm + binding), as a gauge",
		},
	)

	openSessionLatency = promauto.NewGauge(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "open_session_latency_milliseconds",
			Help:      "Open session latency in milliseconds, including all plugins, as a gauge",
		},
	)

	closeSessionLatency = promauto.NewGauge(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "close_session_latency_milliseconds",
			Help:      "Close session latency in milliseconds, including all plugins, as a gauge",
		},
	)

	pluginSchedulingLatency = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "plugin_scheduling_latency_milliseconds",
			Help:      "Plugin scheduling latency in milliseconds, as a gauge",
		}, []string{"plugin", "OnSession"})

	actionSchedulingLatency = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "action_scheduling_latency_milliseconds",
			Help:      "Action scheduling latency in milliseconds, as a gauge",
		}, []string{"action"})

	e2eSchedulingDurationSeconds = promauto.NewHistogram(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "e2e_scheduling_latency_seconds",
			Help:      "E2e scheduling latency in seconds (scheduling algorithm + binding), as a histogram",
			Buckets:   cycleDurationBuckets,
		},
	)

	openSessionDurationSeconds = promauto.NewHistogram(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "open_session_latency_seconds",
			Help:      "Open session latency in seconds, including all plugins, as a histogram",
			Buckets:   cycleDurationBuckets,
		},
	)

	closeSessionDurationSeconds = promauto.NewHistogram(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "close_session_latency_seconds",
			Help:      "Close session latency in seconds, including all plugins, as a histogram",
			Buckets:   cycleDurationBuckets,
		},
	)

	pluginSchedulingDurationSeconds = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "plugin_scheduling_latency_seconds",
			Help:      "Plugin scheduling latency in seconds, as a histogram",
			Buckets:   cycleDurationBuckets,
		}, []string{"plugin", "OnSession"})

	actionSchedulingDurationSeconds = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "action_scheduling_latency_seconds",
			Help:      "Action scheduling latency in seconds, as a histogram",
			Buckets:   cycleDurationBuckets,
		}, []string{"action"})

	taskSchedulingLatency = promauto.NewHistogram(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "task_scheduling_latency_milliseconds",
			Help:      "Task scheduling latency in milliseconds",
			Buckets:   prometheus.ExponentialBuckets(5, 2, 10),
		},
	)

	taskBindLatency = promauto.NewHistogram(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "task_bind_latency_milliseconds",
			Help:      "Task bind latency histogram in milliseconds",
			Buckets:   prometheus.ExponentialBuckets(5, 2, 10),
		},
	)

	podgroupsScheduledByAction = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "podgroups_scheduled_by_action",
			Help:      "Count of podgroups scheduled per action",
		}, []string{"action"})

	podgroupsConsideredByAction = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "podgroups_acted_on_by_action",
			Help:      "Count of podgroups tried per action",
		}, []string{"action"})

	scenariosSimulatedByAction = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "scenarios_simulation_by_action",
			Help:      "Count of scenarios simulated per action",
		}, []string{"action"})

	scenariosFilteredByAction = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "scenarios_filtered_by_action",
			Help:      "Count of scenarios filtered per action",
		}, []string{"action"})

	preemptionAttempts = promauto.NewCounter(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "total_preemption_attempts",
			Help:      "Total preemptions started by the scheduler, counted once per preemption regardless of the number of victims",
		},
	)

	queueFairShareCPU = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "queue_fair_share_cpu_cores",
			Help:      "CPU Fair share of queue, as a gauge. Value is in Cores",
		}, []string{"queue_name", "queue_metadata_name", "queue_display_name"})
	queueFairShareMemory = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "queue_fair_share_memory_gb",
			Help:      "Memory Fair share of queue, as a gauge. Value is in GB",
		}, []string{"queue_name", "queue_metadata_name", "queue_display_name"})
	queueFairShareGPU = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "queue_fair_share_gpu",
			Help:      "GPU Fair share of queue, as a gauge. Values in GPU devices",
		}, []string{"queue_name", "queue_metadata_name", "queue_display_name"})

	queueCPUUsage = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "queue_cpu_usage",
			Help:      "CPU usage of queue, as a gauge. Units depend on UsageDB configuration",
		}, []string{"queue_name", "queue_metadata_name", "queue_display_name"})
	queueMemoryUsage = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "queue_memory_usage",
			Help:      "Memory usage of queue, as a gauge. Units depend on UsageDB configuration",
		}, []string{"queue_name", "queue_metadata_name", "queue_display_name"})
	queueGPUUsage = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "queue_gpu_usage",
			Help:      "GPU usage of queue, as a gauge. Units depend on UsageDB configuration",
		}, []string{"queue_name", "queue_metadata_name", "queue_display_name"})

	usageQueryLatency = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "usage_query_latency_milliseconds",
			Help:      "Usage database query latency histogram in milliseconds",
			Buckets:   prometheus.ExponentialBuckets(5, 2, 10),
		}, []string{})

	podGroupEvictedPodsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "pod_group_evicted_pods_total",
			Help:      "Total number of pods evicted per pod group",
		}, []string{
			"podgroup", "namespace", "nodepool", "action",
			"owner_group", "owner_kind", "owner_name", "owner_uid", "subgroup",
		})

	podGroupEvictionEventsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "pod_group_eviction_events_total",
			Help:      "Total number of committed eviction decisions per pod group",
		}, []string{
			"podgroup", "namespace", "nodepool", "action",
			"owner_group", "owner_kind", "owner_name", "owner_uid",
		})

	podGroupTimeToFirstAllocationSeconds = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "pod_group_time_to_first_allocation_seconds",
			Help:      "Seconds from pod group creation until its first allocation, per queue.",
			Buckets:   prometheus.ExponentialBuckets(1, 2, 18),
		}, []string{"queue_name", "queue_metadata_name", "queue_display_name"})

	scenarioSearchJobsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "scenario_search_jobs_total",
			Help:      "Count of jobs considered by bounded scenario search.",
		}, []string{"action", "result", "reduced_budget"})

	scenarioSearchActionBudgetConfiguredSeconds = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "scenario_search_action_budget_configured_seconds",
			Help:      "Configured action scenario search budget in seconds.",
		}, []string{"action"})

	scenarioSearchJobBudgetConfiguredSeconds = promauto.NewGauge(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "scenario_search_job_budget_configured_seconds",
			Help:      "Configured per-job scenario search budget in seconds.",
		})

	scenarioSearchGeneratorBudgetConfiguredSeconds = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "scenario_search_generator_budget_configured_seconds",
			Help:      "Configured generator scenario search budget in seconds.",
		}, []string{"generator"})

	scenarioSearchActionBudgetExhaustedTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "scenario_search_action_budget_exhausted_total",
			Help:      "Count of action-level scenario search budget exhaustion events.",
		}, []string{"action"})

	scenarioSearchDurationSeconds = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "scenario_search_duration_seconds",
			Help:      "Elapsed generator-search duration in seconds.",
			Buckets:   prometheus.ExponentialBuckets(0.001, 2, 16),
		}, []string{"action", "generator", "result"})

	scenarioSearchScenariosTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "scenario_search_scenarios_total",
			Help:      "Count of bounded-search scenarios by state.",
		}, []string{"action", "generator", "state"})

	nodeGPUsAllocatable = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "node_gpus_allocatable",
			Help:      "GPUs the node advertises as allocatable",
		}, []string{"node", "nodepool"})

	nodeGPUsFree = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "node_gpus_free",
			Help:      "GPUs on the node that hold no whole or fractional allocation",
		}, []string{"node", "nodepool"})

	nodeGPUsAllocated = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "node_gpus_allocated",
			Help:      "GPUs on the node that hold an allocation, by mode: whole or fractional",
		}, []string{"node", "nodepool", "mode"})

	nodeGPUMemoryCapacityBytes = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "node_gpu_memory_capacity_bytes",
			Help:      "Memory capacity of one GPU on the node, in bytes",
		}, []string{"node", "nodepool"})

	gpuMemoryCapacityBytes = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "gpu_memory_capacity_bytes",
			Help:      "Memory capacity of a shared GPU, in bytes",
		}, []string{"node", "nodepool", "gpu_uuid"})

	gpuMemoryAllocatedBytes = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "gpu_memory_allocated_bytes",
			Help:      "GPU memory allocated to the pods that share the GPU, in bytes",
		}, []string{"node", "nodepool", "gpu_uuid"})

	gpuMemoryFreeBytes = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "gpu_memory_free_bytes",
			Help:      "GPU memory of a shared GPU that is not allocated, in bytes",
		}, []string{"node", "nodepool", "gpu_uuid"})
}

// UpdateOpenSessionDuration updates latency for open session, including all plugins
func UpdateOpenSessionDuration(startTime time.Time) {
	elapsed := Duration(startTime)
	openSessionLatency.Set(float64(elapsed.Milliseconds()))
	openSessionDurationSeconds.Observe(elapsed.Seconds())
}

// UpdateCloseSessionDuration updates latency for close session, including all plugins
func UpdateCloseSessionDuration(startTime time.Time) {
	elapsed := Duration(startTime)
	closeSessionLatency.Set(float64(elapsed.Milliseconds()))
	closeSessionDurationSeconds.Observe(elapsed.Seconds())
}

// UpdatePluginDuration updates latency for every plugin
func UpdatePluginDuration(pluginName, OnSessionStatus string, duration time.Duration) {
	pluginSchedulingLatency.WithLabelValues(pluginName, OnSessionStatus).Set(float64(duration.Milliseconds()))
	pluginSchedulingDurationSeconds.WithLabelValues(pluginName, OnSessionStatus).Observe(duration.Seconds())
}

// UpdateActionDuration updates latency for every action
func UpdateActionDuration(actionName string, duration time.Duration) {
	actionSchedulingLatency.WithLabelValues(actionName).Set(float64(duration.Milliseconds()))
	actionSchedulingDurationSeconds.WithLabelValues(actionName).Observe(duration.Seconds())
}

// UpdateE2eDuration updates entire end to end scheduling latency
func UpdateE2eDuration(startTime time.Time) {
	elapsed := Duration(startTime)
	e2eSchedulingLatency.Set(float64(elapsed.Milliseconds()))
	e2eSchedulingDurationSeconds.Observe(elapsed.Seconds())
}

// UpdateTaskScheduleDuration updates single task scheduling latency
func UpdateTaskScheduleDuration(duration time.Duration) {
	taskSchedulingLatency.Observe(float64(duration.Milliseconds()))
}

func SetCurrentAction(action string) {
	currentAction = action
}

func IncPodgroupScheduledByAction() {
	podgroupsScheduledByAction.WithLabelValues(currentAction).Inc()
}

func IncPodgroupsConsideredByAction() {
	podgroupsConsideredByAction.WithLabelValues(currentAction).Inc()
}

func IncScenarioSimulatedByAction() {
	scenariosSimulatedByAction.WithLabelValues(currentAction).Inc()
}

func IncScenarioFilteredByAction() {
	scenariosFilteredByAction.WithLabelValues(currentAction).Inc()
}

// UpdateTaskBindDuration updates single task bind latency, including bind request creation
func UpdateTaskBindDuration(startTime time.Time) {
	duration := Duration(startTime).Milliseconds()
	taskBindLatency.Observe(float64(duration))
}

// UpdateQueueFairShare updates fair share of queue for a resource.
// queueName preserves the legacy queue_name label value (DisplayName when set, otherwise metadata.name).
// queueMetadataName is always the Queue resource's metadata.name and is the recommended join key
// against queue-controller metrics. queueDisplayName is the Queue's spec.displayName (empty when unset).
func UpdateQueueFairShare(queueName, queueMetadataName, queueDisplayName string, cpu, memory, gpu float64) {
	queueFairShareCPU.WithLabelValues(queueName, queueMetadataName, queueDisplayName).Set(cpu)
	queueFairShareMemory.WithLabelValues(queueName, queueMetadataName, queueDisplayName).Set(memory)
	queueFairShareGPU.WithLabelValues(queueName, queueMetadataName, queueDisplayName).Set(gpu)
}

func ResetQueueFairShare() {
	queueFairShareCPU.Reset()
	queueFairShareMemory.Reset()
	queueFairShareGPU.Reset()
}

// UpdateNodeGPUs sets the node's GPU counts.
func UpdateNodeGPUs(node, nodePool string, allocatable, whole, fractional float64) {
	nodeGPUsAllocatable.WithLabelValues(node, nodePool).Set(allocatable)
	nodeGPUsAllocated.WithLabelValues(node, nodePool, "whole").Set(whole)
	nodeGPUsAllocated.WithLabelValues(node, nodePool, "fractional").Set(fractional)
	nodeGPUsFree.WithLabelValues(node, nodePool).Set(math.Max(0, allocatable-whole-fractional))
}

// UpdateNodeGPUMemoryCapacity sets the memory capacity of one GPU on the node.
func UpdateNodeGPUMemoryCapacity(node, nodePool string, capacityBytes float64) {
	nodeGPUMemoryCapacityBytes.WithLabelValues(node, nodePool).Set(capacityBytes)
}

// UpdateGPUMemory sets the memory capacity and allocation of a shared GPU.
func UpdateGPUMemory(node, nodePool, gpuUUID string, capacityBytes, allocatedBytes float64) {
	gpuMemoryCapacityBytes.WithLabelValues(node, nodePool, gpuUUID).Set(capacityBytes)
	gpuMemoryAllocatedBytes.WithLabelValues(node, nodePool, gpuUUID).Set(allocatedBytes)
	gpuMemoryFreeBytes.WithLabelValues(node, nodePool, gpuUUID).Set(math.Max(0, capacityBytes-allocatedBytes))
}

func ResetGPULedger() {
	nodeGPUsAllocatable.Reset()
	nodeGPUsFree.Reset()
	nodeGPUsAllocated.Reset()
	nodeGPUMemoryCapacityBytes.Reset()
	gpuMemoryCapacityBytes.Reset()
	gpuMemoryAllocatedBytes.Reset()
	gpuMemoryFreeBytes.Reset()
}

// UpdateQueueUsage updates usage of queue for a resource.
// See UpdateQueueFairShare for the meaning of each label.
func UpdateQueueUsage(queueName, queueMetadataName, queueDisplayName string, cpu, memory, gpu float64) {
	queueCPUUsage.WithLabelValues(queueName, queueMetadataName, queueDisplayName).Set(cpu)
	queueMemoryUsage.WithLabelValues(queueName, queueMetadataName, queueDisplayName).Set(memory)
	queueGPUUsage.WithLabelValues(queueName, queueMetadataName, queueDisplayName).Set(gpu)
}

func ResetQueueUsage() {
	queueCPUUsage.Reset()
	queueMemoryUsage.Reset()
	queueGPUUsage.Reset()
}

func UpdateUsageQueryLatency(latency time.Duration) {
	usageQueryLatency.WithLabelValues().Observe(float64(latency.Milliseconds()))
}

// RegisterPreemptionAttempts records number of attempts for preemption
func RegisterPreemptionAttempts() {
	preemptionAttempts.Inc()
}

type topOwnerMetadata struct {
	Name  string `yaml:"name"`
	UID   string `yaml:"uid"`
	Group string `yaml:"group"`
	Kind  string `yaml:"kind"`
}

func ownerLabels(podGroup *enginev2alpha2.PodGroup) topOwnerMetadata {
	var metadata topOwnerMetadata
	if value := podGroup.Annotations[commonconstants.TopOwnerMetadataKey]; value != "" {
		if err := yaml.Unmarshal([]byte(value), &metadata); err != nil {
			return topOwnerMetadata{}
		}
	}
	return metadata
}

func podGroupEvictionLabels(podGroup *enginev2alpha2.PodGroup, nodepool, action string) []string {
	owner := ownerLabels(podGroup)
	return []string{
		podGroup.Name,
		podGroup.Namespace,
		nodepool,
		action,
		owner.Group,
		owner.Kind,
		owner.Name,
		owner.UID,
	}
}

// IncPodGroupEvictedPods records a single pod eviction for a pod group.
func IncPodGroupEvictedPods(podGroup *enginev2alpha2.PodGroup, nodepool, action, subgroup string) {
	labels := append(podGroupEvictionLabels(podGroup, nodepool, action), subgroup)
	podGroupEvictedPodsTotal.WithLabelValues(labels...).Inc()
}

// IncPodGroupEvictionEvents records a committed eviction decision for a pod group.
func IncPodGroupEvictionEvents(podGroup *enginev2alpha2.PodGroup, nodepool, action string) {
	podGroupEvictionEventsTotal.WithLabelValues(podGroupEvictionLabels(podGroup, nodepool, action)...).Inc()
}

// InitPodGroupEvictionMetrics creates zero-valued series before the first eviction.
// Pending PodGroups and PodGroups outside this scheduler shard are skipped so they do not allocate series.
func InitPodGroupEvictionMetrics(
	podGroup *enginev2alpha2.PodGroup,
	partitionSelector labels.Selector,
	nodePoolLabelKey string,
	evictionActionNames []string,
) {
	if !matchesPartition(podGroup, partitionSelector) || !hasAllocatedResources(podGroup) {
		return
	}
	initPodGroupEvictionSeries(podGroup, nodePoolLabelKey, evictionActionNames)
}

// InitPodGroupEvictionMetricsOnUpdate creates series when a PodGroup first holds resources,
// adds series for new leaf subgroups, and deletes series for leaves that were removed.
func InitPodGroupEvictionMetricsOnUpdate(
	oldPodGroup, newPodGroup *enginev2alpha2.PodGroup,
	partitionSelector labels.Selector,
	nodePoolLabelKey string,
	evictionActionNames []string,
) {
	if !matchesPartition(newPodGroup, partitionSelector) || !hasAllocatedResources(newPodGroup) {
		return
	}
	if !hasAllocatedResources(oldPodGroup) {
		initPodGroupEvictionSeries(newPodGroup, nodePoolLabelKey, evictionActionNames)
		return
	}

	oldSubgroups := leafSubgroups(oldPodGroup.Spec.SubGroups)
	oldLeaves := make(map[string]struct{}, len(oldSubgroups))
	for _, subgroup := range oldSubgroups {
		oldLeaves[subgroup] = struct{}{}
	}
	newSubgroups := leafSubgroups(newPodGroup.Spec.SubGroups)
	newLeaves := make(map[string]struct{}, len(newSubgroups))
	for _, subgroup := range newSubgroups {
		newLeaves[subgroup] = struct{}{}
	}

	oldNodepool := utils.GetNodePoolNameFromLabels(oldPodGroup.Labels, nodePoolLabelKey)
	for _, subgroup := range oldSubgroups {
		if _, exists := newLeaves[subgroup]; exists {
			continue
		}
		for _, action := range evictionActionNames {
			deleteEvictedPodSeries(oldPodGroup, oldNodepool, action, subgroup)
		}
	}

	newNodepool := utils.GetNodePoolNameFromLabels(newPodGroup.Labels, nodePoolLabelKey)
	for _, subgroup := range newSubgroups {
		if _, exists := oldLeaves[subgroup]; exists {
			continue
		}
		for _, action := range evictionActionNames {
			metricLabels := append(podGroupEvictionLabels(newPodGroup, newNodepool, action), subgroup)
			podGroupEvictedPodsTotal.WithLabelValues(metricLabels...).Add(0)
		}
	}
}

func initPodGroupEvictionSeries(
	podGroup *enginev2alpha2.PodGroup,
	nodePoolLabelKey string,
	evictionActionNames []string,
) {
	nodepool := utils.GetNodePoolNameFromLabels(podGroup.Labels, nodePoolLabelKey)
	subgroups := leafSubgroups(podGroup.Spec.SubGroups)
	for _, action := range evictionActionNames {
		eventLabels := podGroupEvictionLabels(podGroup, nodepool, action)
		podGroupEvictionEventsTotal.WithLabelValues(eventLabels...).Add(0)
		for _, subgroup := range subgroups {
			podLabels := append(eventLabels, subgroup)
			podGroupEvictedPodsTotal.WithLabelValues(podLabels...).Add(0)
		}
	}
}

func matchesPartition(podGroup *enginev2alpha2.PodGroup, partitionSelector labels.Selector) bool {
	return partitionSelector.Matches(labels.Set(podGroup.Labels))
}

func hasAllocatedResources(podGroup *enginev2alpha2.PodGroup) bool {
	return resourceListHasQuantity(podGroup.Status.ResourcesStatus.Allocated) ||
		resourceListHasQuantity(podGroup.Status.ResourcesStatus.AllocatedNonPreemptible)
}

func resourceListHasQuantity(resources v1.ResourceList) bool {
	for _, quantity := range resources {
		if !quantity.IsZero() {
			return true
		}
	}
	return false
}

func leafSubgroups(subgroups []enginev2alpha2.SubGroup) []string {
	if len(subgroups) == 0 {
		return []string{""}
	}

	parents := make(map[string]struct{}, len(subgroups))
	for _, subgroup := range subgroups {
		if subgroup.Parent != nil {
			parents[*subgroup.Parent] = struct{}{}
		}
	}

	leaves := make([]string, 0, len(subgroups))
	for _, subgroup := range subgroups {
		if _, isParent := parents[subgroup.Name]; !isParent {
			leaves = append(leaves, subgroup.Name)
		}
	}
	return leaves
}

// DeletePodGroupEvictionMetrics removes this shard's series for a deleted pod group.
// Each series is addressed by its full label values so Prometheus can drop the hashed entry.
func DeletePodGroupEvictionMetrics(
	podGroup *enginev2alpha2.PodGroup,
	partitionSelector labels.Selector,
	nodePoolLabelKey string,
	evictionActionNames []string,
) {
	if !matchesPartition(podGroup, partitionSelector) {
		return
	}
	deletePodGroupEvictionSeries(podGroup, nodePoolLabelKey, evictionActionNames)
}

func deletePodGroupEvictionSeries(
	podGroup *enginev2alpha2.PodGroup,
	nodePoolLabelKey string,
	evictionActionNames []string,
) {
	nodepool := utils.GetNodePoolNameFromLabels(podGroup.Labels, nodePoolLabelKey)
	for _, action := range evictionActionNames {
		eventLabels := podGroupEvictionLabels(podGroup, nodepool, action)
		podGroupEvictionEventsTotal.DeleteLabelValues(eventLabels...)
		for _, subgroup := range leafSubgroups(podGroup.Spec.SubGroups) {
			podGroupEvictedPodsTotal.DeleteLabelValues(append(eventLabels, subgroup)...)
		}
	}
}

func deleteEvictedPodSeries(podGroup *enginev2alpha2.PodGroup, nodepool, action, subgroup string) {
	labelValues := append(podGroupEvictionLabels(podGroup, nodepool, action), subgroup)
	podGroupEvictedPodsTotal.DeleteLabelValues(labelValues...)
}

// ObservePodGroupTimeToFirstAllocation records the seconds from a pod group's creation until its first
// allocation. See UpdateQueueFairShare for the meaning of each label.
func ObservePodGroupTimeToFirstAllocation(queueName, queueMetadataName, queueDisplayName string, wait time.Duration) {
	podGroupTimeToFirstAllocationSeconds.WithLabelValues(queueName, queueMetadataName, queueDisplayName).
		Observe(wait.Seconds())
}

func IncScenarioSearchJobs[A ~string](action A, result string, reducedBudget bool) {
	scenarioSearchJobsTotal.WithLabelValues(string(action), result, strconv.FormatBool(reducedBudget)).Inc()
}

func SetScenarioSearchActionBudget[A ~string](action A, budget time.Duration) {
	scenarioSearchActionBudgetConfiguredSeconds.WithLabelValues(string(action)).Set(budget.Seconds())
}

func SetScenarioSearchJobBudget(budget time.Duration) {
	scenarioSearchJobBudgetConfiguredSeconds.Set(budget.Seconds())
}

func SetScenarioSearchGeneratorBudget(generator string, budget time.Duration) {
	scenarioSearchGeneratorBudgetConfiguredSeconds.WithLabelValues(generator).Set(budget.Seconds())
}

func IncScenarioSearchActionBudgetExhausted[A ~string](action A) {
	scenarioSearchActionBudgetExhaustedTotal.WithLabelValues(string(action)).Inc()
}

func ObserveScenarioSearchDuration[A ~string](action A, generator string, result string, duration time.Duration) {
	scenarioSearchDurationSeconds.WithLabelValues(string(action), generator, result).Observe(duration.Seconds())
}

func IncScenarioSearchScenario[A ~string](action A, generator string, state string) {
	scenarioSearchScenariosTotal.WithLabelValues(string(action), generator, state).Inc()
}

// Duration get the time since specified start
func Duration(start time.Time) time.Duration {
	return time.Since(start)
}
