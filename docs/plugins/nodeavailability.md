# Node Availability Plugin

## Overview

The `nodeavailability` plugin makes the scheduler prefer nodes where a pod can be placed with the resources that are free right now. A node gets a score when the pod fits on its idle resources. A node where the pod fits only after resources that are still being released are freed gets no score, with one exception for shared GPUs described below.

Despite the name, the plugin does not filter nodes. It only adds a score, and a node without the score can still be chosen.

## Enabling the Plugin

The plugin is **enabled by default**, with priority 1600 in the operator's default plugin list (see [Scheduler configuration customization](../operator/scheduler-config-customization.md)). It is also in the scheduler's built-in fallback configuration in [`scheduler_conf_util.go`](../../pkg/scheduler/conf_util/scheduler_conf_util.go).

To turn it off, set `enabled: false` under `spec.plugins` on the `SchedulingShard`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    nodeavailability:
      enabled: false
```

## Configuration

The plugin takes no arguments. Any arguments you set are ignored.

## Behaviour

For each pod and candidate node, the plugin calls `IsTaskAllocatable` on the node:

- If it returns true, the node gets `scores.Availability` (1,000).
- Otherwise the node gets 0.

`IsTaskAllocatable` checks the node's idle resources, not the resources of pods that are being released, except where noted:

- A pod that requests no resources at all (no GPU, no CPU or memory, no storage claims and no GPU memory) is allocatable on every node, so every node gets 1,000.
- A pod that requests whole GPUs or a MIG profile must fit in the node's idle resources, including GPUs.
- A pod with a shared GPU request (a GPU fraction or GPU memory) must fit in the node's idle non-GPU resources, and the node must have enough idle whole GPUs plus already shared GPUs with room for it. For the already shared GPUs, the check is the one the `gpusharingorder` plugin uses, which counts memory that releasing pods will free.
- The pod's unbound storage claims must fit in storage capacity the node can reach, and none of its storage claims may be deleted.

The scheduler's own resource check accepts a node when the pod fits on idle *or* releasing resources. So among the nodes the pod fits on, this plugin moves the ones where it fits on idle resources ahead.

The scheduler adds this score to the scores from the other node-ordering plugins and tries nodes from the highest total to the lowest.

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

So availability outweighs `nodeplacement` (at most 9), `resourcetype` (10) and `numa` (at most 100): a node where the pod fits on idle resources beats an otherwise better packed node where it doesn't. Every tier above it outweighs it, including `gpusharingorder`, so for a pod with a shared GPU request, a node with a matching shared GPU wins over a node where the pod fits only on idle whole GPUs.

## Limitations

- **A preference, not a rule.** A node without the score stays eligible.
- **Same score for every fitting node.** All nodes where the pod fits on idle resources get the same 1,000; the plugin doesn't rank them.
- **No effect on pods without requests.** Every node scores 1,000 for such a pod, so the plugin doesn't change the order.

## Implementation

Source: [`pkg/scheduler/plugins/nodeavailability/nodeavailability.go`](../../pkg/scheduler/plugins/nodeavailability/nodeavailability.go).

- `OnSessionOpen` registers `nodeOrderFn` as a node order function.
- `nodeOrderFn` calls `IsTaskAllocatable`, which is in [`node_info.go`](../../pkg/scheduler/api/node_info/node_info.go). The check on idle or releasing resources that the scheduler uses to accept a node is `IsTaskAllocatableOnReleasingOrIdle` in the same file.
- Tests: [`nodeavailability_test.go`](../../pkg/scheduler/plugins/nodeavailability/nodeavailability_test.go).
