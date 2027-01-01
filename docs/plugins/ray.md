# Ray Plugin

## Overview

The `ray` plugin orders tasks so that the head pod of a Ray cluster is considered before the cluster's other pods. It looks at the `ray.io/node-type` pod label.

## Enabling the Plugin

The plugin is **enabled by default** (priority 1100). To disable it, set `enabled: false` in `spec.plugins`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    ray:
      enabled: false
```

See [Scheduler configuration customization](../operator/scheduler-config-customization.md) for more information on configuring scheduler plugins.

## Configuration

The plugin takes no arguments. Any arguments supplied are ignored.

| Label | Value | Meaning |
|---|---|---|
| `ray.io/node-type` | `head` | Pod is considered before pods without this value |
| `ray.io/node-type` | Any other value, or label absent | No preference from this plugin |

## Behaviour

When the scheduler compares two tasks, a pod labelled `ray.io/node-type: head` comes before a pod without that value. If both pods are head pods, or neither is, this plugin treats them as equal and the next task ordering rule decides. If every rule ties, the scheduler falls back to pod creation time (older first) and then pod UID.

In the default plugin list, `ray` (1100) runs after `kubeflow` (1200) and before `taskorder` (900), so it decides the order between a head pod and another pod only when `kubeflow` treats them as equal.

## Limitations

- **Order, not a guarantee.** Being considered first does not reserve resources or guarantee placement if the pod does not fit.
- **Label only.** The plugin checks only the `ray.io/node-type` label. It does not verify that the pod belongs to a Ray cluster, so any pod carrying the label with value `head` gets the preference.
- **No ordering among other node types.** Values such as `worker` are all treated the same, and head pods are not ordered relative to each other.

## Implementation

Source: [`pkg/scheduler/plugins/ray/`](../../pkg/scheduler/plugins/ray/).

- `OnSessionOpen` registers `TaskOrderFn` as a task order function.
- `TaskOrderFn` compares the `ray.io/node-type` label of the two pods against the value `head`.
- Tests: [`ray_test.go`](../../pkg/scheduler/plugins/ray/ray_test.go).
