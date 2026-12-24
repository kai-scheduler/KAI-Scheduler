# Nominated Node Plugin

## Overview

The `nominatednode` plugin makes the scheduler prefer the node named in a pod's `status.nominatedNodeName`. That node gets `scores.NominatedNode`, the largest constant in [`scores.go`](../../pkg/scheduler/plugins/scores/scores.go).

The plugin only reads the field. No code in this repository writes `status.nominatedNodeName`, so the plugin acts only on a value set by some other component.

## Enabling the Plugin

The plugin is **enabled by default**, with priority 800 in the operator's default plugin list (see [Scheduler configuration customization](../operator/scheduler-config-customization.md)). It is also in the scheduler's built-in fallback configuration in [`scheduler_conf_util.go`](../../pkg/scheduler/conf_util/scheduler_conf_util.go).

To turn it off, set `enabled: false` under `spec.plugins` on the `SchedulingShard`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    nominatednode:
      enabled: false
```

## Configuration

The plugin takes no arguments. Any arguments you set are ignored.

## Behaviour

For each pod, the plugin compares every candidate node's name with the pod's `status.nominatedNodeName`:

- The node with the same name gets `scores.NominatedNode` (10,000,000).
- Every other node gets 0. If the field is empty, no node matches and every node gets 0.

The scheduler adds this score to the scores from the other node-ordering plugins and tries nodes from the highest total to the lowest. A node the pod doesn't fit on is skipped, so the nominated node is tried early but is used only if the pod fits there.

### Where the score sits among the other scores

Node scores are built in tiers, with values from [`scores.go`](../../pkg/scheduler/plugins/scores/scores.go):

| Constant in `scores.go` | Value | Used by | On by default |
|---|---|---|---|
| `MaxHighDensity` | 9 | `nodeplacement` (highest `binpack` score) | Yes |
| `ResourceType` | 10 | `resourcetype` | Yes |
| `Numa` | 100 | `numa` | No |
| `Availability` | 1,000 | `nodeavailability` | Yes |
| `GpuSharing` | 10,000 | `gpusharingorder` | Yes, with `gpu: binpack` |
| `PreferNoSchedule` | 15,000 (subtracted) | `tainttoleration` | No |
| `NodeAssignment` | 30,000 | `nodeassignment` | No |
| `Topology` | 100,000 | `topology` | Yes |
| `K8sPlugins` | 1,000,000 | `podaffinity`, `nodeaffinity` | `podaffinity` yes, `nodeaffinity` no |
| `NominatedNode` | 10,000,000 | `nominatednode` | Yes |

Each value is a tier's unit, not its maximum. Some plugins scale it: `topology`, `podaffinity` and `nodeaffinity` multiply it, `numa` divides it, and `nodeassignment` gives 0, 1 or 2 times its value.

`NominatedNode` is the largest constant in `scores.go`, ten times `K8sPlugins`. The `nodeaffinity` code caps its score at 9 times `K8sPlugins` so that it stays below `NominatedNode` (see the comment on `scalePreferredScore` in [`nodeaffinity.go`](../../pkg/scheduler/plugins/nodeaffinity/nodeaffinity.go)). The nominated node therefore beats node placement, node availability, GPU sharing, taint penalties, node assignment and topology preferences on other nodes.

## Limitations

- **Depends on another component.** KAI does not set `status.nominatedNodeName`. Without a value, the plugin has no effect.
- **A preference, not a rule.** The nominated node is scored highly, but the pod is placed elsewhere if it doesn't fit there.
- **Exact name match.** Only the node whose name equals the field is scored.

## Implementation

Source: [`pkg/scheduler/plugins/nominatednode/nominatednode.go`](../../pkg/scheduler/plugins/nominatednode/nominatednode.go).

- `OnSessionOpen` registers the function returned by `nodeOrderFn` as a node order function.
- The node order function compares `task.Pod.Status.NominatedNodeName` with the node name.
- Tests: [`nominatednode_test.go`](../../pkg/scheduler/plugins/nominatednode/nominatednode_test.go).
