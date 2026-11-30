# Set Up HAMi-core

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

Install kai-resource-isolator and use HAMi-core for GPU memory isolation.

## Prerequisites

- KAI Scheduler v0.17.0 or newer, and `kai-resource-isolator`.

## Enable HAMi-core

- The mode and plugin values. TBD: the GPU Sharing page and the HAMi page disagree.

## Operate

- Opt out per pod or namespace, VRAM metrics, and memory value precision.

## Check that it works

- `nvidia-smi` in the pod shows only the allocated memory.

## Sources

- [HAMi Resource Isolation](../gpu-sharing/hami/README.md)

## Open

- The Local e2e testing part of the HAMi page goes to Develop.
- Ecosystem or Administrator Guide? See Set Up MPS.

