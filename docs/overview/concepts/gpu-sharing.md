# GPU Sharing

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

How several workloads share one GPU, and how to choose a mode. Read this before installing, because the mode is chosen at install time.

## The GPU sharing modes

- `Disabled`, `NonMemoryEnforced` (the default), `HamiCore`, and `NvFractions`.
- What each mode enforces, and how to choose.

## Fractions and memory

- Requesting a fraction of a GPU or an amount of GPU memory.

## NvFractions: request and limit

- Request versus limit, and dynamic fraction: using spare memory above the request.

## Compute modes

- `time-slicing` and `sm-sharing`: how each one runs, the best fit, and why different modes cannot share a GPU.

## How HAMi-core enforces limits

- CUDA interception and the webhook.

## MPS

- What the NVIDIA Multi-Process Service is.

## Reservation pods

- How KAI Scheduler reserves the GPU that fractional pods share, in the `kai-resource-reservation` namespace.

## GPU sharing and autoscaling

- Why fractional requests are invisible to autoscalers, and how the node scale adjuster handles it.
- Karpenter interaction.

## Sources

- [GPU Sharing](../../gpu-sharing/README.md)
- [NvFractions GPU Sharing](../../gpu-sharing/nv-fraction/README.md)
- [HAMi Resource Isolation](../../gpu-sharing/hami/README.md)
- [GPU Sharing with MPS](../../gpu-sharing/mps/README.md)
- [Cluster Autoscaling](../../gpu-sharing/autoscaling/README.md)
- [Karpenter Interaction](../../gpu-sharing/autoscaling/karpenter.md)

## Open

- One page with sections, or several pages? Open.
- A mode comparison matrix for the choose-your-mode part.

