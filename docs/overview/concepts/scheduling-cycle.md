# The Scheduling Cycle

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

How the scheduler runs, at a user level.

## The cycle at a glance

- Cache sync, snapshot, session, actions, session close.
- How often it runs (`schedulePeriod`).

## The actions

- Allocate, Consolidate, Reclaim, Preempt, and StaleGangEviction, in this order.
- What each action does for a workload, in plain terms.

## Scheduling shards

- What a shard is and why a cluster might have more than one.

## Going deeper

- Scheduler Internals in Develop, for the cache, snapshots, sessions, and statements.
- The Scheduling Deep Dive.

## Sources

- [Scheduler Core Concepts](../../developer/scheduler-concepts.md) (The Scheduling Cycle, user-level part only)
- [Scheduling Deep Dive](scheduling-deep-dive/README.md) (The Scheduling Cycle, Scheduling Shards)

## Open

- The eight internal concepts (cache, snapshots, sessions, actions, plugins, statements, scenarios, BindRequests) go to Develop, not here.

