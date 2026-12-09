# Architecture Overview

KAI Scheduler runs as a set of services in the `kai-scheduler` namespace of a Kubernetes cluster. The Helm chart installs only one of them, the KAI operator, and the operator then deploys all the others. The services coordinate through Kubernetes resources that they create, read and update, such as PodGroups, queues and BindRequests.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="diagrams/architecture-overview-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="diagrams/architecture-overview-light.svg">
  <img alt="The KAI operator deploys the KAI Scheduler services. A workload's pods pass the admission webhooks, the Pod Grouper creates a PodGroup, the scheduler reads the PodGroup and the queues and creates a BindRequest, and the binder binds the pod to a node. The pod group controller and the queue controller update the PodGroup and queue status." src="diagrams/architecture-overview-light.svg">
</picture>

The services fall into three groups:

1. The KAI operator
2. Scheduling services: the scheduler and the binder
3. Workload and queue services: the Pod Grouper, the pod group controller, the queue controller, and the admission webhooks

The operator also deploys further services when you enable the features that need them. They are described in [Installation](../getting-started/installation/README.md).

## KAI Operator

The operator is the only service the Helm chart installs. After the chart is installed, the operator reads two custom resources and keeps every other service in line with them. The [KAI Operator](../operator/README.md) page describes the fields of both. A change to either resource is applied by the operator, so you configure KAI Scheduler by editing these resources and not the deployments.

- **Config controller** - Reads the cluster-scoped `Config` resource `kai-config`. It deploys and updates the binder, Pod Grouper, pod group controller, queue controller and admission webhooks, and the optional services when they are enabled.
- **SchedulingShard controller** - Creates one scheduler deployment for each `SchedulingShard` resource, which is how a cluster is split into [scheduling shards](concepts/scheduling-shards.md). The default install has one shard, `default`.

The operator reports the health of the installation in `Config.status.conditions`: `Deployed` (the resources were created), `Available` (the services report that they are available), `DependenciesFulfilled` (what the chosen configuration needs is present), and `Ready`.

## Scheduling Services

### Scheduler

The scheduler decides which node each pod runs on. A cluster has one scheduler for each [scheduling shard](concepts/scheduling-shards.md), and each one is its own deployment, named `kai-scheduler-<shard>`. The scheduler of a shard only sees the nodes, queues and PodGroups that carry the label of that shard, so shards never compete for the same resources.

The scheduler runs in [cycles](concepts/scheduling-cycle.md). At the start of a cycle it syncs its cache with the cluster and takes a snapshot, a frozen copy of the cluster state. It then opens a session, which holds the snapshot and the plugins, and runs the scheduling actions in a fixed order: allocate, consolidate, reclaim, preempt, and stale gang eviction. Working on a snapshot means every decision in the cycle sees the same state. [How Scheduling Works](concepts/how-scheduling-works/README.md) explains the decisions, and [Scheduler Core Concepts](../developer/scheduler-concepts.md) explains the internals.

- Builds the snapshot from the pods, nodes, PodGroups, queues and BindRequests, including the failed ones.
- Applies plugins that supply the rules, such as fair share, priority, topology and GPU sharing.
- Creates a `BindRequest` for each pod it places. It does not bind the pod itself.
- Writes the reason a PodGroup could not be scheduled to the PodGroup status, for example that its queue does not exist.
- For a semi-preemptible workload, publishes which pods are core in the PodGroup status.

### Binder

The binder carries out the scheduler's decision. Many schedulers choose the node and bind the pod in one component. KAI separates the two, so a slow or failed bind, for example one waiting on a volume or a Dynamic Resource Allocation (DRA) resource claim, does not hold up the scheduling of other pods.

The two services talk only through the `BindRequest` resource. A `BindRequest` holds the pod, the chosen node, the GPU allocation, the DRA binding information and the retry settings. The binder watches for new `BindRequest` resources and processes each one. Until the pod is bound, the scheduler treats the `BindRequest` as the expected placement, so it does not give the same resources to another pod. The [Binder](../developer/binder.md) page describes the binding process and the `BindRequest` in detail.

- Binds the pod to the node, and sets up persistent volumes and DRA resource claims.
- Creates a reservation pod for each GPU that fractional GPU pods share (see [GPU Sharing](concepts/gpu-sharing.md)), in the `kai-resource-reservation` namespace. The reservation pod holds a full GPU, so Kubernetes does not give it to another workload.
- Retries a failed bind up to a limit (`BackoffLimit`). After that it marks the `BindRequest` as failed, so the scheduler can place the pod again.

## Workload and Queue Services

### Pod Grouper

The scheduler schedules [PodGroups](concepts/workloads-podgroups-and-subgroups.md), not pods, and the Pod Grouper is the service that creates them. When a pod appears, the Pod Grouper finds its top owner, for example a Deployment, a Job or a PyTorchJob, and uses the plugin for that kind of workload to decide how its pods are grouped. The plugin sets the minimum number of pods, the SubGroups, and the default priority class. The labels and annotations on the workload can change these values.

- Creates or updates the PodGroup, with its queue, minimum members, priority, preemptibility and SubGroups.
- Sets the PodGroup name on the pod, in the pod annotation `pod-group-name`.
- Leaves a pod alone when the pod, or any owner in its chain, has the annotation `kai.scheduler/skip-podgrouper: "true"`. This is how externally created PodGroups are supported.

The Pod Grouper has plugins for about 35 kinds of workload, and the [Pod Grouper](../developer/pod-grouper.md) page describes how the plugins work.

### Pod Group Controller

The pod group controller keeps the resource figures in each PodGroup status current, so that the scheduler and the queue controller do not have to compute them.

- Watches the pods of each PodGroup.
- Records the resources the group has requested and the resources allocated to it, for GPUs (including fractions), CPU, memory and other resources.
- For a semi-preemptible group, also records the allocated resources of the core pods that the scheduler published.

### Queue Controller

The queue controller keeps the status of each [queue](concepts/queues-and-hierarchy.md) current, from the PodGroups in it.

- Adds up the requested and allocated resources of the PodGroups in each queue, including the PodGroups of its child queues.
- Keeps the list of child queues in each parent queue.
- Records both in the queue status, and publishes the totals as metrics. [Time-based fair share](concepts/fair-share-and-reclaim.md#time-based-fair-share) reads these metrics from Prometheus.

### Admission Webhooks

The `admission` service runs a mutating webhook and a validating webhook on pods. Both act only on pods that use KAI Scheduler (`schedulerName: kai-scheduler`), so other pods in the cluster are not touched.

- Rejects a fractional GPU request when GPU sharing is off or the request is not valid.
- Changes fractional GPU pods: it adds the environment variables and the ConfigMap volume that GPU sharing needs, sets the runtime class when one is configured, and blocks GPU access for containers that did not ask for a GPU.

## Next Steps

- [Core Concepts](concepts/how-scheduling-works/README.md), to learn how queues, fair share, priority and the scheduling cycle work together.
- [Installation](../getting-started/installation/README.md), to install the services described on this page.
- [Scheduler Internals](../developer/scheduler-internals.md), to see how the scheduler works inside.
