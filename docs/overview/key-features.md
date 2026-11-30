# Key Features

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

The feature index. Each feature gets one line, and links to its concept page, its Administrator Guide setup page, and its User Guide page.

## How to read this page

- One line per feature, then links onward: concept, setup, use.
- This page also tells readers which features need extra setup after the basic installation (see Prerequisites for Features).

## Queues, fairness and priority

- Hierarchical queues.
- Resource distribution: quotas, over-quota weights, limits, and priorities per queue.
- Fairness policies: Dominant Resource Fairness and reclaim.
- Time-based fairshare.
- Workload priority, and the separation of priority and preemptibility.
- Min-guaranteed runtime.
- Workload consolidation, bin packing and spread scheduling.

## Workloads

- Batch scheduling (gang scheduling).
- Elastic workloads.
- Hierarchical PodGroups.
- Background pods.
- Workload signatures, for large multi-pod submissions.

## Hardware and placement

- GPU sharing.
- Dynamic Resource Allocation (DRA), including NVIDIA GB200 and GB300.
- Topology-aware scheduling.
- NUMA-aware scheduling and in-place pod resize.
- Cloud and on-premise support, including autoscalers such as Karpenter.

## Operations

- Scheduler explainability, through Kubernetes Events.

## Sources

- [README](../../README.md) Key Features list (about 21 bullets)
- Concept pages in [Core Concepts](concepts/README.md)

## Open

- Which features are experimental?
- Features with no concept page today: bin packing and spread, workload consolidation, workload signatures, scheduler explainability.
- Later: turn the list into a support matrix (the deck plans a matrix and a configurator).
- Check the grouping with the repo owner.

