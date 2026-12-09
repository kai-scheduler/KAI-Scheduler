# Set Up GPU Sharing

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

Choose and enable a GPU sharing mode. Read the GPU Sharing concept page first, because the mode is chosen at install time.

## Prerequisites

- The NVIDIA GPU Operator. Each mode adds its own prerequisites, listed on its page.

## Choose a mode

- Link to the modes overview in Core Concepts. The default mode needs no setup.

## Enable a mode

- The `global.gpuSharingMode` value for each mode. A mode can be turned on later with `helm upgrade` (tested only for NvFractions).

## Runtime class and CDI

- `admission.gpuFractionRuntimeClassName`, `binder.runtimeClassName`, and `binder.cdiEnabled`.

## Check that it works

- Run a fractional pod and check the GPU it uses.

## Tolerations

- Fractional pods need a toleration for the `nvidia.com/gpu` taint on tainted GPU nodes (parked note).

## Sources

- [GPU Sharing](../gpu-sharing/README.md) (Admins section)

## Open

- The device plugin `replicas` setting is not supported: one line here.

