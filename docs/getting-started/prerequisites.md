# Prerequisites

This page describes what to prepare before you install KAI Scheduler. It covers the requirements for a basic installation, where to find the prerequisites for individual features, and the Kubernetes versions that KAI Scheduler supports.

## Prerequisites for the Basic Installation

A basic installation lets you run CPU workloads, whole-GPU workloads, and fractional GPU workloads in the default mode.

### Kubernetes Cluster

KAI Scheduler runs on a Kubernetes cluster. The supported Kubernetes versions depend on the KAI Scheduler version. For the versions that each release line is validated against, see the [Kubernetes Compatibility Matrix](#kubernetes-compatibility-matrix).

### Helm CLI

KAI Scheduler is installed with a Helm chart. Install the Helm CLI on the machine you install from. For instructions, see [Installing Helm](https://helm.sh/docs/intro/install).

### kubectl

The examples in the KAI Scheduler documentation use `kubectl` to apply manifests and check resources. Install `kubectl` on the machine you work from, and configure it to reach your cluster. For instructions, see [Install and Set Up kubectl](https://kubernetes.io/docs/tasks/tools/#kubectl).

TBD: verify with engineering that `kubectl` belongs in the installation requirements. Today only the GPU Sharing page lists it, as a prerequisite.

### NVIDIA GPU Operator

Needed only to run GPU workloads.

The NVIDIA GPU Operator provisions and manages GPUs on the worker nodes of a Kubernetes cluster. Install it in the cluster to schedule workloads that request GPUs, either whole GPUs with `nvidia.com/gpu` or fractions of a GPU in the default mode, `NonMemoryEnforced`. In that mode, KAI Scheduler places several pods on one GPU based on the `gpu-fraction` or `gpu-memory` annotation. It does not enforce the GPU memory limit at runtime.

No specific GPU Operator version is required, except for NvFractions (see [Prerequisites for Features](#prerequisites-for-features)). For instructions, see [Installing the NVIDIA GPU Operator](https://docs.nvidia.com/datacenter/cloud-native/gpu-operator/latest/getting-started.html). To schedule fractional GPUs, see [GPU Sharing](../gpu-sharing/README.md).

## Prerequisites for Features

The basic installation does not enable optional features. Each feature in the following table has its own prerequisites and setup. You can complete them before you install KAI Scheduler or later, when you need the feature. Select a feature to see its steps.

| Feature | Prerequisites and setup |
|---|---|
| [Fractional GPUs with NvFractions](../gpu-sharing/nv-fraction/README.md) | NRI, CDI, NVIDIA driver `r615` or newer, and NVIDIA GPU Operator v26.7.1 or newer |
| [Fractional GPUs with MPS](../gpu-sharing/mps/README.md) | MPS server on every GPU-enabled host |
| [Fractional GPUs with HAMi-core](../gpu-sharing/hami/README.md) | `kai-resource-isolator`, installed after KAI Scheduler v0.17.0 or newer |
| [Dynamic Resource Allocation (DRA)](../dra/README.md) | NVIDIA DRA driver, for NVIDIA GPUs |
| [NUMA-aware scheduling](../administer/set-up-numa-aware-scheduling.md) | Kubelet resource managers on NUMA worker nodes, the NodeResourceTopology CRD, and an exporter |
| [Batch and elastic workloads](../user/run-batch-workloads.md) | Kubeflow Training Operator v1, for the PyTorchJob examples only |
| [In-place pod resize](../administer/configure-in-place-pod-resize.md) | Kubernetes 1.33 or newer |
| [Time-based fairshare](../administer/configure-time-based-fair-share.md) | Prometheus Operator and kube-state-metrics, or an external Prometheus |

Some features need only a setting when you install or upgrade KAI Scheduler, such as [GPU sharing autoscaling](../gpu-sharing/autoscaling/README.md). They have no prerequisites.

TBD: the links above point to today's feature pages. They become the setup pages in the Administrator Guide section when those pages are written. The full prerequisites of each feature are parked in the staging file until then.

## Kubernetes Compatibility Matrix

The following table lists the Kubernetes versions that each KAI Scheduler release line is validated against. It is the release workflow matrix, which defines the current support window.

| KAI Scheduler release line | Kubernetes versions validated |
|---|---|
| `v0.14.0` to `v0.14.5`, `v0.15.0` to `v0.15.2` | `v1.31.6`, `v1.32.3` (`default`, `dra-enabled`), `v1.33.4` (`default`, `dra-enabled`), `v1.34.0`, `v1.35.0` |
| `v0.14.6` and later, `v0.15.3` and later | `v1.28.13`, `v1.29.8`, `v1.30.4`, `v1.31.6`, `v1.32.3` (`default`, `dra-enabled`), `v1.33.4` (`default`, `dra-enabled`), `v1.34.0`, `v1.35.0` |
| `v0.16.x`, `v0.17.x`, `v0.18.x`, and `v0.19.x` | `v1.28.13`, `v1.29.8`, `v1.30.4`, `v1.31.6`, `v1.32.3` (`default`, `dra-enabled`), `v1.33.4` (`default`, `dra-enabled`), `v1.34.0`, `v1.35.0`, `v1.36.1` |
| `main` (next unreleased line) | `v1.28.13`, `v1.29.8`, `v1.30.4`, `v1.31.6`, `v1.32.3` (`default`, `dra-enabled`), `v1.33.4` (`default`, `dra-enabled`), `v1.34.0`, `v1.35.0`, `v1.36.1` |

TBD: explain `default` and `dra-enabled`. [SUPPORT.md](../../SUPPORT.md#kubernetes-compatibility-matrix) lists them without a definition. Decide which file is the source for this matrix and keep the other in sync.

## Next Step

Continue to [Installation](installation/README.md).
