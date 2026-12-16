# GPU Sharing Order Plugin

## Overview

The `gpusharingorder` plugin makes pods that share a GPU prefer nodes where a shared GPU is already in use and still has room for them. This fills partly used GPUs before the scheduler starts sharing a new one, which keeps whole GPUs free for workloads that need them.

The plugin only scores pods with a shared GPU request: a GPU fraction or an amount of GPU memory. Every other pod, for example one that requests whole GPUs, gets 0 from it.

The plugin works at the node level. Which GPU inside the chosen node the pod gets is decided by the [`gpupack`](gpupack.md) / [`gpuspread`](gpuspread.md) plugins.

## Enabling the Plugin

The plugin is **enabled by default** when the GPU placement strategy is `binpack`, which is the default. The operator sets `enabled` from `placementStrategy.gpu` on the `SchedulingShard`: the plugin is enabled when the value is exactly `binpack` and disabled for any other value, such as `spread`. Its default priority is 100.

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  placementStrategy:
    gpu: binpack
```

To change that choice, set `enabled` under `spec.plugins`. For example, to keep it off with `binpack`:

```yaml
spec:
  plugins:
    gpusharingorder:
      enabled: false
```

See [Scheduler configuration customization](../operator/scheduler-config-customization.md) for the default plugin list and how overrides are merged.

## Configuration

The plugin takes no arguments. Any arguments you set are ignored.

## Behaviour

For each pod with a shared GPU request, the plugin checks every GPU on the node that already has shared GPU memory in use. A GPU counts as a match when all of these hold:

- Some of its memory is used by shared GPU pods.
- Its free memory, counting memory that releasing pods will free, is enough for the pod's request.
- Not all of its allocated memory is being released.
- Its GPU compute sharing mode matches the mode the pod requests.

If at least one GPU on the node matches, the node gets `scores.GpuSharing` (10,000). Otherwise it gets 0. The score does not grow with the number of matching GPUs.

The scheduler adds this score to the scores from the other node-ordering plugins and prefers nodes with a higher total.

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

So, for a pod with a shared GPU request:

- A node with a matching shared GPU beats an otherwise equal node, even one where the pod fits on idle resources (`nodeavailability`, 1,000) or a node preferred by `nodeplacement` (at most 9).
- `topology`, `podaffinity` and `nominatednode` outweigh it. When enabled, `tainttoleration` and `nodeassignment` outweigh it too.

## Limitations

- **Off with `spread`.** With `placementStrategy.gpu: spread`, the operator disables the plugin unless you enable it under `spec.plugins`.
- **Shared GPU requests only.** Pods without a GPU fraction or GPU memory request are not scored.
- **One score per node.** A node with one matching GPU scores the same as a node with several.
- **A preference, not a rule.** The plugin never makes a node ineligible.

## Implementation

Source: [`pkg/scheduler/plugins/gpusharingorder/gpusharingorder.go`](../../pkg/scheduler/plugins/gpusharingorder/gpusharingorder.go).

- `OnSessionOpen` registers `nodeOrderFn` as a node order function.
- `nodeOrderFn` skips pods for which `IsSharedGPURequest` is false, then calls `IsTaskFitOnGpuGroup` for each GPU in `UsedSharedGPUsMemory`. `IsSharedGPURequest` is in [`pod_info.go`](../../pkg/scheduler/api/pod_info/pod_info.go); the GPU checks are in [`gpu_sharing_node_info.go`](../../pkg/scheduler/api/node_info/gpu_sharing_node_info.go).
- Tests: [`gpusharingorder_test.go`](../../pkg/scheduler/plugins/gpusharingorder/gpusharingorder_test.go).
