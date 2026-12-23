# NodeAssignment Plugin

## Overview

The `nodeassignment` plugin lets admins assign nodes to queues with a node label, so a queue's quota is backed by whole nodes that other queues can't fragment.
An assignment is soft: other queues can still borrow an assigned node with preemptible pods while its owner doesn't need it.

For an assigned node, pods of the owning queue are *native* and pods of other queues are *foreign*.
The plugin applies two rules:

- **Scoring**: pods prefer nodes owned by their queue, then unassigned nodes, then nodes owned by other queues.
- **Filtering**: foreign non-preemptible pods are not allowed on assigned nodes.
  Semi-preemptible pods count as non-preemptible here, since their non-preemptible core can change.

Together these keep assigned nodes free of pods the owner can't reclaim.
When the owner needs its nodes back, it reclaims the borrowed pods under the usual [reclaim rules](../fairness/README.md).

The plugin is off by default and is an alpha feature.

## Usage

### Assign a node

Label the node with the name of a leaf queue:

```bash
kubectl label node <node-name> kai.scheduler/assigned-queue=<queue-name>
```

A node belongs to at most one queue. Remove the label to unassign it.

### Turn on the plugin

With the operator, add the plugin to the `SchedulingShard`:

```yaml
spec:
  plugins:
    nodeassignment: {}
```

Without the operator, add it to the scheduler configuration (`scheduler-config` ConfigMap):

```yaml
tiers:
- plugins:
  # other plugins...
  - name: nodeassignment
```

### Configuration Parameters

| Parameter | Description | Default |
|-----------|-------------|---------|
| `labelKey` | Node label that assigns a node to a queue | `kai.scheduler/assigned-queue` |

For example, to use a different label:

```yaml
spec:
  plugins:
    nodeassignment:
      arguments:
        labelKey: example.com/owner-queue
```

## Scoring

Node assignment outweighs GPU sharing, node availability, packing and `PreferNoSchedule` taints.
Topology, pod affinity, preferred node affinity and a pod's nominated node outweigh it.

## Invalid assignments

A label is invalid when its value is not a leaf queue in the node's scheduling shard: the queue doesn't exist, isn't a leaf, or belongs to another shard.
An invalidly labeled node is treated as owned by a queue that doesn't exist: no pod is native to it, and foreign non-preemptible pods are kept off it.
This keeps a node from being fragmented while its queue is still being created.
The scheduler logs a warning that lists invalid labels.

## Planning assignments

- Leave enough unassigned nodes for the queues that don't own nodes, so they can still run non-preemptible pods.
  The scheduler doesn't check this.
- To keep a queue's quota available through node failures and maintenance, assign it a spare node or two.
- For topology-constrained jobs, assign nodes in the same topology domain.

## Limitations

- Foreign pods within their queue's quota are protected from reclaim, like anywhere else.
  If such a pod borrows an assigned node, the owner can't reclaim it.
- Non-preemptible foreign pods that were running before a node was assigned stay on it.
- Squatters protected by [min-runtime](minruntime.md) or a preemption delay keep the node until their protection ends.
- A queue can still fragment its own nodes with its own non-preemptible pods.
- Assignments are to leaf queues only.

## Hard dedication with taints

Node assignment is soft by design. To dedicate nodes to a queue completely, so no other queue can use them, use taints and tolerations instead:

```bash
kubectl taint node <node-name> dedicated=<queue-name>:NoSchedule
kubectl label node <node-name> dedicated=<queue-name>
```

Then give the queue's pods a matching toleration, and a node selector if they must not run anywhere else:

```yaml
spec:
  tolerations:
  - key: dedicated
    operator: Equal
    value: <queue-name>
    effect: NoSchedule
  nodeSelector:
    dedicated: <queue-name>
```

Every pod of the queue needs these, for example from an admission webhook.
Unlike node assignment, the nodes stay idle while the queue doesn't use them.
