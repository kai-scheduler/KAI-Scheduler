# Placement Strategies

When a workload fits on several nodes, the scheduler has to choose one. A placement strategy is the rule it uses to choose. KAI Scheduler has two strategies, binpack and spread, and an administrator sets which one a cluster uses.

## Binpack

Binpack places a pod on the node that already has the least free resource of the kind the pod asks for. The scheduler scores every node that fits the pod, and the fullest node gets the highest score. Workloads therefore pile up on some nodes while other nodes stay empty.

The benefit is less fragmentation. Fragmentation is when free resources are scattered thinly across many nodes, so a workload that needs a lot on one node cannot fit even though the cluster has enough free resources in total. Binpack keeps whole nodes free for large workloads.

Binpack is the default.

## Spread

Spread does the opposite. It places a pod on the node with the largest share of free resources, so workloads are distributed across as many nodes as possible. The benefit is resilience and load balancing: losing one node affects fewer workloads, and no single node carries most of the load.

## An Example

Take two nodes with 8 GPUs each, and two pods that each need 4 GPUs.

- With **binpack**, the first pod lands on one node. The second pod also lands on that node, because it is now the fuller one. One node is full and the other is completely free, so a pod that needs 8 GPUs still fits.
- With **spread**, the first pod lands on one node, and the second pod lands on the other. Each node is half full, and a pod that needs 8 GPUs does not fit anywhere.

## Strategies per Resource

The strategy is set separately for GPUs and for CPUs. A pod that asks only for CPU is placed by the CPU strategy, and any other pod is placed by the GPU strategy. A cluster can therefore pack its GPU workloads and spread its CPU workloads.

## Node Level and GPU Level

The strategy decides which node a pod goes to. A second decision happens inside the node: which GPU on the node the pod uses. By default the GPU-level choice follows the GPU strategy, and an administrator can set it separately. For example, a cluster can spread pods across nodes and still pack them onto as few GPUs as possible within each node.

## Consolidation

Consolidation is related, but it is not a strategy. It is a scheduler action that runs after allocation, and it deals with workloads that are already running. When a pending workload does not fit, consolidation looks for running pods that can move to other nodes to make room. It only goes ahead if every pod it moves has somewhere else to run.

Consolidation works against spread, so it is turned off when any placement strategy is spread. For the order of the actions, see [The Scheduling Cycle](scheduling-cycle.md).

## Where Placement Is Set

An administrator sets the strategy on a SchedulingShard, so it applies to every workload scheduled by that shard. The shard has one value for `gpu` and one for `cpu`. A value that is not set is binpack.

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: gpu-shard
spec:
  placementStrategy:
    gpu: binpack
    cpu: spread
```

A user cannot choose a strategy for a single workload.

> [!NOTE]
> TBD. When to choose spread over binpack is not covered here yet. It needs input from engineering.

## Where to Go Next

- [Scheduling Shards](scheduling-shards.md): what a shard is.
- [Topology-Aware Scheduling](topology-aware-scheduling.md): which uses bin-packing to choose a topology domain.
- [The Scheduling Cycle](scheduling-cycle.md): where consolidation runs among the scheduler actions.
- [Customize the Scheduler Configuration](../../administer/customize-scheduler-configuration.md): the steps to change the strategy.
