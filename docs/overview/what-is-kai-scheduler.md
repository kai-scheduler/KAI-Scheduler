# What Is KAI Scheduler

KAI Scheduler is a robust, efficient, and scalable [Kubernetes scheduler](https://kubernetes.io/docs/concepts/scheduling-eviction/kube-scheduler/) that optimizes GPU resource allocation for AI and machine learning workloads.

It is designed to manage large-scale GPU clusters, including thousands of nodes, and a high throughput of workloads, which makes it ideal for extensive and demanding environments. KAI Scheduler allows administrators of Kubernetes clusters to dynamically allocate GPU resources to workloads.

## Why Use KAI Scheduler

KAI Scheduler gives AI teams one scheduler for all the workloads on a shared GPU cluster, and it does not replace the schedulers already there.

- **Run the whole AI lifecycle on one cluster** - Small interactive jobs that need few resources, large training jobs, and inference all run side by side.
- **Give every team a fair share of the GPUs** - GPU resources are allocated efficiently and divided fairly between consumers, such as teams.
- **Scale to thousands of nodes** - KAI Scheduler is designed for large clusters and a high throughput of workloads.
- **Adopt it without replacing what you have** - It runs alongside the other schedulers on the cluster, so installing it does not replace them.

## What KAI Scheduler Does

KAI Scheduler decides which workloads get the resources of a cluster, when they run, and where they are placed. AI workloads ask for expensive GPUs, often for many pods at once, and many teams share the same cluster. KAI Scheduler is built for that situation.

- **Divide the cluster fairly between teams** - Queues, usually one per team or project, can be nested to match the organization. Each queue is guaranteed its quota and can be capped by a limit. Idle capacity is lent to other queues and returned when its owner needs it. See [Queues and Hierarchy](concepts/queues-and-hierarchy.md) and [Fair Share and Reclaim](concepts/fair-share-and-reclaim.md).
- **Start a distributed workload only when it can run** - With gang scheduling, all pods of a group start together or none of them do. Elastic workloads grow and shrink between a minimum and a maximum number of pods. See [Gang Scheduling and Elasticity](concepts/gang-scheduling-and-elasticity.md).
- **Put important work first** - Higher-priority workloads are scheduled first, and they can preempt, which means stop, lower-priority workloads in the same queue. Whether a running workload can be stopped at all is a separate setting, its preemptibility. See [Priority and Preemption](concepts/priority-and-preemption.md).
- **Use GPUs efficiently** - Several workloads can share a single GPU or a set of GPUs. Workloads are packed onto fewer nodes or spread out for resilience, and running workloads can be moved to make room for a pending one. See [GPU Sharing](concepts/gpu-sharing.md) and [Placement Strategies](concepts/placement-strategies.md).
- **Place pods with the hardware and the network in mind** - Topology-aware scheduling keeps pods that communicate heavily close together in the data center, and Dynamic Resource Allocation (DRA) lets workloads request vendor-specific hardware. See [Topology-Aware Scheduling](concepts/topology-aware-scheduling.md) and [Dynamic Resource Allocation](concepts/dynamic-resource-allocation.md).

For the full list of capabilities, see [Key Features](key-features.md).

## How It Fits into Your Cluster

- **Runs alongside the default scheduler** - Installing KAI Scheduler does not replace the default Kubernetes scheduler. A workload uses KAI Scheduler when its pods set `schedulerName: kai-scheduler`, and all other pods are scheduled as before.
- **Works on any Kubernetes cluster** - Dynamic cloud infrastructure, including autoscalers such as Karpenter, and static on-premises clusters are both supported.
- **Requires the NVIDIA GPU Operator for GPU workloads** - See [Prerequisites](../getting-started/prerequisites.md).
- **Builds on kube-batch** - KAI Scheduler is based on the [kube-batch](https://github.com/kubernetes-sigs/kube-batch) project.

## Who Uses KAI Scheduler

- **Cluster administrators** install KAI Scheduler, dynamically allocate GPU resources to workloads through queues and quotas, and choose which features to turn on.
- **Users** submit workloads to a queue and set the options their workloads need, such as priority or a fraction of a GPU.

## Related Projects

KAI Scheduler focuses on scheduling. Two related projects add to it: one manages teams, quotas and node pools around the scheduler, and the other enforces GPU memory limits on the node. You can install and use KAI Scheduler without either of them.

### KAI Resource Management (KRM)

KAI Scheduler decides which pod runs on which node and when. [KAI Resource Management](https://github.com/kai-scheduler/kai-resource-management) (KRM) is a Kubernetes-native layer that manages everything around that decision: which teams exist, how much of the cluster each team may use, which nodes belong to which slice of the cluster, and where a submitted workload should be placed.

KRM adds node pools, departments and projects, per-project queues with quota, project namespaces, and automatic placement. You define node pools, departments, and projects, and KRM turns them into the queues and scheduling shards that KAI Scheduler uses.

### GPU Fractioning Operator

The [GPU fractioning operator](https://github.com/kai-scheduler/gpu-fractioning) lets multiple pods share one GPU with enforced memory limits. KAI Scheduler decides which fraction of which GPU a workload gets. The operator enforces that memory boundary on the node, so a container cannot use more GPU memory than its share, and it exports per-pod metrics for the shared GPUs. KAI Scheduler can install it as part of its own installation.

## Next Steps

- [Key Features](key-features.md), to see everything KAI Scheduler can do.
- [Architecture Overview](architecture-overview.md), to see how it works.
- [Core Concepts](concepts/how-scheduling-works/README.md), to learn the ideas behind the features.
- [Prerequisites](../getting-started/prerequisites.md) and [Installation](../getting-started/installation/README.md), to install it, and the [Quickstart](../getting-started/quickstart/README.md) to run a first workload.
