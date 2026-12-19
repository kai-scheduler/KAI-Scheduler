# Resource Type Plugin

## Overview

The `resourcetype` plugin gives CPU-only nodes a higher score
when scheduling CPU-only pods. This helps preserve GPU nodes
for workloads that require GPU resources.

## Enabling the Plugin

The plugin is **enabled by default**. To disable, set `enabled: false` in `spec.plugins`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    resourcetype:
      enabled: false
```

See [Scheduler configuration customization](../operator/scheduler-config-customization.md) for more information on configuring scheduler plugins.

## Configuration

The plugin takes no arguments. Any arguments supplied are ignored.

## Behaviour

For each candidate node, the plugin checks whether both the pod
and the node are CPU-only.

- **CPU-only pods:** Pods that do not request whole or fractional
  GPUs, GPU memory, MIG profiles or GPUs through Dynamic Resource
  Allocation (DRA).
- **CPU-only nodes:** Nodes with no allocatable GPUs, MIG disabled
  and no DRA GPUs.

If both conditions are met, the node receives `scores.ResourceType`
(10). Otherwise, the plugin returns 0.

| Pod type | Node type | Plugin Score |
|----------|-----------|-------|
| CPU-only | CPU-only | 10 |
| CPU-only | GPU | 0 |
| GPU | CPU-only | 0 |
| GPU | GPU | 0 |

### Comparisons with other scores

The scheduler adds the scores returned by each node-ordering
plugin to determine the total score for each candidate node.
Nodes with higher total scores are preferred.

The `ResourceType` score of 10 exceeds `MaxHighDensity` (9),
the maximum score returned by the
[Node Placement plugin](nodeplacement.md) when using `binpack`.

When all other scores are equal, a CPU-only pod therefore
prefers a CPU-only node regardless of the binpack scores.

Higher scoring tiers, such as `Topology`,
can outweigh this preference.

[`scores.go`](../../pkg/scheduler/plugins/scores/scores.go) contains the full list of scoring constants.

## Limitations

- **A preference, not a rule.** The plugin never makes a node
  ineligible. A CPU-only pod can still run on a GPU node.
- **No effect on GPU pods.** The plugin returns 0 for every
  candidate node when the pod requests GPU capacity.
- **Homogeneous clusters.** When all candidate nodes are of
  the same resource type, the plugin does not affect their
  relative order.

## Implementation

Source: [`pkg/scheduler/plugins/resourcetype/`](../../pkg/scheduler/plugins/resourcetype/).

- `OnSessionOpen` registers `nodeOrderFn` as a node order function.
- `nodeOrderFn` calls `IsCPUOnlyRequest` and `IsCPUOnlyNode`
  to determine whether to return `scores.ResourceType` or 0. 
- Tests: [`resourcetype_test.go`](../../pkg/scheduler/plugins/resourcetype/resourcetype_test.go).
