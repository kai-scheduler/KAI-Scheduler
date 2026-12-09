# Submit a Workload

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

Submit a first workload and the settings every workload needs.

## Before you begin

- A queue. A fresh install creates `default-queue`. See [Queues and Hierarchy](../overview/concepts/queues-and-hierarchy.md).
- A dedicated namespace. Do not use the `kai-scheduler` namespace for workload submission (moved from the Quickstart warning "Workload namespaces").

## The required settings

- The queue label `kai.scheduler/queue` and `schedulerName: kai-scheduler`. Example from the Quickstart: label `kai.scheduler/queue: default-queue` on the pod or workload, and `schedulerName: kai-scheduler` in the pod specification, so the pod is placed in the queue and managed by KAI Scheduler (moved from the Quickstart section "Assigning Pods to Queues").
- The label can be on the pod or on the top-level workload object (the workload object is checked first). With no label, the workload goes to `default-queue` (read from the pod grouper code, not documented today).
- Use a leaf queue. A workload on a parent queue is skipped by the scheduler.
- If the queue does not exist, the workload stays pending (see Troubleshoot Pending Workloads).

## Submit a pod

- A CPU pod and a GPU pod, with the check that each one is scheduled.

## Choose a priority

- The priority classes and the default.

## Sources

- [Quickstart](../getting-started/quickstart/README.md)
- [Workload Priority](../overview/concepts/priority-and-preemption.md) (Usability, Example)

## Open

- How this page differs from the Quickstart, which only proves that the install works.

