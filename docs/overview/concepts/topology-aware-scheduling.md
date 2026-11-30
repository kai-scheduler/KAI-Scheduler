# Topology-Aware Scheduling

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

How KAI Scheduler places pods close together, using the layout of the data center.

## Why topology matters

- Placement affects communication between pods.

## Topological information

- The node labels and the Topology object.

## Constraints

- Required and preferred placement.

## Scheduling strategy

- How the scheduler chooses among domains.

## Multi-level topology

- Constraints across subgroups and levels.

## Segment-based placement

- Splitting a workload into segments.

## Sources

- [Topology Aware Scheduling](../../topology/README.md)
- [Multi-Level Topology Aware Scheduling](../../topology/multilevel.md)
- [Segment-Based Topology Placement](../../topology/segments.md)

## Open

- The topology folder has three pages with examples. Split concept from steps (User Guide: Use Topology-Aware Scheduling).

