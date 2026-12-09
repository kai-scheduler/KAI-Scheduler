# Set Up MPS

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

Run the MPS server and use MPS with KAI Scheduler.

## Prerequisites

- The MPS server on every GPU-enabled host, with `CUDA_MPS_PIPE_DIRECTORY` set to `/tmp/nvidia-mps`.

## Configure

- A custom pipe directory, and running the MPS server as a pod with node labels.

## Check that it works

- TBD.

## Sources

- [GPU Sharing with MPS](../gpu-sharing/mps/README.md)

## Open

- TBD (2026-12-03): the standalone MPS guide is unresolved. It does not say which GPU sharing mode it assumes, and no KAI code was found that uses MPS beyond a binder check that rejects an MPS annotation on a pod without a fractional request. The GPU Sharing concept page now covers MPS only as the requirement of the `sm-sharing` compute mode. Removed from the concept page: "With KAI Scheduler, several pods can share one GPU device and connect to an MPS server that runs on the GPU host." Question for engineering is in the internal plans file.
- The Doc places HAMi and MPS in Ecosystem; the feature pattern places them here. Decide.

