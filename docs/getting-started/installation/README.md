# Installation

KAI Scheduler is installed with Helm into the `kai-scheduler` namespace. Before you start, check the [Prerequisites](../prerequisites.md).

> [!WARNING]
> Do not submit workloads in the `kai-scheduler` namespace. Use a dedicated namespace for workloads.

## Install from a Release

1. Find the latest release version on the [releases page](https://github.com/kai-scheduler/KAI-scheduler/releases).
2. Run the following command, replacing `<VERSION>` with the release version, including the leading `v` (for example, `v0.18.9`):

```sh
helm upgrade -i kai-scheduler oci://ghcr.io/kai-scheduler/kai-scheduler/kai-scheduler -n kai-scheduler --create-namespace --version <VERSION>
```

## What the Installation Creates

The Helm chart installs one component, the KAI operator, in the `kai-scheduler` namespace. After the chart is installed, the operator reads a `Config` resource named `kai-config` and deploys the KAI services from it. The default installation also creates the following resources:

- A scheduling shard named `default`.
- Two queues: `default-parent-queue` and its child, `default-queue`.
- Four priority classes: `build`, `build-preemptible`, `inference`, and `train`.

By default, the operator deploys the following services:

| Service | Pod name | What it does |
|---|---|---|
| Scheduler | `kai-scheduler-default` | Decides where pods run. |
| Binder | `binder` | Places each pod on the node the scheduler chose. See [Binder](../../developer/binder.md). |
| Pod grouper | `pod-grouper` | Creates PodGroups for workloads. See [Pod Grouper](../../developer/pod-grouper.md). |
| Pod group controller | `podgroup-controller` | Tracks the pods of each PodGroup and records the resources the group requests and the resources allocated to it in the PodGroup status. |
| Queue controller | `queue-controller` | Adds up the requested and allocated resources of the PodGroups in each queue, keeps the list of child queues in each parent queue, and records both in the queue status. |
| Admission webhooks | `admission` | Validate and mutate pods. |

## Verify the Installation

Run the following command:

```sh
kubectl get pods -n kai-scheduler
```

A successful installation shows the operator and the services in the preceding table, each with the status `Running` and all containers ready (for example, `1/1`):

```
NAME                                     READY   STATUS    RESTARTS   AGE
admission-5bcc864c6b-jf9f8               1/1     Running   0          3m
binder-68568c6d9f-8czpx                  1/1     Running   0          3m
kai-operator-7b7cff4fb7-pljd6            1/1     Running   0          3m
kai-scheduler-default-5b64ccfdbd-r7njp   1/1     Running   0          3m
pod-grouper-774cd5dc7-lt5vq              1/1     Running   0          3m
podgroup-controller-54d6ddf5b5-zwvjf     1/1     Running   0          3m
queue-controller-79cfd48f9-mjdtv         1/1     Running   0          3m
```

The services can take a few minutes to start, because the operator creates them after the chart is installed. To see the default queues, run `kubectl get queues`. For details on the operator and its resources, see [KAI Operator](../../operator/README.md).

## Set Up Features After Installation

The command on this page installs the basic installation. Optional features, such as NvFractions, DRA, and NUMA-aware scheduling, need extra setup. Some need a value on the installation command, and some need a step after installation. For the prerequisites of each feature, see [Prerequisites for Features](../prerequisites.md#prerequisites-for-features). To enable a feature after you install KAI Scheduler, run `helm upgrade` on the release and add the value for that feature.

TBD: confirm for each feature that it can be enabled by upgrading the release. This was tested only for NvFractions. The values for each feature are parked in the staging file until the feature setup pages are written.


## OpenShift

When NVIDIA GPU Operator earlier than v25.10.0 is installed, add the following flag to the installation command:

```sh
--set-string admission.gpuFractionRuntimeClassName=""
```

Do not set this value to `null`. An unset value is defaulted by the operator to `nvidia`.

If CDI is enabled, also add `--set binder.cdiEnabled=true` to the installation command.

## Other Installation Methods

- To install with ArgoCD, see [Installing KAI Scheduler with ArgoCD (GitOps)](gitops.md).
- To build and install from source, see [Building from Source](../../developer/building-from-source.md).

## Next Steps

- Continue to the [Quickstart](../quickstart/README.md) to schedule a first workload.
- To use a feature beyond the basic installation, see [Prerequisites for Features](../prerequisites.md#prerequisites-for-features).
- For the release lifecycle and supported releases, see the [Support Policy](../../../SUPPORT.md).
- Before upgrading, see the [Breaking Changes](../../migrationguides/README.md) guide.
