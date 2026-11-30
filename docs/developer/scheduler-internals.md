# Scheduler Internals

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

The internal concepts of the scheduler.

## The scheduling cycle in detail

- Cache sync, snapshot, session, actions.

## Cache and snapshots

- Responsibilities and why snapshots matter.

## Sessions

- Responsibilities.

## Actions and plugins

- How they fit.

## Statements and the transaction model

- Commit and discard.

## Scenarios and BindRequests

- What they are.

## Sources

- [Scheduler Core Concepts](scheduler-concepts.md)
- [Scheduler Actions Framework](action-framework.md)
- [Scheduler Plugin Mechanism](plugin-framework.md)
- [Binder](binder.md)
- [Pod Grouper](pod-grouper.md)
- [Action victim invariant prefilter](action-victim-invariant-prefilter.md)

## Open

- PodGroups and queues stay in Core Concepts.

