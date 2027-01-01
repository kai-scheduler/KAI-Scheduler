# Priority Plugin

## Overview

The `priority` plugin orders the PodGroups waiting in the same queue by priority. A PodGroup with a higher priority value is considered before a PodGroup with a lower value, so when a queue cannot run everything at once, its more important workloads go first.

The plugin orders jobs inside one leaf queue. It does not decide which queue goes first: queue order and fair share between queues come from the `proportion` plugin. A high-priority job in a queue that is already over its fair share does not jump ahead of another queue just because of its priority.

## Enabling the Plugin

The plugin is **enabled by default** (default priority: `1700`) and takes no arguments. To turn it off for a shard, set `enabled: false` on the `SchedulingShard`:

```yaml
spec:
  plugins:
    priority:
      enabled: false
```

With the plugin disabled, jobs in a queue are ordered by the remaining job order rules, such as the `elastic` plugin, and then by PodGroup creation time.

When installing via Helm, the same plugin settings go under `scheduler.plugins` in your values file. See [Scheduler Configuration Customization](../operator/scheduler-config-customization.md) for details.

## Configuration

There are no plugin arguments. The only settings are the ones every plugin has, `enabled` and `priority`.

What you configure is the priority of each workload, through a Kubernetes PriorityClass. The pod-grouper sets the priority class name on the PodGroup, checking in this order:

1. The `priorityClassName` label on the workload's owner object.
2. The `priorityClassName` label on the pod.
3. The pod's `spec.priorityClassName`.

The name is only used if that PriorityClass exists. If it does not, the pod-grouper falls back to the default priority class configured for the workload type, and then to its built-in fallback for that job type.

For example, with this PriorityClass:

```yaml
apiVersion: scheduling.k8s.io/v1
kind: PriorityClass
metadata:
  name: high-priority
value: 1000
```

a pod that sets `priorityClassName: high-priority` in its spec gets a PodGroup priority of `1000`.

## Behaviour

When the scheduler compares two PodGroups in the same queue:

1. The higher priority value comes first.
2. Equal values are a tie, and the comparison passes to the next job order rule. In the default configuration that is the `elastic` plugin, which prefers jobs that are below their minimum size.
3. If every rule ties, the scheduler's fallback order applies: a job that already has running pods comes first, then the job that started or was created earlier, with PodGroup UID breaking a remaining tie.

The same ordering is used in reverse when the scheduler picks victims for preemption, reclaim or consolidation: within a victim queue, lower-priority PodGroups are evicted before higher-priority ones.

### Where the priority value comes from

The scheduler looks up the PriorityClass named on the PodGroup and uses its `value`. Two fallbacks apply:

- If the named PriorityClass does not exist, or the PodGroup names none, the scheduler uses the cluster's default priority: the value of the PriorityClass marked `globalDefault: true`, if there is one.
- If there is no global default PriorityClass either, the scheduler uses its built-in default priority.

A missing priority class therefore does not stop scheduling. The workload runs at a default priority instead, so check the name on the PodGroup if a workload does not get the precedence you expect.

## Limitations

- **Within one queue.** Priority never reorders jobs across queues. Use queue quotas, weights and hierarchy to share capacity between teams, and priority to order work inside a team.
- **Order, not a guarantee.** A higher priority means the PodGroup is considered earlier. It does not reserve resources, and the job still waits if it does not fit or its queue is over quota.
- **One value per PodGroup.** All pods in a PodGroup share the PodGroup's priority. To order pods inside one workload, use the [`taskorder`](taskorder.md) plugin.
- **Preemptibility is separate.** Whether a running job may be preempted at all also depends on its preemptibility setting, not only on this ordering.

## Implementation

Source: `pkg/scheduler/plugins/priority/priority.go`. The plugin registers `JobOrderFn` with the session in `OnSessionOpen`. The priority value is resolved in `pkg/scheduler/cache/cluster_info/cluster_info.go` (`getPodGroupPriority`), and the job and victim ordering chains live in `pkg/scheduler/framework/session_plugins.go`.
