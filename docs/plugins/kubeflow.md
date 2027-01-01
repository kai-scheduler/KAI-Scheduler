# Kubeflow Plugin

## Overview

The `kubeflow` plugin orders tasks so that the master or launcher pod of a Kubeflow training job is considered before the job's other pods. It looks at the `training.kubeflow.org/job-role` pod label.

## Enabling the Plugin

The plugin is **enabled by default** (priority 1200). To disable it, set `enabled: false` in `spec.plugins`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    kubeflow:
      enabled: false
```

See [Scheduler configuration customization](../operator/scheduler-config-customization.md) for more information on configuring scheduler plugins.

## Configuration

The plugin takes no arguments. Any arguments supplied are ignored.

| Label | Value | Meaning |
|---|---|---|
| `training.kubeflow.org/job-role` | `master` or `launcher` | Pod is considered before pods without one of these values |
| `training.kubeflow.org/job-role` | Any other value, or label absent | No preference from this plugin |

## Behaviour

When the scheduler compares two tasks, a pod labelled `training.kubeflow.org/job-role: master` or `training.kubeflow.org/job-role: launcher` comes before a pod without one of those values. If both pods have one of those values, or neither does, this plugin treats them as equal and the next task ordering rule decides. If every rule ties, the scheduler falls back to pod creation time (older first) and then pod UID.

In the default plugin list, `kubeflow` (1200) runs before `ray` (1100) and `taskorder` (900), so it decides the order between a master or launcher pod and another pod before those plugins are consulted.

## Limitations

- **Order, not a guarantee.** Being considered first does not reserve resources or guarantee placement if the pod does not fit.
- **Label only.** The plugin checks only the `training.kubeflow.org/job-role` label. It does not verify that the pod belongs to a Kubeflow job, so any pod carrying the label with value `master` or `launcher` gets the preference.
- **No ordering among other roles.** Values such as `worker` are all treated the same, and master and launcher pods are not ordered relative to each other.

## Implementation

Source: [`pkg/scheduler/plugins/kubeflow/`](../../pkg/scheduler/plugins/kubeflow/).

- `OnSessionOpen` registers `TaskOrderFn` as a task order function.
- `TaskOrderFn` compares the `training.kubeflow.org/job-role` label of the two pods against the values `master` and `launcher`.
- Tests: [`kubeflow_test.go`](../../pkg/scheduler/plugins/kubeflow/kubeflow_test.go).
