# Node Assignment Plugin

## Overview

The `nodeassignment` plugin lets an administrator assign nodes to leaf queues with a node label. A pod then prefers nodes assigned to its own queue, then nodes that are not assigned to any queue, and last nodes assigned to other queues.

The plugin also keeps non-preemptible pods of other queues off assigned nodes, so those nodes hold only pods that the owning queue can get back by reclaim.

## Enabling the Plugin

The plugin is **off by default**. It is registered in [`factory.go`](../../pkg/scheduler/plugins/factory.go), so the scheduler can load it, but it is not in the operator's default plugin list (see [Scheduler configuration customization](../operator/scheduler-config-customization.md)) or in the scheduler's built-in fallback configuration in [`scheduler_conf_util.go`](../../pkg/scheduler/conf_util/scheduler_conf_util.go).

Turn it on by adding it under `spec.plugins` on the `SchedulingShard`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    nodeassignment: {}
```

A plugin that is not in the default list is enabled with priority `0` unless you set `enabled` or `priority`.

When installing via Helm, the same settings go under `scheduler.plugins` in your values file.

Then label the nodes. The label value is the name of a leaf queue:

```sh
kubectl label node node-1 kai.scheduler/assigned-queue=team-a
```

## Configuration

| Argument | Default | Meaning |
|---|---|---|
| `labelKey` | `kai.scheduler/assigned-queue` | The node label that holds the owning queue's name |

An empty `labelKey` falls back to the default.

```yaml
spec:
  plugins:
    nodeassignment:
      arguments:
        labelKey: example.com/owner-queue
```

## Behaviour

At the start of each scheduling session, the plugin reads the label from every node:

- A node without the label is **unassigned**.
- A node whose label names a leaf queue in this shard is **owned** by that queue.
- A node whose label names anything else (a queue that doesn't exist in the shard, a parent queue, or an empty value) is still treated as assigned, but no queue owns it. The scheduler logs a warning that lists these nodes.

### Scoring

For each pod and candidate node, the plugin adds:

| Node | Score |
|---|---|
| Owned by the pod's queue | 60,000 (`2 * scores.NodeAssignment`) |
| Unassigned | 30,000 (`scores.NodeAssignment`) |
| Owned by another queue, or assigned with an invalid label | 0 |

The queue is the queue of the pod's PodGroup.

### Filtering

The plugin also adds a predicate. A pod can't be placed on an assigned node when all of these hold:

- The pod's PodGroup belongs to a different queue than the node's owner (or the node has no valid owner).
- The PodGroup is not preemptible. Semi-preemptible PodGroups count as non-preemptible here, because their protected core can change. See [Preemptibility](../priority/README.md#preemptibility).

Preemptible pods of other queues can still run on an owned node, at the lowest score. The pod gets the fit error "node(s) are assigned to another queue; non-preemptible pods of other queues are not allowed".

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

Each step of 30,000 outweighs every lower tier combined, including the largest `tainttoleration` penalty (18,600). So a pod goes to a node of its own queue before an unassigned node, even if the unassigned node is better packed or the pod fits there on idle resources only. Topology, pod affinity, node affinity and a nominated node still outweigh node assignment.

## Limitations

- **A preference, not a reservation.** Pods of other queues can still use owned nodes when they are the best or only fit. Only non-preemptible pods are kept off.
- **No eviction.** The plugin doesn't evict anything. A pod from another queue that is already running on an owned node stays there until an action such as `reclaim` evicts it.
- **Leaf queues only.** Assigning a node to a parent queue makes it an assigned node that no queue owns: no pod prefers it, and non-preemptible pods can't use it.
- **One owner per node.** The label holds one queue name.

## Implementation

Source: [`pkg/scheduler/plugins/nodeassignment/nodeassignment.go`](../../pkg/scheduler/plugins/nodeassignment/nodeassignment.go).

- `New` reads the `labelKey` argument.
- `OnSessionOpen` builds the node-to-queue map (`buildOwners`), then registers `nodeOrderFn` with `AddNodeOrderFn` and `predicateFn` with `AddPredicateFn`.
- The session adds the scores of all node order functions in `NodeOrderFn` in [`session_plugins.go`](../../pkg/scheduler/framework/session_plugins.go), and rejects a node when any predicate function fails in `PredicateFn` in the same file.
- Tests: [`nodeassignment_test.go`](../../pkg/scheduler/plugins/nodeassignment/nodeassignment_test.go).
