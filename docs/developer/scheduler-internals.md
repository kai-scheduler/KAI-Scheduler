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

## Min Runtime Plugin Internals

### Implementation Details

The plugin implements the following functions:

- `preemptFilterFn`: Filters victims that shouldn't be preempted due to minimum runtime
- `reclaimFilterFn`: Filters victims that shouldn't have resources reclaimed due to minimum runtime
- `consolidationFilterFn`: Filters victims while their consolidation minimum runtime protects them, including elastic jobs
- `preemptScenarioValidatorFn`: Validates preemption scenarios for elastic jobs
- `reclaimScenarioValidatorFn`: Validates reclamation scenarios for elastic jobs

### Caching

The plugin maintains caches to improve performance:
- `preemptMinRuntimeCache`: Caches preemption minimum runtime values by queue
- `reclaimMinRuntimeCache`: Caches reclamation minimum runtime values by queue pair
- `consolidationMinRuntimeCache`: Caches the configured consolidation minimum runtime (or its absence) by victim queue
- `preemptProtectionCache`: Tracks jobs protected from preemption
- `reclaimProtectionCache`: Tracks jobs protected from reclamation

These caches are reset at the beginning of each scheduling session.

## Sources

- [Scheduler Core Concepts](scheduler-concepts.md)
- [Scheduler Actions Framework](action-framework.md)
- [Scheduler Plugin Mechanism](plugin-framework.md)
- [Binder](binder.md)
- [Pod Grouper](pod-grouper.md)
- [Action victim invariant prefilter](action-victim-invariant-prefilter.md)

## Open

- PodGroups and queues stay in Core Concepts.

