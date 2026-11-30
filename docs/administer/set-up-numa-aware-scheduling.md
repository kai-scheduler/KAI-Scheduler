# Set Up NUMA-Aware Scheduling

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

Prepare the nodes and enable NUMA-aware scheduling.

## Prerequisites

- The kubelet Topology Manager, CPU Manager, and Memory Manager on every NUMA worker node, the NodeResourceTopology CRD, and an exporter.

## Enable NUMA in KAI Scheduler

- Enable the `numa` plugin in the scheduling shard. The operator then deploys the NUMA placement exporter.

## Behavior by kubelet policy

- TBD: concept (Core Concepts) or here.

## Limits and troubleshooting

- Prediction limits.

## Sources

- [NUMA-Aware Scheduling](../numa/README.md) (Prerequisites, Enable NUMA in KAI, Scheduler behavior by kubelet policy, Prediction limits and troubleshooting)

## Open

- Split the 209-line page into setup (here), behavior (Core Concepts), and troubleshooting.

