# Core Concepts

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

These pages explain how KAI Scheduler works and why. They do not contain setup or how-to steps. Those are in the Administrator Guide and the User Guide.

## Concepts

- [The Scheduling Cycle](scheduling-cycle.md): how the scheduler decides, step by step.
- [Queues and Hierarchy](queues-and-hierarchy.md): how resources are organized between teams.
- [Fair Share and Reclaim](fair-share-and-reclaim.md): how resources are divided and recovered.
- [Priority and Preemption](priority-and-preemption.md): how workloads are ordered and when they can be preempted.
- [Gang Scheduling and Elasticity](gang-scheduling-and-elasticity.md): how groups of pods are scheduled together.
- [Topology-Aware Scheduling](topology-aware-scheduling.md): how placement follows the data center layout.
- [GPU Sharing](gpu-sharing.md): how several workloads share a GPU.
- [Placement Strategies](placement-strategies.md): bin packing, spread, and consolidation.
- [Dynamic Resource Allocation (DRA)](dynamic-resource-allocation.md): how KAI Scheduler uses Kubernetes ResourceClaims.
- [Extensibility](extensibility.md): how actions and plugins extend the scheduler.
- [Scheduling Deep Dive](scheduling-deep-dive/README.md): the whole picture, with scenarios.

## Sources


## Open

- Page count: about 10 was the plan. Confirm with the repo owner.
- Scheduling Deep Dive: it already explains queues, queue priority, workload priority, reclaim, shards and the scheduling cycle in one page, so it overlaps with four of the pages above. Both are kept for now. TBD: split it into the concept pages and keep the scenarios as the capstone, or keep it whole and drop the overlapping pages.
- Glossary: the deck puts it at the end of Concepts. Not decided.

