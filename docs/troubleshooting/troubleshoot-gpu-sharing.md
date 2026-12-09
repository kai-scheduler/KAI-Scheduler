# Troubleshoot GPU Sharing

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

Fix problems with fractional GPU workloads.

## A fractional pod is rejected

- The admission rules.

## A fractional pod stays pending

- The `GpuFractioningConfig` status and the node condition `gpu-fractioning.nvidia.com/Ready`.
- The GPU taint toleration.

## Helm render fails when enabling NvFractions

- Do not combine `global.nvFractions.set=true` with another explicit mode.

## HAMi-core and MPS problems

- TBD.

## Sources

- [GPU Sharing](../gpu-sharing/README.md) (Troubleshooting)
- [NvFractions GPU Sharing](../gpu-sharing/nv-fraction/README.md)

