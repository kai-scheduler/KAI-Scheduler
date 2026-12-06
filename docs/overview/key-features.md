# Key Features

KAI Scheduler helps cluster administrators get more out of the GPUs they have, and helps AI teams get what they need from a shared cluster. Administrators pack, share, and place workloads so less capacity sits idle. Teams share the cluster fairly, each with a guaranteed share and a way to say which workloads matter most. One cluster can run everything from small interactive jobs to large distributed training and inference.

## Get the Most Out of Your Hardware

GPUs are expensive, so idle or fragmented capacity is a cost, and where a workload runs affects how fast it runs.

- **GPU sharing** - Let multiple workloads share a single GPU or multiple GPUs. Some sharing modes need extra setup. [GPU Sharing](concepts/gpu-sharing.md)
- **Bin packing and spread scheduling** - Pack workloads onto fewer nodes to reduce fragmentation, or spread them across nodes for resiliency and load balancing. [Placement Strategies](concepts/placement-strategies.md)
- **Workload consolidation** - Reallocate running workloads to reduce fragmentation and increase cluster utilization. [Consolidation](concepts/placement-strategies.md#consolidation)
- **In-place pod resize** - Change the CPU and memory requests of a running pod without restarting it. Needs Kubernetes 1.33 or newer. [In-Place Pod Resize](concepts/in-place-resize.md)
- **Topology-aware scheduling** - Place workloads with the physical layout of the nodes in mind. [Topology Aware Scheduling](concepts/topology-aware-scheduling.md)
- **NUMA-aware scheduling** - Keep the CPU, memory, GPUs, and network devices of a workload close to one another on a NUMA node. Needs extra setup. [NUMA-Aware Scheduling](concepts/numa-aware-scheduling.md)
- **Dynamic Resource Allocation (DRA)** - Request vendor-specific hardware through Kubernetes ResourceClaims, including NVIDIA GB200 and GB300. Needs extra setup. [Dynamic Resource Allocation](concepts/dynamic-resource-allocation.md)

## Keep Every Team Productive and Fair

Several teams share the same GPUs, each expects its fair share, and some workloads matter more than others.

- **Hierarchical queues** - Apply quotas, limits, priorities, and fairness policies across multi-level queues that match your organization. [Scheduling Queues](concepts/queues-and-hierarchy.md)
- **Resource distribution** - Customize quotas, over-quota weights, limits, and priorities for each queue. [Fairness](concepts/fair-share-and-reclaim.md#how-fair-share-is-calculated)
- **Fairness policies** - Divide resources equitably with Dominant Resource Fairness (DRF), and reclaim resources between queues. [Fairness](concepts/fair-share-and-reclaim.md#reclaim-strategies)
- **Time-based fairshare** - Take historical usage into account, with time decay and other parameters to fine-tune, so that usage is fair over time. Needs extra setup. [Time-Based Fairshare](concepts/fair-share-and-reclaim.md#time-based-fair-share)
- **Minimum guaranteed runtime** - Set a time period in which the scheduler must not preempt or reclaim a running workload, even if it is preemptible. [Configure Minimum Runtime](../administer/configure-minimum-runtime.md)
- **Workload priority** - Prioritize workloads within queues, so that critical workloads receive resources before less important ones. [Workload Priority](concepts/priority-and-preemption.md)
- **Separation of priority and preemptibility** - Set how important a workload is and whether it can be preempted as two independent policies. [Priority and Preemptibility](concepts/priority-and-preemption.md#priority-and-preemptibility)
- **Background pods** - Run maintenance workloads that the scheduler plans around and evicts on demand, so they never hold capacity from users. [Background Pods](../background-pods/README.md)

## Run a Mix of AI Workloads

Interactive jobs, large training jobs, and inference run side by side, and some jobs only make sense if all of their pods start together.

- **Batch scheduling** - Schedule all pods in a group at the same time, or none at all (gang scheduling). [Batch Scheduling](concepts/gang-scheduling-and-elasticity.md)
- **Elastic workloads** - Scale a workload dynamically between a minimum and a maximum number of pods or SubGroups. [Elastic Workloads](concepts/gang-scheduling-and-elasticity.md#elastic-workloads)
- **Hierarchical PodGroups** - Gang schedule multi-level workloads, such as distributed and disaggregated workloads like Dynamo and Grove, with topology-aware placement. [Multi-Level SubGroups](concepts/workloads-podgroups-and-subgroups.md#multi-level-subgroups)
- **Workload signatures** - Optimize performance for large multi-pod submissions.
- **Scheduler explainability** - Kubernetes Events record every major step of the scheduling process.
- **Cloud and on-premises support** - Run on dynamic cloud infrastructure, including autoscalers such as Karpenter, and on static on-premises clusters.
