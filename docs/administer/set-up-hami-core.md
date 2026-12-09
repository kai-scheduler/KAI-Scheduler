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

## How HAMi-Core Enforces Limits (moved from the GPU Sharing concept page, unchanged)

By default, KAI Scheduler does not enforce memory limits at the CUDA level. A container that requests 2000 MiB could still see and use the full GPU memory through `nvidia-smi` and the CUDA APIs.

The HamiCore mode closes this gap with [kai-resource-isolator](https://github.com/Project-HAMi/KAI-resource-isolator), which deploys [HAMi-core](https://github.com/Project-HAMi/HAMi-core). HAMi-core is a CNCF-incubated CUDA interception library. It hooks the CUDA memory allocation calls and enforces a memory limit per container, so each container can allocate only up to its requested amount. The flow has four steps:

1. The scheduler places the pod on a GPU node and sets the `CUDA_DEVICE_MEMORY_LIMIT` environment variable from the `gpu-fraction` or `gpu-memory` annotation.
2. A mutating webhook in kai-resource-isolator adds the HAMi-core library to the pod, through a host path volume and the `ld.so.preload` file, together with variables for per-container memory metrics.
3. Inside the container, the library intercepts the CUDA memory allocation calls.
4. The library enforces the limit set by `CUDA_DEVICE_MEMORY_LIMIT`.

kai-resource-isolator has three parts. A DaemonSet copies the HAMi-core library to every GPU node. The mutating webhook injects the library into pods that request GPU sharing. An optional second DaemonSet reads the per-container memory data and exposes it as metrics.


## Sources

- [HAMi Resource Isolation](../gpu-sharing/hami/README.md)

## Open

- The Local e2e testing part of the HAMi page goes to Develop.
- Ecosystem or Administrator Guide? See Set Up MPS.

