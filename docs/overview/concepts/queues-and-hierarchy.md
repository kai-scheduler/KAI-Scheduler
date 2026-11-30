# Queues and Hierarchy

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

What a queue is and how queues organize resources between teams.

## What a queue is

- A queue represents a share of the cluster for a team or project, and every workload belongs to one.

## Parent and leaf queues

- Parent queues organize resources among their children. Only leaf queues are used for scheduling workloads.

## Queue attributes

- Quota, queue priority, over-quota weight, and limit.

## Queues and PodGroups

- How a workload reaches its queue (the queue label).

## Sources

- [Scheduling Queues](../../queues/README.md) (attributes, resource configuration)
- [Scheduling Deep Dive](scheduling-deep-dive/README.md) (Queues and Resource Guarantees)

## Open

- The steps to configure queues go to the Administrator Guide: Configure Queues, Quota, and Limits.
- The queue section in the Quickstart is TBD and moves here.

