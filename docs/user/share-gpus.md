# Share GPUs

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

Request a fraction of a GPU for a workload.

## Before you begin

- The administrator chose a GPU sharing mode. See the GPU Sharing concept page and Set Up GPU Sharing.

## Choose an annotation style

- `gpu-fraction`, `gpu-memory`, and the NvFractions per-container annotations.

## Request a GPU portion or GPU memory

- Examples.

## NvFractions request and limit

- Examples.
- The request must not be larger than the limit (moved from the GPU Sharing concept page).

## Multiple devices and the target container

- `gpu-fraction-num-devices` and `gpu-fraction-container-name`.

## Compute mode

- `time-slicing` and `sm-sharing`.

## Use MPS

- The MPS volume and node selector in the pod.

## Tolerations

- Fractional pods need a toleration for the GPU taint on tainted nodes (parked note).

## Rules that reject a pod

- The admission rules.

## Sources

- [GPU Sharing](../gpu-sharing/README.md) (Users section, Admission controls)
- [NvFractions GPU Sharing](../gpu-sharing/nv-fraction/README.md)
- [GPU Sharing with MPS](../gpu-sharing/mps/README.md)

## Open

- One page or several.

