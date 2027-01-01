# KAI Scheduler - Prometheus Metrics Documentation

This document provides a reference for all Prometheus metrics exposed by the KAI Scheduler components.

---

## Component build information

| Metric Name | Type | Labels | Description |
|---|---|---|---|
| `kai_build_info` | Gauge | `component`, `version`, `git_commit`, `go_version` | One sample per running component, with a value of 1. The labels identify the component, its build version and Git commit, and the Go toolchain used to build it. |

The scheduler, admission, binder, node scale adjuster, operator, PodGroup controller, podgrouper, queue controller, and resource reservation publish the gauge through their existing metrics servers when enabled. They also log the build information at startup, as do Helm hooks and the NUMA placement exporter.

Builds that omit the linker flags report `Not provided.` for `version` and `git_commit`.

---

## Queue Controller Metrics

Metrics related to Queue resource management and resource quota tracking.

| Metric Name | Type | Labels | Description |
|---|---|---|---|
| `queue_info` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Queue existence marker (always 1 when queue exists). Standard Kubernetes labels track the queue-controller pod exposing the metric. |
| `queue_deserved_gpus` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | GPU quota for the queue (`spec.resources.gpu.quota`), not the fair-share (see `queue_fair_share_gpu`). Value of -1 indicates unlimited quota. |
| `queue_quota_cpu_cores` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | CPU quota for the queue in cores. Value of -1 indicates unlimited quota. |
| `queue_quota_memory_bytes` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Memory quota for the queue in bytes. Value of -1 indicates unlimited quota. |
| `queue_allocated_gpus` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Currently allocated GPUs in the queue (actual resource consumption). |
| `queue_allocated_cpu_cores` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Currently allocated CPU in cores (actual resource consumption). |
| `queue_allocated_memory_bytes` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Currently allocated memory in bytes (actual resource consumption). |
| `queue_allocated_non_preemptible_gpus` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | GPUs allocated to the queue's non-preemptible workloads. |
| `queue_allocated_non_preemptible_cpu_cores` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | CPU in cores allocated to the queue's non-preemptible workloads. |
| `queue_allocated_non_preemptible_memory_bytes` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Memory in bytes allocated to the queue's non-preemptible workloads. |
| `queue_requested_gpus` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | GPUs requested by the queue's running and pending workloads. `queue_requested_gpus - queue_allocated_gpus` is the queue's pending demand. |
| `queue_requested_cpu_cores` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | CPU in cores requested by the queue's running and pending workloads. |
| `queue_requested_memory_bytes` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Memory in bytes requested by the queue's running and pending workloads. |
| `queue_limit_gpus` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | GPU limit of the queue. Value of -1 indicates no limit. |
| `queue_limit_cpu_cores` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | CPU limit of the queue in cores. Value of -1 indicates no limit. |
| `queue_limit_memory_bytes` | Gauge | `queue_name`, `queue_metadata_name`, `queue_display_name`, `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Memory limit of the queue in bytes. Value of -1 indicates no limit. |

### Label Definitions

- **`queue_name`**: Queue identifier as emitted by the queue-controller (the Queue resource's `metadata.name`). Retained for backward compatibility.
- **`queue_metadata_name`**: The Queue resource's `metadata.name`. Always populated.
- **`queue_display_name`**: The Queue's `spec.displayName`. Empty string when unset.
- **`endpoint`**: Prometheus scrape endpoint path (e.g., `metrics`)
- **`instance`**: Pod IP:Port (e.g., `10.244.1.5.8080`)
- **`job`**: Scrape job name from Prometheus config (e.g., `queue-controller`)
- **`namespace`**: Kubernetes namespace (e.g., `kai-scheduler`)
- **`pod`**: Pod name (e.g., `queue-controller-b8c6ff5b4-ghzd`)
- **`service`**: Kubernetes Service name (e.g., `queue-controller`)

---

## Scheduler Metrics

Metrics related to the core scheduling algorithm performance, task lifecycle, and fairness tracking.

### Latency Metrics

The `*_latency_milliseconds` gauges for the scheduling cycle, session, plugin and action durations only expose the latest value. The matching `*_latency_seconds` histograms record every observation, so percentiles can be computed, for example `histogram_quantile(0.99, sum by (le, action) (rate(action_scheduling_latency_seconds_bucket[5m])))`. The gauges are kept for backward compatibility.

| Metric Name | Type | Labels | Description |
|---|---|---|---|
| `e2e_scheduling_latency_milliseconds` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | End-to-end scheduling cycle (all actions) duration in milliseconds |
| `open_session_latency_milliseconds` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Session open latency in milliseconds, including all plugin initialization. Latest value only. |
| `close_session_latency_milliseconds` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Session close latency in milliseconds, including all plugin cleanup. Latest value only. |
| `plugin_scheduling_latency_milliseconds` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `plugin`, `OnSession` | Per-plugin scheduling latency in milliseconds for OnSessionOpen and OnSessionClose methods |
| `action_scheduling_latency_milliseconds` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `action` | Per-action scheduling latency in milliseconds. Identifies which actions dominate scheduling time. |
| `e2e_scheduling_latency_seconds` | Histogram | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Distribution of end-to-end scheduling cycle (all actions) duration in seconds. Use `histogram_quantile` to compute p95/p99. Buckets: [0.1ms, 0.2ms, 0.4ms, ..., ~105s] (exponential). |
| `open_session_latency_seconds` | Histogram | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Distribution of session open latency in seconds, including all plugin initialization. Buckets: [0.1ms, 0.2ms, 0.4ms, ..., ~105s] (exponential). |
| `close_session_latency_seconds` | Histogram | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Distribution of session close latency in seconds, including all plugin cleanup. Buckets: [0.1ms, 0.2ms, 0.4ms, ..., ~105s] (exponential). |
| `plugin_scheduling_latency_seconds` | Histogram | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `plugin`, `OnSession` | Distribution of per-plugin scheduling latency in seconds for OnSessionOpen and OnSessionClose methods. Buckets: [0.1ms, 0.2ms, 0.4ms, ..., ~105s] (exponential). |
| `action_scheduling_latency_seconds` | Histogram | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `action` | Distribution of per-action scheduling latency in seconds. Identifies which actions dominate scheduling time. Buckets: [0.1ms, 0.2ms, 0.4ms, ..., ~105s] (exponential). |
| `task_scheduling_latency_milliseconds` | Histogram | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Duration in milliseconds from pod creation until scheduler bind attempt. Affected by scheduler performance and cluster conditions (e.g., resource availability). Does not include binder service execution. Buckets: [5ms, 10ms, 20ms, ..., 2560ms] (exponential). |
| `task_bind_latency_milliseconds` | Histogram | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Duration in milliseconds for the binder service to execute pod binding, including bind request creation and actual binding. Buckets: [5ms, 10ms, 20ms, ..., 2560ms] (exponential). |
| `usage_query_latency_milliseconds` | Histogram | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Usage database query latency distribution in milliseconds (if configured). Buckets: [5ms, 10ms, 20ms, ..., 2560ms] (exponential). |

### Scheduling Action Metrics

| Metric Name | Type | Labels | Description |
|---|---|---|---|
| `podgroups_scheduled_by_action` | Counter | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `action` | Cumulative count of pod groups successfully scheduled by each action. |
| `podgroups_acted_on_by_action` | Counter | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `action` | Cumulative count of pod groups considered/attempted by each action (may fail or be filtered). |
| `scenarios_simulation_by_action` | Counter | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `action` | Cumulative count of simulation scenarios run by each action during scheduling decisions. |
| `scenarios_filtered_by_action` | Counter | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `action` | Cumulative count of simulation scenarios filtered/rejected by each action. |
| `total_preemption_attempts` | Counter | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Cumulative count of preemptions the scheduler started (victims evicted, preemptor not yet running), once per preemption. |
| `pod_group_evicted_pods_total` | Counter | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `podgroup`, `nodepool`, `action`, `owner_group`, `owner_kind`, `owner_name`, `owner_uid`, `subgroup` | Cumulative count of pods evicted per pod group, workload, and leaf subgroup. |
| `pod_group_eviction_events_total` | Counter | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `podgroup`, `nodepool`, `action`, `owner_group`, `owner_kind`, `owner_name`, `owner_uid` | Cumulative count of committed eviction decisions per affected pod group. |
| `scenario_search_jobs_total` | Counter | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `action`, `result`, `reduced_budget` | Cumulative count of jobs considered by bounded scenario search, grouped by scheduling action, terminal search result, and whether the job ran after the action budget was reduced. |
| `scenario_search_action_budget_configured_seconds` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `action` | Configured scenario-search budget for each scheduling action in seconds. A value of 0 means unlimited. |
| `scenario_search_job_budget_configured_seconds` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Configured per-job scenario-search budget in seconds. A value of 0 means unlimited. |
| `scenario_search_generator_budget_configured_seconds` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `generator` | Configured per-generator scenario-search budget in seconds. A value of 0 means unlimited. |
| `scenario_search_action_budget_exhausted_total` | Counter | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `action` | Cumulative count of action-level scenario-search budget exhaustion events. |
| `scenario_search_duration_seconds` | Histogram | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `action`, `generator`, `result` | Duration in seconds of generator scenario-search attempts. Buckets: [1ms, 2ms, 4ms, ..., 32.768s] (exponential). |
| `scenario_search_scenarios_total` | Counter | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `action`, `generator`, `state` | Cumulative count of bounded-search scenarios emitted by generators, simulated by the solver, rejected by validation, or skipped as duplicates of already-failed scenarios. |

Zero-valued series for `pod_group_evicted_pods_total` and `pod_group_eviction_events_total` are created for PodGroups on this scheduler shard after they hold allocated resources, and removed when those PodGroups are deleted. Pending PodGroups do not create series.

### Queue Fair-Share & Usage Metrics

| Metric Name | Type | Labels | Description |
|---|---|---|---|
| `queue_fair_share_cpu_cores` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `queue_name`, `queue_metadata_name`, `queue_display_name` | CPU fair-share allocation for the queue in cores. Updated per scheduling cycle. |
| `queue_fair_share_memory_gb` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `queue_name`, `queue_metadata_name`, `queue_display_name` | Memory fair-share allocation for the queue in GB. Updated per scheduling cycle. |
| `queue_fair_share_gpu` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `queue_name`, `queue_metadata_name`, `queue_display_name` | GPU fair-share allocation for the queue in device count. Updated per scheduling cycle. |
| `queue_cpu_usage` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `queue_name`, `queue_metadata_name`, `queue_display_name` | CPU usage of the queue. Units depend on configured UsageDB (typically cores or cost units). |
| `queue_memory_usage` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `queue_name`, `queue_metadata_name`, `queue_display_name` | Memory usage of the queue. Units depend on configured UsageDB (typically GB or cost units). |
| `queue_gpu_usage` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `queue_name`, `queue_metadata_name`, `queue_display_name` | GPU usage of the queue. Units depend on configured UsageDB (typically device count or cost units). |
| `pod_group_time_to_first_allocation_seconds` | Histogram | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `queue_name`, `queue_metadata_name`, `queue_display_name` | Seconds from PodGroup creation until its first allocation: the first time the scheduler allocates it and the allocation commits. Later allocations, such as after an eviction, are not observed. Buckets: [1s, 2s, 4s, ..., 131072s] (exponential). |

### GPU Ledger Metrics

| Metric Name | Type | Labels | Description |
|---|---|---|---|
| `gpu_memory_capacity_bytes` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `node`, `nodepool`, `gpu_uuid` | Memory capacity of a shared GPU, in bytes. |
| `gpu_memory_allocated_bytes` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `node`, `nodepool`, `gpu_uuid` | GPU memory allocated to the pods that share the GPU, in bytes. |
| `gpu_memory_free_bytes` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `node`, `nodepool`, `gpu_uuid` | GPU memory of a shared GPU that is not allocated, in bytes. |
| `node_gpus_allocatable` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `node`, `nodepool` | GPUs the node advertises as allocatable. |
| `node_gpus_free` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `node`, `nodepool` | GPUs on the node that hold no whole or fractional allocation. |
| `node_gpus_allocated` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `node`, `nodepool`, `mode` | GPUs on the node that hold an allocation, by mode: `whole` or `fractional`. |
| `node_gpu_memory_capacity_bytes` | Gauge | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `node`, `nodepool` | Memory capacity of one GPU on the node, in bytes. |

A per-GPU `gpu_memory_*` series is absent while the shared GPU's reservation pod has not reported its UUID yet (`run.ai/reserve_for_gpu_index`).

`node_gpus_allocated{mode="whole"}` counts the GPUs the scheduler charges to the node for whole-GPU tasks, including tasks that are pipelined, binding or releasing. `mode="fractional"` counts the shared GPUs with allocated memory, including releasing tasks.

`node_gpus_allocatable` is the node's allocatable GPU count as the scheduler holds it.

---

## Binder Metrics

Metrics related to BindRequest processing and GPU-sharing reservation pods. They are served on the binder's metrics endpoint (`--metrics-bind-address`) under the namespace set by `--metrics-namespace`, which the operator takes from `QueueController.MetricsNamespace` like the scheduler and queue controller. The binder has no ServiceMonitor yet, so these metrics are not scraped by default.

| Metric Name | Type | Labels | Description |
|---|---|---|---|
| `binder_bind_attempts_total` | Counter | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `result`, `reason` | Cumulative count of BindRequest reconcile attempts by outcome. `result` is `succeeded` or `failed`. `reason` is `bound` or `already_bound` for successes, and `pod_lookup_failed`, `node_lookup_failed`, `bind_failed`, `invalid_crd` or `panic` for failures. |
| `binder_bind_retries_total` | Counter | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Cumulative count of failed BindRequest attempts that were requeued for another attempt because the BindRequest's backoff limit was not reached yet. |
| `binder_bind_request_bound_duration_seconds` | Histogram | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service` | Duration in seconds from BindRequest creation until the binder bound its pod, including any retries. Buckets: [1s, 2s, 4s, ..., 256s] (exponential; BindRequest creation timestamps have one second precision). |
| `binder_reservation_pod_allocation_duration_seconds` | Histogram | `endpoint`, `instance`, `job`, `namespace`, `pod`, `service`, `result` | Duration in seconds the binder waits for a GPU-sharing reservation pod to report its GPU index. `result` is `allocated`, `timeout` or `error`. Buckets: [50ms, 100ms, 200ms, ..., 409.6s] (exponential). |

---

## Pod Grouper Metrics

Metrics exposed by the pod-grouper, which creates a PodGroup for each workload. Like the other metrics, they carry the metrics namespace prefix (`kai_` by default).

The pod-grouper serves these metrics on its metrics endpoint (`--metrics-bind-address`, `:8080` by default), but KAI does not deploy a Service or ServiceMonitor for it yet. They are not scraped out of the box and do not carry the Prometheus scrape labels listed under [Common Label Definitions](#common-label-definitions).

| Metric Name | Type | Labels | Description |
|---|---|---|---|
| `podgrouper_podgroups_created_total` | Counter | `plugin`, `owner_gvk` | Total number of PodGroups created by the pod-grouper, by the grouper plugin that computed the PodGroup and the top owner's kind. When the top owner is a wrapper that the pod-grouper skips (for example a TrainJob), `plugin` is the plugin of the wrapped workload. PodGroup updates are not counted. |
| `podgrouper_errors_total` | Counter | `plugin` | Total number of errors returned by a grouper plugin while computing PodGroup metadata, by the plugin that failed. A pod whose workload keeps failing is retried, so a persistent failure keeps incrementing the counter. |

---

## Common Label Definitions

All metrics include these standard Prometheus scrape labels:
- **`endpoint`**: Metrics endpoint path (typically `metrics`)
- **`instance`**: Pod IP and container port (e.g., `10.244.1.5:8080`)
- **`job`**: Scrape job name (e.g., `queue-controller`, `scheduler`)
- **`namespace`**: Kubernetes namespace hosting the component
- **`pod`**: Pod name running the component
- **`service`**: Kubernetes Service name for the component

Business/Resource Labels:
- **`queue_name`**: Legacy queue identifier label.
- **`queue_metadata_name`**: The Queue resource's `metadata.name`. Always populated.
- **`queue_display_name`**: The Queue's `spec.displayName`. Empty string when unset.
- **`action`**: Scheduling action name
- **`generator`**: Scenario generator name
- **`result`**: Scenario search result (`solved`, `deadline_exhausted`, `generators_exhausted`, `no_generator`, `not_attempted`, `unsolved`, or `validator_rejected`, depending on the metric); for binder metrics, the BindRequest or reservation pod outcome
- **`reason`**: Why a BindRequest attempt ended as it did (binder metrics only)
- **`reduced_budget`**: Whether the scenario search ran after the action budget was reduced (`true` or `false`)
- **`state`**: Scenario lifecycle state (`emitted`, `simulated`, or `validator_rejected`)
- **`plugin`**: Plugin name
- **`owner_gvk`**: API version and kind of the top-level workload object, formatted as `<apiVersion>/<kind>` (e.g., `apps/v1/Deployment`)
- **`OnSession`**: Session lifecycle phase (`OnSessionOpen` or `OnSessionClose`)
- **`podgroup`**: PodGroup resource identifier
- **`nodepool`**: Node pool identifier for resource allocation
- **`owner_group`**: API group of the top-level workload object
- **`owner_kind`**: Kind of the top-level workload object
- **`owner_name`**: Name of the top-level workload object
- **`owner_uid`**: UID of the top-level workload object
- **`subgroup`**: Leaf SubGroup of an evicted pod; empty for flat PodGroups
