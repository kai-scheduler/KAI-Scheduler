# Predicates Plugin

## Overview

The `predicates` plugin decides whether a pod may run on a node at all. It is a filter, not a score: a node that fails any of its checks is out, and the remaining plugins only order the nodes that pass. When a pod stays Pending even though nodes look empty, this plugin is usually the one producing the fit error that explains why.

It combines two kinds of checks. Some are the upstream Kubernetes scheduler plugins, run through KAI's session: host ports, node taints, required node affinity, pod affinity and anti-affinity, topology spread, and volume binding. The rest are KAI's own: node capacity, GPU and MIG resource-type matching, GPU memory sync, GPU sharing validation, node conditions, and restricted node scheduling.

## Enabling the Plugin

`predicates` is part of the default scheduler configuration, with the highest default priority (`1900`), so its checks run before the other default plugins. To disable it on a `SchedulingShard`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    predicates:
      enabled: false
```

Disabling it removes all of the checks below, including taints, required affinity, and the node capacity check. Pods can then be placed on nodes they do not fit, so this is a debugging switch rather than a production setting. See [Scheduler Configuration Customization](../operator/scheduler-config-customization.md) for plugin configuration in general.

## Configuration

The plugin takes no arguments. Its only settings are the ones every plugin has, `enabled` and `priority` (default priority: `1900`).

## Behaviour

The plugin registers two kinds of checks: a pre-filter that runs once per pod, before any node is considered, and a filter that runs for each candidate node.

### Pre-filter checks

These run once per pod. If any of them fails, the pod is not considered for any node in that cycle, and the fit error lists each failing check by name:

| Check | What it verifies |
|---|---|
| `PodFitsHostPorts` | The pod's host ports can be satisfied (upstream NodePorts plugin). |
| `NodeAffinity` | Required node affinity can match at least one node (upstream NodeAffinity plugin). |
| `PodAffinity` | Pod affinity and anti-affinity requirements can be met (upstream InterPodAffinity plugin). |
| `PodTopologySpread` | Topology spread constraints can be met (upstream PodTopologySpread plugin). |
| `VolumeBinding` | The pod's volumes can be bound (upstream VolumeBinding plugin). |
| `MaxNodePoolResources` | The pod's GPU, CPU, memory, and other resource requests do not exceed what the largest single node in the shard's node pool offers. A pod asking for more than any node has fails here, with a message naming the most any single node in the pool offers. |
| `ConfigMap` | Every non-optional ConfigMap the pod mounts or reads from exists in the pod's namespace. Missing ones are named in the error. |

A check whose pre-filter reports that it does not apply to the pod is skipped again in the per-node filter, so the pod is not re-checked against it on every node.

### Per-node filter checks

For each candidate node, the KAI checks run first, in this order, and the first failure rejects the node:

1. **Node capacity.** Placing the pod must not over-allocate the node. The fit error reads `node does not have enough capacity` and includes the reason and details.
2. **Resource type.** The pod's GPU request must match the node's GPU setup. For example, legacy MIG jobs are not scheduled, a MIG job cannot land on a non-MIG node, and fractional or shared GPU pods are not supported on DRA-only nodes.
3. **GPU memory sync.** A pod that requests GPU memory only fits on a node whose GPU memory count has been synced. Until then the node is rejected as not a GPU node or not synced yet.
4. **GPU sharing validation.** Shared GPU pods are checked against the node's GPU group reservation limits and, in NvFractions mode, the node's fractional GPU ready condition.
5. **Node conditions.** The node must not be unschedulable (unless the pod tolerates it), and must not report `NotReady`, memory, disk, or PID pressure, or unavailable network.

Then the upstream Kubernetes filters run for the node: host ports, node taints the pod does not tolerate (`PodToleratesNodeTaints`, which has no pre-filter), required node affinity, pod affinity and anti-affinity, topology spread, and volume binding. When CSI storage scheduling is enabled, a volume binding failure that only reports insufficient space does not reject the node.

Finally, if restricted node scheduling is enabled for the shard, GPU pods only fit on nodes carrying the GPU worker label, and CPU pods only fit on nodes carrying the CPU worker label.

### Fit errors

A pre-filter failure is reported once for the pod, as `Scheduling conditions were not met for pod <namespace>/<name>:` followed by one line per failing check. A per-node failure is reported against that node, with the reason from the check that rejected it, for example `node does not have enough capacity`, `node is unschedulable`, or `MIG job cannot be scheduled on non-MIG node`. Reading the fit error therefore tells you which stage rejected the pod: a named pre-filter check means no node was ever tried, while a node name means that node was tried and failed.

The plugin also guards preemption, reclaim, and consolidation: a scenario is rejected when re-placing the victims would break the incoming pod's topology spread constraints, and victims are not evicted for a pod whose volume, ConfigMap, or maximum node resource pre-filter already fails in a way eviction cannot fix.

## Limitations

- **First failure wins.** Each node reports only the first check it fails, so fixing one reason can reveal the next one. Among the upstream filters, which one reports first is not guaranteed.
- **Pre-filter failures hide node state.** A pod that fails a pre-filter check is not evaluated against any node, so its error says nothing about individual nodes.
- **Capacity is checked here, quota is not.** Whether the pod's queue may use the resources is decided by the `proportion` plugin, not by `predicates`.
- **Disabling removes safety checks.** With the plugin off, taints, required affinity, topology spread, and node capacity are not enforced by the scheduler.

## Implementation

Source: `pkg/scheduler/plugins/predicates/predicates.go`. `OnSessionOpen` registers the pre-filter, per-node filter, and scenario validators. The upstream plugins and the KAI `MaxNodePoolResources` and `ConfigMap` checks are assembled in `pkg/scheduler/k8s_internal/predicates/predicates.go`. Tests: `pkg/scheduler/plugins/predicates/predicates_test.go`.
