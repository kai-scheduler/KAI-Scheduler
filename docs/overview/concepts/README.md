# Core Concepts

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

These pages explain how KAI Scheduler works and why. They do not contain setup or how-to steps. Those are in the Administrator Guide and the User Guide.

Start with How Scheduling Works, which tells the whole story once. The other pages are in two groups: the main concepts and the features you can turn on. Each page builds only on the ones before it.

## Start Here

- [How Scheduling Works](how-scheduling-works/README.md): a guided tour of how queues, quotas, priority, reclaim, and the scheduling cycle work together, with worked scenarios.

## Main Concepts

- [Queues and Hierarchy](queues-and-hierarchy.md): how resources are organized between teams.
- [Workloads, PodGroups and SubGroups](workloads-podgroups-and-subgroups.md): the unit the scheduler schedules, and how a workload gets one.
- [Scheduling Shards](scheduling-shards.md): how a cluster is split into independent scheduling domains.
- [Fair Share and Reclaim](fair-share-and-reclaim.md): how resources are divided and recovered.
- [Priority and Preemption](priority-and-preemption.md): how workloads are ordered and when they can be preempted.
- [Gang Scheduling and Elasticity](gang-scheduling-and-elasticity.md): how groups of pods are scheduled together, and how a group can grow and shrink.
- [Placement Strategies](placement-strategies.md): bin packing, spread, and consolidation.

## Features

- [GPU Sharing](gpu-sharing.md): how several workloads share a GPU.
- [Topology-Aware Scheduling](topology-aware-scheduling.md): how placement follows the data center layout.
- [Dynamic Resource Allocation (DRA)](dynamic-resource-allocation.md): how KAI Scheduler uses Kubernetes ResourceClaims.
- [NUMA-Aware Scheduling](numa-aware-scheduling.md): how placement keeps CPUs, memory, and GPUs in the same NUMA zone.
- [In-Place Resize](in-place-resize.md): how the scheduler handles a running pod that is resized without a restart.

## Sources

- The existing pages named in each concept page.

## Open

- Order decided 2026-12-01: How Scheduling Works first (it is the only page already written as a narrative), then queues, fair share and priority, then PodGroups and gang scheduling, then placement, then the cycle and extensibility. Grouping follows Key Features.
- How Scheduling Works was the Scheduling Deep Dive and is renamed. It covers queues, queue priority, workload priority, reclaim, shards, and the cycle, so it overlaps with Queues and Hierarchy, Fair Share and Reclaim, Priority and Preemption, and The Scheduling Cycle. Decision to confirm: keep it whole as the tour, and make those four pages shorter, covering only detail beyond the tour. No content is cut until each page is reviewed. TBD: it does not cover gang scheduling, placement, topology, GPU sharing, or DRA. Extend it later or say plainly that it covers resource sharing.
- New page: PodGroups (the pages mention PodGroups but none owned the idea). Its content comes from the PodGroups section of Gang Scheduling and Elasticity.
- Page count and the Glossary home are still undecided.
- Regrouped 2026-12-02 by kind of idea (objects, rules, features, inside) instead of by goal. NUMA-Aware Scheduling and In-Place Resize each get their own page (outlines; only section headings of their source pages were read). Placement Strategies stays under Rules and Topology-Aware Scheduling is under Features. The Prerequisites feature table still lists MPS and HAMi-core, which are covered by GPU Sharing.
- Open question (2026-12-03): where The Scheduling Cycle and Extensibility belong. They are removed from this section for now. The pages [scheduling-cycle.md](scheduling-cycle.md) and [extensibility.md](extensibility.md) still exist and are not deleted. Extensibility is mostly developer content, and the Scheduling Cycle may stay here as a short user-level page. See the internal plans file.
