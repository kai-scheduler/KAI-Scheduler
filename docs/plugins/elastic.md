# Elastic Plugin

## Overview

The `elastic` plugin orders jobs by whether they have reached their minimum size. A job that is still below the minimum number of pods it needs is ordered ahead of a job that has already reached its minimum, and a job sitting exactly at its minimum is ordered ahead of one that has grown beyond it.

This is what lets elastic workloads share a cluster fairly. An elastic job can start once its minimum is placed and then grow as capacity allows, but its extra pods should not take capacity ahead of another job that has not reached its own minimum yet. The plugin only orders jobs against each other. It does not place pods, reserve resources, or preempt anything.

## Enabling the Plugin

The plugin is **enabled by default** (priority `1300`) and takes no arguments. It works off the `minMember` of each PodSet in a job's PodGroup, so there is nothing extra to set on the workload beyond the gang minimum it already declares.

To disable it on a `SchedulingShard`:

```yaml
spec:
  plugins:
    elastic:
      enabled: false
```

When installing via Helm, the same setting goes under `scheduler.plugins` in your values file. See [Scheduler Configuration Customization](../operator/scheduler-config-customization.md) for details. With the plugin disabled, jobs are ordered without regard to how close they are to their minimum size.

## Configuration

There are no plugin arguments. The only settings are the ones every plugin has, `enabled` and `priority` (default priority: `1300`).

## Behaviour

For each job, the plugin looks at every PodSet in the PodGroup, including PodSets nested inside subgroups, and compares the number of allocated pods in each PodSet with that PodSet's `minMember`:

- **Below minimum**: at least one PodSet has fewer allocated pods than its `minMember`.
- **Exactly at minimum**: no PodSet is below its `minMember`, and none is above it either.
- **Above minimum**: no PodSet is below its `minMember`, and at least one PodSet has more allocated pods than its `minMember`.

A PodSet that is below its minimum decides the state of the whole job, even if another PodSet in the same job is above its minimum. For example, a job with a leader PodSet at its minimum of 1 and a workers PodSet with 1 of its minimum 2 pods allocated is below minimum.

Pods count as allocated while they are in the `Allocated`, `Pipelined`, `Binding`, `Bound`, or `Running` state. A pod that is being released no longer counts, so a job can drop back below its minimum while a pod is terminating.

When the scheduler compares two jobs, the plugin orders them as follows:

| First job | Second job | Ordered first |
|---|---|---|
| Below minimum | At or above minimum | The job below its minimum |
| Exactly at minimum | Above minimum | The job exactly at its minimum |
| Same state | Same state | Tie |

Ties are passed on to the next job ordering rule. The `priority` plugin also orders jobs and runs before `elastic` in the default plugin list, so job priority is considered first and `elastic` only decides between jobs the earlier rules treat as equal. If every rule ties, the scheduler falls back to job age.

## Limitations

- **Order, not a guarantee.** Being ordered first means a job is considered earlier. It does not reserve resources or guarantee placement if the job does not fit.
- **The size of the shortfall is not compared.** Two jobs that are both below their minimum tie, even if one is missing more pods than the other. The same applies to two jobs above their minimum, however many extra pods each has.
- **No preemption.** The plugin never evicts a running job to make room for a job below its minimum. It only affects the order in which jobs are considered.

## Implementation

Source: `pkg/scheduler/plugins/elastic/elastic.go`. The plugin registers `JobOrderFn` with the session in `OnSessionOpen`. The per-PodSet counts come from `GetNumActiveAllocatedTasks` in `pkg/scheduler/api/podgroup_info/subgroup_info/podset.go`, and the allocated states are defined in `pkg/scheduler/api/pod_status/pod_status.go`. Tests: `elastic_test.go`.
