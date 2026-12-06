# How Scheduling Works

KAI Scheduler manages how cluster resources are distributed among queues and allocated to workloads based on resource guarantees, fair share, and priority. When resources are scarce, it uses preemption and reclaim to enforce workload priorities and guaranteed resources.

This page explains how these mechanisms work together, how scheduling decisions are made within and across queues, and how the scheduling cycle applies these rules within each scheduling shard.

## Queues and Resource Guarantees

KAI Scheduler manages cluster resources through a hierarchy of **queues**. Queues typically represent organizational units (teams, projects, or departments) and are the core resource management primitive. A parent queue divides its resources among its child queues, and workloads run in leaf queues.

Each queue has a quota and can use over-quota resources:

- **Quota** - The resources guaranteed to the queue. They are always available to it, regardless of what other queues are doing.
- **Over-quota resources** - The resources a queue can use beyond its quota when the cluster has spare capacity beyond what all quotas require.

A queue can also have a **limit**, the maximum amount of resources it can use.

This distinction between guaranteed and over-quota resources is fundamental to understanding how KAI Scheduler behaves. The sections below explain how resources are distributed between queues, how workloads compete within a queue, and what happens when queues need to recover resources from each other. For more details, see [Queues and Hierarchy](../queues-and-hierarchy.md).

### Queue Priority: Distributing Resources Between Queues

The `priority` field on a queue controls how cluster resources are distributed among sibling queues. Distribution happens in two phases:

- **Phase 1: Guaranteed quota** - Each queue receives its deserved resources. Queue priority is **irrelevant** at this stage and does not affect the guaranteed quota: all queues are treated equally and get their quota regardless of priority. Every queue gets `min(quota, requested)`.
- **Phase 2: Surplus distribution** - Any resources remaining after all quotas are satisfied are distributed by priority. Higher-priority queues receive surplus **before** lower-priority queues: all surplus goes to the highest-priority queues before any reaches the next priority level. Within the same priority level, `OverQuotaWeight` controls the proportional split. Priority always comes first: a queue with **priority=2, weight=1** gets surplus before a queue with **priority=1, weight=100**.

For how the surplus is calculated, see [Fair Share and Reclaim](../fair-share-and-reclaim.md).

The following diagram shows a 10-GPU cluster shared by three queues. In the first phase, each queue receives its guaranteed quota simultaneously, and priority plays no role. In the second phase, the 3 surplus GPUs go to the highest-priority queues first. Vision Team and LLM Team both have priority 2, so they share the surplus by weight (2:1): Vision Team (weight 2) receives 2 GPUs and LLM Team (weight 1) receives 1 GPU. Data Processing has priority 1, so it receives none:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="diagrams/queue-priority-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="diagrams/queue-priority-light.svg">
  <img alt="Queue priority controls resource distribution: guaranteed quotas are distributed regardless of priority, surplus goes to highest priority first" src="diagrams/queue-priority-light.svg">
</picture>

### Workload Priority: Scheduling Within a Queue

Once resources reach a queue, **workload priority** determines what happens inside it. The `priorityClassName` on a workload controls three things:

1. **Scheduling order** - Higher-priority workloads are scheduled first when resources become available.
2. **Preemptibility** - By default, priority < 100 is preemptible, priority >= 100 is non-preemptible. Non-preemptible workloads can only use in-quota resources, so they never consume surplus capacity.
3. **Preemption** - A higher-priority workload can evict a lower-priority preemptible workload to free up resources, but only **within the same queue**.

For more details, see [Priority and Preemption](../priority-and-preemption.md).

The following diagram shows the Vision Team's queue with a train (pri: 50) and build (pri: 100) workload already running on the GPUs. Two train workloads are submitted but cannot be scheduled because there are no free GPUs and they cannot preempt workloads with equal or higher priority. When an inference workload (pri: 125) is submitted third, it jumps to the front of the queue and preempts the running train to take its GPU:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="diagrams/workload-preemption-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="diagrams/workload-preemption-light.svg">
  <img alt="Workload priority and preemption: higher-priority inference workload preempts lower-priority train workload within the same queue" src="diagrams/workload-preemption-light.svg">
</picture>

#### Preemption Rules

For preemption to occur, **all** of these must be true:
1. The preemptor and victim are in the **same queue**.
2. The victim is **preemptible** (priority < 100 by default).
3. The victim has **strictly lower priority** than the preemptor.
4. The victim has at least one actively running pod.

#### What Preemption Cannot Do

- **Cross queue boundaries** - A workload in Queue-A can never preempt a workload in Queue-B.
- **Evict non-preemptible workloads** - Workloads with priority >= 100 are immune to preemption.
- **Evict workloads with equal or higher priority** - The preemptor must have strictly higher priority.

### Queue Priority vs Workload Priority

Queue priority and workload priority are two independent systems. The table compares them:

| Aspect | Queue Priority | Workload Priority |
|--------|---------------|-------------------|
| Set on | Queue resource | PodGroup |
| Scope | Between queues | Within a single queue |
| Affects guaranteed quota? | No | No |
| Affects surplus distribution? | Yes, order between queues | No |
| Affects preemption? | No | Yes, determines victims |
| Affects reclaim? | Yes, it affects the fair share calculations and is required for the reclaim strategy `queuePriorityInQuotaReclaim` (which is disabled by default) | No |

### Reclaim: Recovering Resources Between Queues

Preemption works within a queue, but what happens when a queue needs resources that another queue is using? That is where **reclaim** comes in. Reclaim is the only mechanism that moves resources between queues.

It enforces fair-share allocation: if a queue is using more than its fair share (over-quota), and another queue needs its guaranteed resources, the scheduler can reclaim the excess. For more details, see [Fair Share and Reclaim](../fair-share-and-reclaim.md).

#### Rules

For reclaim to occur:
1. The reclaimer and victim are in **different queues**.
2. The victim is **preemptible**.
3. The reclaiming queue is **below its fair-share or deserved quota**.
4. The victim's queue is **above its fair-share or deserved quota** (i.e., using over-quota resources), unless the opt-in `queuePriorityInQuotaReclaim` strategy applies (see below).

#### Reclaim Strategies

**In-quota resources are protected from reclamation by default.** The scheduler allows a reclaim when at least one of these two strategies is satisfied:
- **Fair share reclaim** (`MaintainFairShare`) - The victim's queue must be above its allocatable fair-share.
- **Quota reclaim** (`GuaranteeDeservedQuota`) - The reclaimer must be under its deserved quota, AND the victim's queue must be over its deserved quota.

This means a queue using only its guaranteed resources will **never** have workloads reclaimed, regardless of what other queues need, as long as this default behavior is in effect.

There is an optional reclaim strategy, which relaxes this guarantee: **queuePriorityInQuotaReclaim**. The `proportion` plugin argument `queuePriorityInQuotaReclaim` (bool, default `false`) adds a third strategy, **priority-based in-quota reclaim** (`InQuotaQueuePriority`), that weakens this guarantee for a scheduling shard that opts in. When enabled, a reclaimer can evict an in-quota victim's workload if:
- The reclaimer's queue has **strictly higher `Priority`** than the victim's queue (when queues sit in different hierarchy branches, the comparison uses the ancestor queues where the branches diverge from the lowest common ancestor).
- The reclaimer **stays within its own deserved quota** after taking the resource. This path never lets a reclaimer go over-quota by reclaiming from an in-quota victim.

This is opt-in per scheduling shard (`SchedulingShardSpec.Plugins["proportion"].Arguments`) because it weakens quota protection for lower-priority queues: a non-preemptible workload can no longer be reclaimed, so a queue can still shield itself by filling its quota with non-preemptible workloads.

#### What Reclaim Cannot Do

- **Target workloads in the same queue** - Use preemption for intra-queue priority enforcement.
- **Evict non-preemptible workloads** - Non-preemptible workloads are filtered out entirely from the reclaim victim pool.
- **Touch in-quota resources of an equal-or-higher priority queue** - A queue's in-quota workloads are only reclaimable by a strictly higher priority queue, and only when `queuePriorityInQuotaReclaim` is enabled.

## Workloads and PodGroups

Queue, priority, preemption, and reclaim all apply to a **PodGroup**, not to individual pods. A PodGroup represents the pods of one workload, so a distributed training job with 32 workers is one PodGroup, and a single pod is a PodGroup of one. The **Pod Grouper**, a component of KAI Scheduler, usually creates it automatically when the pods of the workload appear.

The Pod Grouper decides the values that the rules above and below depend on:

- **Queue** - Read from the `kai.scheduler/queue` label on the workload, then on the pod. A workload with no label goes to `default-queue`. All the pods of the group are charged to that one queue.
- **Priority and preemptibility** - Read from the `priorityClassName` label on the workload or pod, or from the priority class of the pod. If none is set, the default for the workload type is used. A priority below 100 makes the group preemptible, and the PodGroup `preemptibility` field can override that.
- **Minimum number of pods** - The number of pods that must be placed together before the group starts. It depends on the type of workload.

If you set none of these, the Pod Grouper uses defaults that depend on the type of workload. For what a PodGroup holds and how to set each value, see [Workloads, PodGroups and SubGroups](../workloads-podgroups-and-subgroups.md).

## Scheduling Shards

Scheduling shards split a cluster into independent parts. Each shard has its own scheduler instance, and that scheduler only sees the nodes, queues, and PodGroups that belong to the shard. A node belongs to one shard, and workloads in a shard run only on that shard's nodes. For more details, see [Scheduling Shards](../scheduling-shards.md).

- **Complete isolation** - Queues in different shards have no interaction.
- **Independent scheduling** - Each shard runs its own scheduling cycle (Allocate, Reclaim, Preempt, etc.).
- **Independent quotas** - A queue's quota in one shard is separate from quotas in another shard.
- **No cross-shard preemption or reclaim** - Enforcement mechanisms operate only within a shard.
- **Label-based partitioning** - Nodes, queues, and PodGroups are assigned to a shard with the `kai.scheduler/node-pool` label, whose value matches the shard's `partitionLabelValue`.

All the rules described in this guide apply **independently within each shard**.

## The Scheduling Cycle

Each scheduling cycle runs these actions in order. Each action applies the rules described above:

1. **Allocate** - Schedule workloads to available resources. No evictions. Queues that are under their quota or fair share are served before queues that are over it, then by queue priority (see [Queues and Resource Guarantees](#queues-and-resource-guarantees)). Within a queue, workload priority decides the order (see [Workload Priority](#workload-priority-scheduling-within-a-queue)).
2. **Consolidate** - Repack workloads to reduce fragmentation. Temporary eviction only if the workload can be relocated. Workloads can opt out of being moved (see [Safe to Disrupt](../../../safe-to-disrupt/README.md)).
3. **Reclaim** - Inter-queue resource recovery. Evicts over-quota preemptible workloads from other queues (see [Reclaim: Recovering Resources Between Queues](#reclaim-recovering-resources-between-queues)).
4. **Preempt** - Intra-queue priority enforcement. Evicts lower-priority preemptible workloads in the same queue (see [Preemption Rules](#preemption-rules)).
5. **StaleGangEviction** - Enforce gang scheduling requirements. Evict jobs that violate their minMember count (see [Gang Scheduling and Elasticity](../gang-scheduling-and-elasticity.md)).

This is the default order: non-disruptive actions run first (allocate, consolidate), and disruptive actions run only when needed (reclaim, preempt). The action set, execution order, and which actions are enabled can be customized per shard via the `actions` field on the `SchedulingShard` CRD. See [Scheduler Configuration Customization](../../../developer/designs/scheduler-config-customization.md).

For implementation details, such as how actions propose, simulate and commit changes, see [Action Framework](../../../developer/action-framework.md).

## Common Scenarios & FAQ

### Queue Priority and Weight

#### "My queue has higher priority, so why is it not getting more resources?"

Queue priority only affects **surplus distribution**. If all cluster resources are consumed within queues' guaranteed quotas (no surplus exists), queue priority has no effect. The only way to get resources from other queues is through reclaim, which targets over-quota preemptible workloads.

#### "How do OverQuotaWeight and queue Priority interact?"

Priority creates buckets. OverQuotaWeight distributes within a bucket.

- A queue with **priority=2, weight=1** gets surplus before a queue with **priority=1, weight=100**.
- Priority is strictly hierarchical: all surplus goes to the highest priority bucket before any reaches the next.
- `OverQuotaWeight` only matters when comparing queues at the **same** priority level.

### Preemption and Reclaim

#### "Why does my inference workload in Queue-A not preempt training in Queue-B?"

The answer combines concepts from all three sections above:

1. **Preemption is intra-queue only.** Since inference is in Queue-A and training is in Queue-B, preemption cannot apply. It only works within the same queue.

2. **Reclaim is the inter-queue mechanism**, but it has strict rules. For Queue-A to reclaim from Queue-B:
   - Queue-B's training workloads must be **preemptible** (priority < 100). The default `train` priority class (50) is preemptible, so this condition is met.
   - Queue-B must be **over its quota**. If Queue-B is using only its guaranteed resources, reclaim is blocked. The quota guarantee protects it.

3. **If Queue-B is at quota, its resources are protected.** The `GuaranteeDeservedQuota` strategy ensures that a queue at or below its deserved quota cannot be reclaimed from.

**Bottom line:** If Queue-B's training is running within quota, it is protected. Queue-A's inference workload will remain pending until resources become available through other means (Queue-B's workloads completing, cluster scaling up, or Queue-B going over-quota with preemptible workloads), unless the shard has `queuePriorityInQuotaReclaim` enabled and Queue-A has strictly higher `Priority` than Queue-B, in which case Queue-A can reclaim Queue-B's in-quota preemptible workload directly.

#### "What happens when a non-preemptible workload cannot fit in-quota?"

It stays pending. Non-preemptible workloads (priority >= 100) can only use in-quota resources. If there is not enough quota available:
- It will **not** go over-quota.
- It will **not** trigger reclaim from other queues.
- It **can** trigger preemption of lower-priority preemptible workloads in its **own queue** to free up in-quota capacity.
