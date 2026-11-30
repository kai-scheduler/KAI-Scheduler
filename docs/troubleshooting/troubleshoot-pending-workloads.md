# Troubleshoot Pending Workloads

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

Find out why a workload stays pending.

## Start here

- Read the pod events and the PodGroup status.

## Common causes

- The pod has no queue label or does not use `schedulerName: kai-scheduler`.
- The queue is at its quota, and the workload cannot go over quota (non-preemptible workloads stay in quota).
- Reclaim is blocked because the other queue is within its quota.
- A node selector, affinity, or taint stops placement. Fractional pods need a toleration for the GPU taint (parked note).
- The cluster has not enough free resources.

## Check the scheduler

- Operator status and logs. See the Administrator Guide.

## Sources

- [Scheduling Deep Dive](../overview/concepts/scheduling-deep-dive/README.md) (Common Scenarios and FAQ)
- [kai-pending skill](../../.agents/skills/kai-pending/SKILL.md)

## Open

- The kai-pending agent skill already encodes a pending-diagnosis flow. Decide whether it is a source for this page.

