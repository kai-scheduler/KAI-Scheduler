# Nominated Node Plugin

## Overview

The `nominatednode` plugin gives a large score bonus to the node that Kubernetes has nominated for a pod via preemption. When the scheduler preempts lower-priority pods to make room for a pending pod, it records the chosen node in `pod.Status.NominatedNodeName`. The next scheduling cycle uses this bonus to steer the pod back to that same node, reducing unnecessary spreading and re-preemption.

The plugin scores every candidate node. The node whose name matches `pod.Status.NominatedNodeName` receives a score of `10,000,000` (the `NominatedNode` constant). Every other node receives `0`.

## Enabling the Plugin

The plugin is **enabled by default** at priority `800`. No action is needed to use it.

To disable it on a shard:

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

The plugin takes no arguments.

## Behaviour

For each pending pod, the plugin returns a score for every candidate node that passed filtering:

| Condition | Score |
|-----------|-------|
| Node name matches `pod.Status.NominatedNodeName` | 10,000,000 |
| Any other node | 0 |

The node scores from all plugins are summed; the scheduler prefers the node with the highest total. Because `NominatedNode` (10,000,000) is larger than every other score tier, it effectively pins the pod to its nominated node whenever that node is still a valid candidate:

| Score tier | Value |
|------------|------:|
| MaxHighDensity | 9 |
| ResourceType | 10 |
| Numa | 100 |
| Availability | 1,000 |
| GpuSharing | 10,000 |
| PreferNoSchedule (penalty) | 15,000 |
| NodeAssignment | 30,000 |
| Topology | 100,000 |
| K8sPlugins | 1,000,000 |
| **NominatedNode** | **10,000,000** |

## Limitations

- **No effect when there is no nomination.** Pods that have never been through preemption have an empty `NominatedNodeName`; the plugin returns `0` for every node and has no influence on placement.
- **No effect when the nominated node is not a candidate.** If the nominated node no longer passes filtering (for example, it became full or was cordoned), it is not in the candidate list and the bonus is never applied. The pod is placed on whatever node scores highest by the remaining plugins.
- **A preference, not a guarantee.** The score is added to the scores of all other node-ordering plugins. If the nominated node is filtered out or the scheduler's other constraints override it, the pod is placed elsewhere.
- **Stale nominations.** `NominatedNodeName` is set by the scheduler and cleared by the kubelet when the pod binds. A nomination is not updated if cluster state changes between cycles; a briefly stale nomination may point to a node that no longer has room.

## Implementation

Source: `pkg/scheduler/plugins/nominatednode/nominatednode.go`

- `New()` constructs the plugin with no state.
- `OnSessionOpen()` registers a single node-order function that compares `task.Pod.Status.NominatedNodeName` with each candidate node's name.
- `OnSessionClose()` does nothing.
- Score constant: `scores.NominatedNode = 10,000,000` (`pkg/scheduler/plugins/scores/scores.go`).
- Tests: `pkg/scheduler/plugins/nominatednode/nominatednode_test.go`.
