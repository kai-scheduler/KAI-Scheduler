# Configure In-Place Pod Resize

The administrator settings for in-place pod resize. For how resizes are charged and admitted, see [In-Place Resize](../overview/concepts/in-place-resize.md).

## Prerequisites

Requires Kubernetes 1.33 or newer (the `InPlacePodVerticalScaling` feature gate is enabled by default since 1.33 and GA since 1.35).

## Configuration

Resize admission is configured in the KAI `Config` resource:

```yaml
apiVersion: kai.scheduler/v1
kind: Config
metadata:
  name: kai
spec:
  admission:
    inPlacePodResize:
      validateQuota: true # default
      blockUpsizeOnBoundedQueues: false # default
```

| Field                        | Default | Effect                                                                                                                                                                                                                                                                                                   |
| ---------------------------- | ------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `validateQuota`              | `true`  | Master switch. When `false`, the webhook admits all resizes without any checks, and `blockUpsizeOnBoundedQueues` is ignored.                                                                                                                                                                             |
| `blockUpsizeOnBoundedQueues` | `false` | Strict mode: reject **any** upsize on a queue (or ancestor) that has a finite CPU or memory limit — regardless of free headroom — and, for non-preemptible workloads, on any queue with a finite quota. Closes the concurrent-resize race at the cost of disallowing upsizes on bounded queues entirely. |

## Enable Deferred Resize Preemption

Deferred resize preemption is off by default. For what it does, see [Deferred Resize Preemption](../overview/concepts/in-place-resize.md#deferred-resize-preemption-opt-in).

Enable it on the scheduling shard:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  args:
    deferred-resize-preemption: "true"
```
