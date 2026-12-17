# Subgroup Order Plugin

## Overview

The `subgrouporder` plugin decides the order of the subgroups inside a PodGroup. The scheduler uses that order to pick which subgroup gets pods next when it allocates a PodGroup, and, reversed, which subgroup gives up pods first when it evicts part of an elastic PodGroup.

Subgroups below their minimum go first. Once every subgroup has reached its minimum, subgroups with a minimum go before optional ones, and the subgroup that is least filled relative to its minimum goes first.

The plugin only orders subgroups within one PodGroup. Pods inside a single leaf subgroup are ordered by the `taskorder` plugin, and PodGroups are ordered by the job order plugins.

## Enabling the Plugin

The plugin is **enabled by default**, with priority 1000 in the operator's default plugin list (see [Scheduler configuration customization](../operator/scheduler-config-customization.md)). It is also in the scheduler's built-in fallback configuration in [`scheduler_conf_util.go`](../../pkg/scheduler/conf_util/scheduler_conf_util.go).

To turn it off, set `enabled: false` under `spec.plugins` on the `SchedulingShard`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    subgrouporder:
      enabled: false
```

With the plugin off, subgroups are ordered by name.

## Configuration

The plugin takes no arguments. Any arguments you set are ignored.

## Behaviour

A PodGroup with subgroups is a tree. Leaf subgroups hold pods; a mid-level subgroup (or the PodGroup itself) holds other subgroups. See [Elastic Workloads](../elastic/README.md) for `minMember` and `minSubGroup`.

For each subgroup, the plugin compares two numbers:

| Subgroup | Allocated | Threshold |
|---|---|---|
| Leaf subgroup | Its allocated pods | `minMember` |
| Mid-level subgroup | Its direct children that have reached their own threshold | `minSubGroup`, or the number of direct children if `minSubGroup` is not set |

A subgroup has reached its threshold when allocated is at least the threshold. A subgroup with threshold 0 is **optional**, and always counts as having reached it.

When the scheduler compares two subgroups, the plugin applies these rules in order and stops at the first one that decides:

1. **Below threshold first.** A subgroup below its threshold goes before one that has reached it. Two subgroups that are both below their threshold are a tie.
2. **Required before optional.** If both have reached their threshold, a subgroup with a threshold above 0 goes before an optional one.
3. **Optional subgroups: fewer allocated first.** If both are optional, the one with fewer allocated goes first.
4. **Lower ratio first.** If both have a threshold above 0, the one with the lower ratio of allocated to threshold goes first.

If the rules give a tie, the session orders the two subgroups by name.

### Allocation

When the scheduler collects the pods to allocate for a PodGroup, it sorts each subgroup's children in this order:

- If the subgroup has not reached its threshold, the scheduler takes pods from the first children in the order that are still below their own threshold, as many children as it needs to reach the threshold.
- If the subgroup has reached its threshold, the scheduler takes pods only from the first child in the order that has pods left to allocate.

### Eviction

When the scheduler picks the pods to evict from a running PodGroup with elastic capacity, it sorts the children in the reverse order. So optional subgroups give up pods first, then the subgroup with the highest ratio of allocated to threshold. Subgroups below their threshold come last.

For semi-preemptible PodGroups, this order does not decide which subgroups are protected. The protected core is chosen separately, and core pods are never evicted.

## Limitations

- **No scores.** The plugin only orders subgroups; it doesn't affect which node a pod goes to.
- **Ties below the threshold.** Two subgroups that are both below their threshold are not ranked against each other, so the name order decides.

## Implementation

Source: [`pkg/scheduler/plugins/subgrouporder/subgroup_order.go`](../../pkg/scheduler/plugins/subgrouporder/subgroup_order.go).

- `OnSessionOpen` registers `SubGroupOrderFn` with `AddSubGroupOrderFn`.
- The session runs the registered functions and falls back to the subgroup name in `SubGroupOrderFn` in [`session_plugins.go`](../../pkg/scheduler/framework/session_plugins.go).
- Allocated counts and thresholds come from `GetNumActiveAllocatedMembers` and `GetMinMembersToSatisfy` in [`podset.go`](../../pkg/scheduler/api/podgroup_info/subgroup_info/podset.go) and [`subgroupset.go`](../../pkg/scheduler/api/podgroup_info/subgroup_info/subgroupset.go).
- Allocation uses the order in `GetTasksToAllocate` in [`allocation_info.go`](../../pkg/scheduler/api/podgroup_info/allocation_info.go). Eviction reverses it in `GetTasksToEvict` in [`eviction_info.go`](../../pkg/scheduler/api/podgroup_info/eviction_info.go).
- Tests: [`subgroup_order_test.go`](../../pkg/scheduler/plugins/subgrouporder/subgroup_order_test.go).
