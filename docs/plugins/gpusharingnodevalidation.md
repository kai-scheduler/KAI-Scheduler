# GPU Sharing Node Validation

## Overview

`gpusharingnodevalidation` filters out nodes that can't take a pod. It looks at two things:

- whether the node has enough free pod slots for the pod and for any GPU reservation pods the pod would need, and
- in `NvFractions` mode, whether gpu-fractioning has marked the node ready for fractional GPU pods.

It only filters. It doesn't score nodes or choose GPUs.

This isn't a standalone plugin. The `predicates` plugin calls it while filtering nodes, so you won't find it under `spec.plugins` and it has no settings of its own.

## Enabling the Plugin

It runs whenever `predicates` is enabled, and `predicates` is on by default (priority `1900`, see [Scheduler Configuration Customization](../operator/scheduler-config-customization.md#default-plugins)). There is no way to turn it off separately.

## Configuration

There are no arguments. The only setting that changes what it does is the cluster's GPU-sharing mode, `global.gpuSharingMode`: the readiness check below runs only in `NvFractions` mode. The operator passes the mode to the scheduler as the `--gpu-sharing-mode` flag. See [GPU Sharing](../gpu-sharing/README.md) for the modes.

## Behaviour

`predicates` runs this check after its capacity and resource-type checks, and before the node-condition, taint and Kubernetes filter checks. If it fails, the node is dropped for that pod and the reason shows up as a fit error.

### Pod slots

A node's free pod slots are its idle slots plus the slots held by pods that are terminating, since the scheduler can pipeline a pod onto those.

Most pods (CPU-only and whole-GPU) need one free slot.

A fractional GPU pod, one that asks for a `gpu-fraction` or for GPU memory, can need more. The binder creates a reservation pod for every new GPU group, so the node needs one slot for the pod plus one for each new group. If the pod only joins GPU groups that already exist on the node, the check passes.

To work out how many new groups the pod would open on a node, the scheduler picks the GPUs the pod would get there, the same way it does when it allocates the pod: first a placement that doesn't wait for anything to be released, then one that does. A group that already exists has a numeric ID (`"0"`, `"1"`, ...); a new one gets a UUID. If no placement fits, it assumes each requested GPU device opens a new group.

For example, on a node with 2 free pod slots:

| Pod | New GPU groups | Slots needed | Fits? |
|---|---|---|---|
| CPU-only | – | 1 | Yes |
| `gpu-fraction: "0.5"` on an unused GPU | 1 | 2 | Yes |
| `gpu-fraction: "0.5"` and `gpu-fraction-num-devices: "2"`, on unused GPUs | 2 | 3 | No |
| `gpu-fraction: "0.5"` on a GPU it can share with existing pods | 0 | – | Yes |

When a node is dropped here, the fit error is `node(s) pod number exceeded`.

The scheduler counts these slots in every GPU-sharing mode.

### gpu-fractioning readiness

In `NvFractions` mode, a fractional GPU pod only goes to a node whose `gpu-fractioning.nvidia.com/Ready` condition is `True`. If the condition is `False` or `Unknown`, or the node doesn't have it, the node is dropped with an error like:

```
node is not ready for fractional GPU scheduling. Condition gpu-fractioning.nvidia.com/Ready is False. Reason: <reason>. Message: <message>
```

A node with no condition at all is reported as `Unknown` with the reason `ConditionNotFound`.

The condition is ignored in the other modes and for pods that don't share a GPU. What gpu-fractioning needs to set it is described in [NvFractions readiness](../gpu-sharing/README.md#nvfractions-readiness).

## Limitations

- You can't disable it without disabling `predicates`, which turns off all node filtering.
- The slot check applies to every pod, not only GPU-sharing ones.
- When no GPU placement fits, the count of new groups is a guess (one per requested device), and it may ask for more slots than the pod will actually use.

## Implementation

The code is in [`pkg/scheduler/plugins/gpusharingnodevalidation/`](../../pkg/scheduler/plugins/gpusharingnodevalidation/gpusharingnodevalidation.go), with tests next to it. `predicates` calls its `Validate` function from [`predicates.go`](../../pkg/scheduler/plugins/predicates/predicates.go). GPU groups are chosen with the helpers in [`pkg/scheduler/gpu_sharing/`](../../pkg/scheduler/gpu_sharing/gpuSharing.go).
