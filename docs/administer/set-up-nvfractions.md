# Set Up NvFractions

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

Prepare the cluster for NvFractions and enable it.

## Prerequisites

- NRI, CDI, NVIDIA driver `r615` or newer, and NVIDIA GPU Operator v26.7.1 or newer. The preparation steps are parked in the staging file.

## Enable NvFractions

- `--set global.nvFractions.set=true`. KAI Scheduler installs gpu-fractioning as a Helm subchart.

## Configure the gpu-fractioning subchart

- The values that are not propagated from KAI, and air-gapped mirroring.

## Check that it works

- The `GpuFractioningConfig` status and the node condition `gpu-fractioning.nvidia.com/Ready`.

## Sources

- [GPU Sharing](../gpu-sharing/README.md) (Install with NvFractions, Configure the gpu-fractioning subchart, NvFractions readiness)
- [NvFractions GPU Sharing](../gpu-sharing/nv-fraction/README.md)
- [KAI Operator](../operator/README.md) (Installing gpu-fractioning)

## Open

- Whether CDI is a requirement, and how the GPU Operator rolls out a driver change.
- The operator page overlaps with the gpu-fractioning install; see the plans.

