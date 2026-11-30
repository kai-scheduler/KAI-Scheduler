# Gang Scheduling and Elasticity

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

How groups of pods are scheduled together, and how a group can grow and shrink.

## PodGroups

- What a PodGroup is and how workloads get one.
- External PodGroups.

## Gang scheduling

- All pods of a group are scheduled together or not at all.
- Minimum members and subgroups.

## Hierarchical PodGroups

- Multi-level workloads.

## Elastic workloads

- Scaling a workload between a minimum and a maximum.

## Sources

- [Batch Scheduling](../../batch/README.md)
- [Elastic Workloads](../../elastic/README.md)
- [Pod Grouper](../../developer/pod-grouper.md)

## Open

- Hierarchical PodGroups has a design document only (docs/developer/designs/hierarchical-podgroup). Needs a user-level source.

