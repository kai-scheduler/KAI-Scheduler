# Administrator Guide

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

These pages are for the cluster administrator who configures, sets up, and runs KAI Scheduler after the installation. For the explanations behind them, see Core Concepts.

## Configure scheduling

- [Configure Queues, Quota, and Limits](configure-queues-quota-and-limits.md)
- [Configure Fair Share and Reclaim](configure-fair-share-and-reclaim.md)
- [Configure Time-Based Fair Share](configure-time-based-fair-share.md)
- [Configure Minimum Runtime](configure-minimum-runtime.md)
- [Manage Scheduling Shards](manage-scheduling-shards.md)
- [Customize the Scheduler Configuration](customize-scheduler-configuration.md)

## Set up features

- Each feature page lists its prerequisites, how to enable it, how to configure it, and how to check that it works. The basic installation does not enable these features.
- [Set Up GPU Sharing](set-up-gpu-sharing.md), with [NvFractions](set-up-nvfractions.md), [MPS](set-up-mps.md), [HAMi-core](set-up-hami-core.md), and [GPU sharing autoscaling](set-up-gpu-sharing-autoscaling.md)
- [Set Up Dynamic Resource Allocation (DRA)](set-up-dynamic-resource-allocation.md)
- [Set Up NUMA-Aware Scheduling](set-up-numa-aware-scheduling.md)
- [Set Up Topology-Aware Scheduling](set-up-topology-aware-scheduling.md)
- [Configure In-Place Pod Resize](configure-in-place-pod-resize.md)
- [Run Background Pods](run-background-pods.md)

## Operate the scheduler

- [Size the Scheduler](size-the-scheduler.md)
- [Run with High Availability](run-with-high-availability.md)
- [Limit Which Pods Are Monitored](limit-which-pods-are-monitored.md)
- [Run in FIPS Mode](run-in-fips-mode.md)
- [Monitor with Prometheus and Grafana](monitor-with-prometheus-and-grafana.md)
- [Capture a Scheduler Snapshot](capture-a-scheduler-snapshot.md)
- [Check the Operator Status and Logs](check-the-operator-status-and-logs.md)
- [Manage KAI Scheduler with GitOps](manage-with-gitops.md)
- [Upgrade KAI Scheduler](upgrade-kai-scheduler.md)

## Sources


## Open

- Add a scheduling decisions (Events) page? The Doc asks this and it is not decided.
- Batch and elastic workloads: the Kubeflow Training Operator v1 prerequisite is for the PyTorchJob examples, so it is listed on the User Guide pages, not here. Confirm.
- Uninstall is in the Installation folder (not written yet).

