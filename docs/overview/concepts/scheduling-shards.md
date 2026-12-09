# Scheduling Shards

A cluster can be split into separate groups of nodes. Each group is a scheduling shard. A shard has its own scheduler, and that scheduler only sees the nodes, queues, and PodGroups that belong to the shard. Shards are useful when different parts of a cluster need to be scheduled separately, for example GPU nodes, CPU nodes, and high-memory nodes, each with its own queues and its own scheduler settings.

## How a Shard Selects Its Resources

Each `SchedulingShard` makes the KAI operator create a separate scheduler deployment. That scheduler filters resources by the `partitionLabelValue` of the shard, and it only considers resources with matching labels:

- **Nodes** - A node carries the label `<nodePoolLabelKey>=<partitionLabelValue>`.
- **Queues** - A queue carries the same label.
- **PodGroups** - A PodGroup carries the same label.

The `nodePoolLabelKey` is configurable in the global configuration (default: `kai.scheduler/node-pool`). For example, with the default configuration, nodes are labeled as `kai.scheduler/node-pool=gpu-nodes`.

## What Belongs to a Shard

- **Nodes** - A node has one value for the label, so it belongs to one shard.
- **Queues** - Each shard has its own queues, and the quotas in one shard are separate from the quotas in another.
- **Workloads** - You put the label on your workload, or on its pods. The PodGroup that is created for it gets the same label, and so it belongs to that shard. You can change the label on the PodGroup later to move it to another shard. The queue of the PodGroup must be in the target shard.

A node, queue, or PodGroup that does not carry the label belongs to the default shard. One whose label has a value that no shard uses belongs to no shard, and no scheduler handles it. A PodGroup like that stays pending and gets no scheduling condition.

A workload, its queue, and its nodes must be in the same shard. A shard's scheduler only loads the queues that carry its label, so a PodGroup that names a queue in another shard stays pending with the `QueueDoesNotExist` condition. This is true in both directions. A PodGroup in a shard cannot use a queue without the label, and a PodGroup without the label cannot use a queue that has one. Nodes work the same way: a workload cannot run on a node of another shard, even when the pod selects that node.

## What Is Separate in Each Shard

- **The scheduling cycle** - Each shard runs its own cycle of actions, such as allocate, reclaim, and preempt. See [The Scheduling Cycle](scheduling-cycle.md).
- **The resources** - A shard divides only the resources of its own nodes among its own queues. Queues in different shards do not affect each other.
- **Preemption and reclaim** - They work only inside a shard. A workload in one shard can never preempt or reclaim from a workload in another.

All the scheduling concepts, such as quota, priority, and fair share, apply independently within each shard.

## What a Shard Configures

A shard is defined by a `SchedulingShard`, a cluster-scoped custom resource in the API group `kai.scheduler` (version `v1`). See the [CRD Reference](../../reference/crd-reference.md). The `SchedulingShard` resource holds the settings of a shard:

- **Partition label value** - Selects the nodes, queues, and PodGroups of the shard.
- **Placement strategy** - The strategy for CPU and GPU. See [Placement Strategies](placement-strategies.md).
- **`kValue`** - A setting of the fair-share calculation, which time-based fair share uses. See [Fair Share and Reclaim](fair-share-and-reclaim.md).
- **Minimum runtime** - The minimum time a workload runs before it can be preempted or reclaimed. See [Configure Minimum Runtime](../../administer/configure-minimum-runtime.md).
- **Queue depth per action** - How many jobs each action tries for each queue.
- **Plugins and actions** - The plugins and actions that run in the shard, with their order and arguments. See [Extensibility](extensibility.md).
- **Scheduler arguments and memory settings** - Settings for the scheduler of the shard.
- **Usage database settings** - Settings that time-based fair share uses. See [Configure Time-Based Fair Share](../../administer/configure-time-based-fair-share.md).
- **Scenario search budgets** - The time limits for the search for scheduling scenarios. This setting is alpha.

## The Default Shard

The default shard takes everything that does not carry the label: nodes, queues, and PodGroups. The Helm chart creates it on install, unless `defaultShard.enabled` is set to false.

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
```

## Where to Go Next

- [How Scheduling Works](how-scheduling-works/README.md) - How the scheduling concepts interact within and across shards.
- [Manage Scheduling Shards](../../administer/manage-scheduling-shards.md) - The steps to create and use shards.
