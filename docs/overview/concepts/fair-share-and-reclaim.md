# Fair Share and Reclaim

Fair share is the amount of each resource that a queue is entitled to at a given moment. The scheduler calculates it for every queue in every scheduling cycle, and it uses it in two ways: to decide which queues receive resources first, and to decide when resources can be taken back from a queue that holds more than its fair share, a process called reclaim. This page explains how fair share is calculated, how reclaim works, and how time-based fair share uses the past usage of queues to adjust the calculation.

## What Fair Share Is

Fair share is the amount of each resource, GPU, CPU, and memory, that the scheduler assigns to a queue. The scheduler calculates it in every scheduling cycle, separately for each resource, from the allocatable resources of the ready nodes in the shard, minus the resources of pods that other schedulers run on those nodes.

A queue's fair share has two parts. The first is its [quota](queues-and-hierarchy.md#quota), which the queue receives first, up to what it requests. The second is a share of the surplus, which is what remains after every queue has received its quota, and which the scheduler divides by [priority](queues-and-hierarchy.md#priority-among-sibling-queues) and [over-quota weight](queues-and-hierarchy.md#over-quota-and-over-quota-weight). The request of a queue is the total of its running and pending workloads, including the workloads of its child queues. A queue never receives more than it requests, and never more than its [limit](queues-and-hierarchy.md#limit).

## How Fair Share Is Calculated

The scheduler divides the resources of the shard among the top-level queues, and each queue then divides its own fair share among its child queues in the same way, down to the leaf queues, as described in [How the Hierarchy Divides Resources](queues-and-hierarchy.md#how-the-hierarchy-divides-resources). At each level the division has two steps:

1. **Quota.** Each queue receives its quota, up to what it requests and up to its limit.
2. **Surplus.** The scheduler goes through the priorities from the highest to the lowest. The queues of one priority divide the surplus in proportion to their over-quota weights, until each of them has what it requests, and only then do the queues of the next priority receive anything. A queue with a weight of 0 receives none.

The scheduler divides in whole units, such as whole GPUs. When the weights leave a fraction, the scheduler gives it out one unit at a time, starting with the queue that has the largest leftover and then the oldest queue.

For example, take a cluster of 10 GPUs and three queues, each of which requests at least as much as its fair share:

| Queue | Priority | Quota | Weight | Fair share |
| --- | --- | --- | --- | --- |
| Vision Team | 2 | 2 | 2 | 4 |
| LLM Team | 2 | 2 | 1 | 3 |
| Data Processing | 1 | 3 | 1 | 3 |

The quotas add up to 7 GPUs, so 3 GPUs are surplus. The queues with priority 2 come first, so the 3 GPUs go to Vision Team and LLM Team, split 2 to 1 by their weights. Data Processing has a lower priority, so it receives none of the surplus. [How Scheduling Works](how-scheduling-works/README.md) shows the same example with a diagram.

With time-based fair share, the past usage of a queue lowers its share of the surplus. See [Time-Based Fair Share](#time-based-fair-share).

> **Note:** a Fair Share Simulator will be added to this page soon.

## Reclaim

A queue can end up using more than its fair share, for example when it uses surplus resources that no other queue wanted at the time. When another queue then needs resources up to its own fair share, the scheduler can take resources back from the queues that are above theirs, a process called reclaim. Reclaim is the only mechanism that moves resources between queues. It evicts only preemptible workloads, and only from queues other than the one that needs the resources, while preemption works inside a single queue. Each shard reclaims on its own.

Fair share affects reclaim in three ways:

- **Order:** queues that use less than their fair share are served before queues that use more.
- **The reclaimer:** a workload can reclaim only if its queue stays within its fair share after the workload is placed.
- **The victim:** the scheduler evicts from a queue only while the queue stays above its fair share, or above its quota when the quota is higher.

### Reclaim Strategies

A reclaim is allowed if at least one of these strategies applies:

1. **Fair share reclaim** (`MaintainFairShare`). A workload from a queue below its fair share can evict workloads from a queue that is above its fair share, as long as that queue stays above its fair share after the eviction.
2. **Quota reclaim** (`GuaranteeDeservedQuota`). A workload from a queue under its quota can evict workloads from a queue that is over its quota, as long as that queue stays over its quota after the eviction.

In both strategies the scheduler also checks the saturation ratio, which is the allocated resources divided by the fair share. If the reclaiming queue would end up above its fair share, its ratio must remain lower than the ratio of every sibling queue that the reclaim affects. This check applies at every level of the hierarchy, so a reclaim never makes the reclaiming queue more saturated than its siblings.

> **Note:** because of the hierarchy and the priority and weight settings of the queues, a queue can have fewer resources than its siblings and still receive nothing through reclaim.

Both strategies only reclaim over-quota resources. A queue that uses only its guaranteed quota is normally never a reclaim victim. Enabling the `queuePriorityInQuotaReclaim` plugin argument (see [Configuration](../../administer/configure-fair-share-and-reclaim.md)) adds a third, opt-in strategy: **priority-based in-quota reclaim** (`InQuotaQueuePriority`). A queue can then reclaim in-quota resources from another queue with a strictly lower priority, as long as the reclaiming queue stays within its own quota. See [How Scheduling Works](how-scheduling-works/README.md#reclaim-strategies) for the details.

### What Else Limits a Reclaim

- The reclaiming workload must fit within the fair share of its queue. A non-preemptible workload must also stay within the quota of its queue.
- A workload can be protected from reclaim for a set time with a minimum runtime. See [Configure Minimum Runtime](../../administer/configure-minimum-runtime.md).

## Time-Based Fair Share

Time-based fair share lets the scheduler take the past usage of each queue into account when it divides the surplus. Without it, two queues with the same over-quota weight and constant demand receive the same fair share in every cycle, whatever each of them used before, and the queue that already holds the resources can keep them. With it, a queue that used more resources in the recent past receives a smaller share of the surplus than a queue that used less, so over time the queues take turns. Because reclaim follows fair share, a queue that has been starved over time can then reclaim resources from the queues that used a lot of them.

Only the surplus is affected. Quota is always assigned first, and priority is applied before weights, so past usage never lowers the quota of a queue or changes the order of the priorities. The feature is off until an administrator configures a usage database. See [Configure Time-Based Fair Share](../../administer/configure-time-based-fair-share.md).

### How Usage Is Collected

The pod group controller records the resources of each PodGroup in its status, and the queue controller adds them up for each queue and publishes them as metrics, which Prometheus collects continuously and stores. KAI can deploy its own Prometheus instance in the cluster, or you can use an external one. See [Configure Time-Based Fair Share](../../administer/configure-time-based-fair-share.md).

The scheduler queries Prometheus once a minute, calculates the usage of every queue, and keeps the result in memory, so each scheduling cycle reads stored data and a slow Prometheus does not slow down scheduling.

### The Usage Window

The usage window is the period of history that counts. A sliding window covers the most recent period and moves forward with time, and a tumbling window covers a fixed period that starts at a set time, with usage starting again at each boundary. The default is a sliding window of one week.

### Time Decay

If a half-life is configured, the scheduler applies an [exponential time decay](https://en.wikipedia.org/wiki/Exponential_decay) formula, which gives more weight to recent usage than to past usage. For a half-life of one hour, usage that happened an hour ago, for example 1 GPU-second, counts half as much as a GPU-second that was consumed just now. Decay is off unless a half-life is set.

The scheduler applies the following formula to historical usage:

$$U = 0.5^{\frac{\Delta{t}}{t_{1/2}}}*A$$

Where:

- $U$ is the usage
- $t_{1/2}$ is the half-life constant set by the user
- $\Delta{t}$ is the time elapsed since that usage
- $A$ is the allocated resource

### Normalized Usage

The scheduler then normalizes the usage of each queue to the cluster capacity for the same window, with the same decay applied. The capacity comes from the node capacity metrics of kube-state-metrics. For example, in a cluster with 10 GPUs and a window of 10 hours, a queue that consumed 24 GPU hours, whether 8 GPUs for 3 hours or 12 GPUs for 2 hours, gets a normalized usage of 0.24, which is 24 GPU hours out of a potential 100. This normalization ensures that a small amount of usage relative to the size of the cluster does not result in a heavy penalty.

### How Usage Changes Fair Share

In the surplus step, the scheduler gives each queue that still wants resources a weight that combines its over-quota weight with its normalized usage:

$$P = \max\{W' + k \cdot (W' - U'),\ 0\}$$

Where:

- $W'$ is the over-quota weight of the queue divided by the total weight of the queues that still want resources in that round
- $U'$ is the normalized usage of the queue
- $k$ is the `kValue` setting of the scheduling shard

Each queue receives a part of the surplus in proportion to $P$. A queue whose usage is lower than its share of the weight receives more than its plain share, and a queue whose usage is higher receives less, down to nothing. A higher `kValue` makes usage count more. Without usage, or with a `kValue` of 0, the result is the same as without time-based fair share. The scheduler does this separately for each resource.

For example, take 10 GPUs and two queues with no quota, an over-quota weight of 1, and requests larger than the cluster, with `kValue` set to 1. Queue A used 30 percent of the cluster capacity in the window, and Queue B used none. Without time-based fair share, each queue would receive 5 GPUs. With it, the weight of A is 0.5 + 1 × (0.5 − 0.3) = 0.7 and the weight of B is 1.0, so the surplus divides roughly 41 to 59 percent, which is 4 GPUs for A and 6 GPUs for B in whole units.

### Example

The following plot shows the GPU allocation over time in a 16-GPU cluster with two queues. Each queue has 0 quota and an over-quota weight of 1 for GPUs, and each tries to run 16-GPU, single-pod jobs.

![Time-based fairshare GPU allocation over time](images/results.png)

*Time units are intentionally omitted*

In the top panel, one queue at a time runs its job on all 16 GPUs. In the bottom panel, the fair share of the running queue falls while the fair share of the waiting queue rises. When the fair share of the waiting queue reaches 16, the allocation switches to it, and the queues keep alternating. To explore this behavior over time, see the [time-based fair share simulator](../../../cmd/time-based-fairshare-simulator/README.md).

## Where to Go Next

- [Configure Fair Share and Reclaim](../../administer/configure-fair-share-and-reclaim.md): the reclaim settings.
- [Configure Time-Based Fair Share](../../administer/configure-time-based-fair-share.md): how to set up time-based fair share.
- [Troubleshoot Time-Based Fair Share](../../troubleshooting/troubleshoot-time-based-fair-share.md): fixing problems with time-based fair share.
- [How Scheduling Works](how-scheduling-works/README.md): how fair-share allocation, reclaim, and preemption interact.
