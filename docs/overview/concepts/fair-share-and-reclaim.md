# Fair Share and Reclaim

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

How KAI Scheduler divides resources between queues and recovers them.

## What fair share is

- The fairness policy KAI Scheduler applies between queues.

## How resources are divided

- Quota, over-quota weight, priority levels, and Dominant Resource Fairness.

## Reclaim

- When and how resources are taken back from queues that use more than their share.

## Time-based fair share

- How past usage and time decay change a queue's share.

## Common scenarios

- Worked examples from the Scheduling Deep Dive.

## Sources

- [Fairness](../../fairness/README.md) (What is fair-share, resource allocation, reclaim)
- [Time-Based Fairshare](../../time-based-fairshare/README.md) (How it works)
- [Scheduling Deep Dive](scheduling-deep-dive/README.md) (Queue Priority, Reclaim, Common Scenarios)

## Open

- Settings (SchedulingShard and Helm values, Prometheus) go to the Administrator Guide.

