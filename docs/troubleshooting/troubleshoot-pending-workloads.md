# Troubleshoot Pending Workloads

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

Find out why a workload stays pending.

## Start here

- Read the pod events and the PodGroup status.

## Common causes

- The pod does not use `schedulerName: kai-scheduler`. A pod with no queue label is not a cause: it goes to `default-queue` (read from the pod grouper code).
- The queue does not exist: the PodGroup shows `QueueDoesNotExist: Queue '<name>' does not exist`. This also happens when the queue was deleted, or when its parent queue was deleted (tested on a cluster 2026-12-01). The workload is scheduled once the queue exists again.
- The workload is on a parent queue. The scheduler skips workloads on queues that have children (read from the scheduler code, not tested).
- The queue is at its limit: the PodGroup shows `OverLimit`, for example "Limit is 0.1 cores, currently 0.3 cores allocated and workload requested 0.1 cores". A queue that leaves out a resource has a limit of `0` for it.
- The queue is at its quota, and the workload cannot go over quota (non-preemptible workloads stay in quota).
- Reclaim is blocked because the other queue is within its quota.
- A node selector, affinity, or taint stops placement. Fractional pods need a toleration for the GPU taint (parked note).
- The cluster has not enough free resources.

## Check the scheduler

- Operator status and logs. See the Administrator Guide.

## Sources

- [How Scheduling Works](../overview/concepts/how-scheduling-works/README.md) (Common Scenarios and FAQ)
- [kai-pending skill](../../.agents/skills/kai-pending/SKILL.md)

## Open

- The kai-pending agent skill already encodes a pending-diagnosis flow. Decide whether it is a source for this page.

