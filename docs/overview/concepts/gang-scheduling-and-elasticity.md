# Gang Scheduling and Elasticity

KAI Scheduler places workloads that have multiple pods as a group. This page covers gang scheduling, elastic workloads, and what happens when a gang loses pods.

## Gang Scheduling

Some workloads only make progress when all of their pods run at the same time. A distributed training job with eight workers cannot start with five. Gang scheduling means KAI Scheduler places the pods of such a workload together or not at all. If the cluster cannot fit the whole gang, none of its pods are scheduled, so no GPUs sit reserved by a job that cannot run.

The minimum number of pods that must be scheduled together is set on the PodGroup. See [Workloads, PodGroups and SubGroups](workloads-podgroups-and-subgroups.md).

To make several workloads one gang, see [External PodGroups](workloads-podgroups-and-subgroups.md#external-podgroups).

### Multi-Level Gang Scheduling

A workload with several parts is scheduled as a hierarchy. The PodGroup is always at the top, and SubGroups sit below it, each pointing to its parent. Each level has its own minimum: `minMember` for a leaf SubGroup, and `minSubGroup` for a SubGroup that holds other SubGroups. A level counts as ganged when enough of its direct children meet their own minimum. The workload starts when the top PodGroup is ganged. If `minSubGroup` is not set, all direct children are required.

For the full explanation of SubGroups, see [Workloads, PodGroups and SubGroups](workloads-podgroups-and-subgroups.md#multi-level-subgroups).

## Elastic Workloads

An elastic workload has a required minimum and a larger maximum. KAI Scheduler schedules the minimum first and treats everything above it as optional capacity, which is scheduled when resources are available. If the running workload falls below its minimum, the gang is evicted.

The minimum is set at two levels of a PodGroup:
- `minMember` controls how many pods are required in a flat PodGroup or leaf SubGroup.
- `minSubGroup` controls how many direct child SubGroups are required in a hierarchical PodGroup or mid-level SubGroup.

For example, a training job with eight pods and `minMember: 4` starts once four pods can be scheduled. The other four pods are elastic and join later if resources become available.

For a hierarchical example, a PodGroup with four replica SubGroups can set `minSubGroup: 3` so the workload starts once any three replicas satisfy their own `minMember` thresholds. The fourth replica remains elastic and can be scheduled later when resources are available.

The elastic part is also what a semi-preemptible workload gives up first. See [Semi-Preemptible Workloads](priority-and-preemption.md#semi-preemptible-workloads).

SubGroups are explained in [Workloads, PodGroups and SubGroups](workloads-podgroups-and-subgroups.md#multi-level-subgroups).

## Stale Gangs

A gang becomes stale when some of its pods are running but the gang minimum is no longer met. This can happen when one or more pods fail or stop running while the rest continue. It applies at each level of the hierarchy: a PodGroup or SubGroup is stale when it has running pods but no longer meets its own minimum. Without a waiting window, KAI Scheduler would evict the remaining pods at once to free resources for other workloads. In production clusters this can be disruptive.

The stale grace period is that waiting window. KAI Scheduler detects the stale state and starts a countdown before it evicts anything. This gives the workload's controller time to recover the missing pods and restore the gang.

During the grace period, the running pods are not evicted. If enough pods return to a running state within the window, the gang is no longer stale and the countdown resets. If the window ends and the gang still does not meet its minimum, KAI Scheduler evicts all running pods of the gang, and the workload becomes eligible for scheduling again.

The grace period has a cluster-wide default of 60 seconds and can be overridden per workload. A negative value disables stale eviction for that workload. For the steps, see [Run Batch Workloads](../../user/run-batch-workloads.md#set-the-stale-grace-period).

## Where to Go Next

- [Workloads, PodGroups and SubGroups](workloads-podgroups-and-subgroups.md): what a PodGroup and a SubGroup are.
- [Priority and Preemption](priority-and-preemption.md): semi-preemptible workloads, which use elastic terms.
- [Run Batch Workloads](../../user/run-batch-workloads.md): the steps to set the minimum number of pods and the stale grace period.
- [Run Elastic Workloads](../../user/run-elastic-workloads.md): an elastic workload example.
