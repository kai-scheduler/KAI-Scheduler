# GPU Job Order Plugin

## Overview

The `gpujoborder` plugin breaks ties when the scheduler picks which running workload to evict. Among candidate victims (PodGroups) with the same priority, it compares the number of GPUs their pods request, so either the larger or the smaller workload is evicted first.

The plugin only orders eviction candidates. It is used by the `reclaim`, `preempt` and `consolidation` actions when they build their list of victims. It doesn't change the order in which pending workloads are allocated.

## Enabling the Plugin

The plugin is **off by default**. It is registered in [`factory.go`](../../pkg/scheduler/plugins/factory.go), so the scheduler can load it, but it is not in the operator's default plugin list (see [Scheduler configuration customization](../operator/scheduler-config-customization.md)) or in the scheduler's built-in fallback configuration in [`scheduler_conf_util.go`](../../pkg/scheduler/conf_util/scheduler_conf_util.go).

Turn it on by adding it under `spec.plugins` on the `SchedulingShard`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    gpujoborder:
      arguments:
        mode: evict-smaller-first
```

`gpujoborder: {}` turns it on with the default mode. A plugin that is not in the default list is enabled with priority `0` unless you set `enabled` or `priority`. The priority does not change this plugin's effect, because it is the only plugin that adds a victim order function.

When installing via Helm, the same settings go under `scheduler.plugins` in your values file.

## Configuration

| Argument | Values | Default | Meaning |
|---|---|---|---|
| `mode` | `evict-larger-first`, `evict-smaller-first` | `evict-larger-first` | Which of two equal-priority victims is evicted first |

Any other value is ignored: the scheduler logs a warning and uses `evict-larger-first`.

## Behaviour

When the scheduler compares two candidate victims, it applies these rules in order and stops at the first one that decides:

1. **Job order functions, inverted.** The plugins that order pending workloads also order victims, in reverse. In the default configuration these are `priority` (lower priority is evicted first) and `elastic` (a workload above its minimum size is evicted before one at its minimum, and one at its minimum before one below it).
2. **Victim order functions.** Only when every job order function treats the two PodGroups as equal does `gpujoborder` compare them:
   - It returns no decision if the two priorities differ.
   - Otherwise it compares the total GPUs requested by each PodGroup's alive pods (`GetAliveTasksRequestedGPUs` in [`job_info.go`](../../pkg/scheduler/api/podgroup_info/job_info.go)).
   - With `evict-larger-first`, the PodGroup with more GPUs is evicted first. With `evict-smaller-first`, the PodGroup with fewer GPUs is evicted first.
   - Equal GPU counts are a tie.
3. **Creation time.** If everything ties, the newer PodGroup is evicted first. Equal creation times are decided by UID.

Because the job order functions run first, `gpujoborder` never overrides priority or the `elastic` protection of workloads at or below their minimum size.

Victims are grouped by queue. The queue order decides which queue gives up a victim next; `gpujoborder` orders candidates within one queue only.

## Limitations

- **Off by default.** Without the plugin, equal-priority victims fall straight through to creation time.
- **A tie-break only.** It decides nothing between PodGroups of different priority, or between PodGroups that the `elastic` plugin already separates.
- **GPUs only.** CPU and memory requests are not compared. Two CPU-only PodGroups request 0 GPUs each and always tie.

## Implementation

Source: [`pkg/scheduler/plugins/gpujoborder/gpujoborder.go`](../../pkg/scheduler/plugins/gpujoborder/gpujoborder.go).

- `New` reads the `mode` argument and falls back to `evict-larger-first` for unknown values.
- `OnSessionOpen` registers `VictimOrderFn` with `AddVictimOrderFn`.
- The session combines job order and victim order functions in `VictimOrderFn` in [`session_plugins.go`](../../pkg/scheduler/framework/session_plugins.go).
- Tests: [`gpujoborder_test.go`](../../pkg/scheduler/plugins/gpujoborder/gpujoborder_test.go).
