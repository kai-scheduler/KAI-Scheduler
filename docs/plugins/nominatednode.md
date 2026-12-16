# Nominated Node Plugin

## Overview

The `nominatednode` plugin is a **node-ordering** plugin that boosts the score of a node when a pod's `status.nominatedNodeName` already points to it. This preserves the node assignment made during preemption: once the scheduler nominates a node for a preempting pod, subsequent cycles will strongly prefer that same node, reducing unnecessary node changes.

## Behaviour

During `OnSessionOpen` the plugin registers a `NodeOrderFn`. For every `(task, node)` pair the function returns:

| Condition | Score |
|---|---|
| `task.Pod.Status.NominatedNodeName == node.Name` | `10,000,000` (`scores.NominatedNode`) |
| Any other node | `0` |

The score of `10,000,000` is intentionally very large — it sits at the top of the scoring hierarchy in `pkg/scheduler/plugins/scores/scores.go`, above Topology (`100,000`), K8s built-in plugins (`1,000,000`), and all other node-order plugins — so that a nominated node wins unless hard constraints (taints, resource limits) make it unschedulable.

## Enabling the Plugin

The plugin is registered in the scheduler binary but **not enabled by default**. Enable it on the relevant `SchedulingShard`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    nominatednode:
      enabled: true
```

When installing via Helm, set `scheduler.plugins` in your values file:

```yaml
scheduler:
  plugins:
    nominatednode:
      enabled: true
```

See `deployments/kai-scheduler/examples/custom-plugins-actions-values.yaml` for the full plugin-configuration syntax.

## Configuration

The plugin accepts no configuration arguments. The score (`10,000,000`) is a compile-time constant and is not tunable at runtime.

## Interaction with Preemption

Kubernetes records a nominated node on a pod when the scheduler decides to evict lower-priority pods from that node to make room. The `nominatednode` plugin ensures that:

1. The pod keeps scoring that node at maximum in future cycles while it waits for the evictions to complete.
2. If the nominated node becomes unschedulable (e.g. another pod consumes the freed resources first) the score is simply `0` and normal scheduling proceeds — the plugin never hard-blocks placement.

## Limitations

- **Single node only.** `status.nominatedNodeName` holds exactly one node name. If the pod is rescheduled to a different node, the field is cleared by the kubelet and the plugin has no effect.
- **No decay.** The score stays at `10,000,000` for as long as `nominatedNodeName` is set, regardless of how many cycles have elapsed since preemption.
- **Score only, no filter.** The plugin does not add a `PredicateFn`; a nominated node that cannot satisfy resource or taint requirements is still ruled out by other filters and receives no special treatment.

## Implementation

Source: `pkg/scheduler/plugins/nominatednode/nominatednode.go`. The plugin implements `framework.Plugin` via `OnSessionOpen` / `OnSessionClose` and registers a single `NodeOrderFn` through `ssn.AddNodeOrderFn`.
