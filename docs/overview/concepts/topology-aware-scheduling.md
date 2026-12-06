# Topology-Aware Scheduling

Nodes in a data center are not all equally close to each other. Nodes sit in racks, racks sit in larger groups such as blocks or zones, and the network between two nodes is faster when they are in the same rack than when they are far apart. Pods of a distributed workload, such as a training job, talk to each other all the time, so the closer together they run, the less time they spend waiting on the network.

Topology-aware scheduling lets KAI Scheduler take this layout into account. An administrator describes the layout once, using node labels. A workload then says how close its pods must be, or should be, and the scheduler places them accordingly.

This page explains how the layout is described, how a workload asks for placement, how the scheduler chooses a place, and how the idea extends to workloads made of several parts.

## Topological Information

The layout is described in a `Topology`, a cluster-scoped custom resource in the API group `kai.scheduler` (version `v1alpha1`). See the [CRD Reference](../../reference/crd-reference.md). Topology information is derived from both Kubernetes node labels and the KAI Topology CRD:
```yaml
apiVersion: kai.scheduler/v1alpha1
kind: Topology
metadata:
  name: "cluster-topology"
spec:
  levels:
  - nodeLabel: "cloud.provider.com/topology-block"
  - nodeLabel: "cloud.provider.com/topology-rack"
  - nodeLabel: "kubernetes.io/hostname"
```
A topology definition must include at least one level with a label selector. Based on this configuration, KAI Scheduler organizes nodes into hierarchical domains aligned with the specified labels. 

## Topology Constraints

Workloads that require location-aware scheduling can declare topology constraints via annotations, using either required or preferred placement.

With a required placement, the scheduler will not place the workload on nodes lacking the specified label.

In this case, the scheduler will first target nodes matching the label. If no suitable nodes are available, it will fall back to a higher-level topology domain. 

You can also combine required and preferred placement in a single workload. In this model, the required constraint sets the upper boundary for eligible domains, while the preferred constraint guides the scheduler toward a more granular placement within that boundary. 
For example, a workload can require block-level placement while preferring rack-level locality, allowing tighter affinity without expanding the scheduling scope to the entire cluster.

## Scheduling Strategy

The topology-aware scheduler uses a two-level approach to optimize both resource utilization and pod locality. Both levels evaluate available resources relative to the workload request, but prioritize in opposite directions:

### Domain Selection (Bin-Packing)

When selecting which topology domain to schedule a workload into, the scheduler prioritizes domains with **less available resources** relative to the workload request (higher requested-to-available ratio). This bin-packing strategy helps consolidate workloads into domains that are already relatively full, leaving other domains available for future allocations and improving overall cluster utilization.

### Node Ordering Within Domains

Once a domain is selected, if the workload specifies a **preferred topology level** (e.g., `topology-preferred-placement: "rack"`), the scheduler orders nodes to maximize pod proximity at that level. Nodes belonging to sub-domains at the preferred level with **more available resources** relative to the workload request are prioritized. This ensures that more pods from the same workload are allocated within the same preferred sub-domain (e.g., the same rack), minimizing inter-pod communication latency.

## Example

Consider a cluster with the following topology:
- **Zone A**: 4 racks - Rack 1 has 2 nodes with 1 GPU per node, Racks 2-4 each have 1 node with 1 GPU (total: 5 GPUs)
- **Zone B**: 3 racks, each rack has 2 nodes with 1 GPU per node (total: 6 GPUs)

```mermaid
graph TD
    Cluster[Cluster: 11 GPUs]
    
    ZoneA[Zone A: 5 GPUs]
    ZoneB[Zone B: 6 GPUs]
    
    RackA1[Rack A1: 2 GPUs]
    RackA2[Rack A2: 1 GPU]
    RackA3[Rack A3: 1 GPU]
    RackA4[Rack A4: 1 GPU]
    
    RackB1[Rack B1: 2 GPUs]
    RackB2[Rack B2: 2 GPUs]
    RackB3[Rack B3: 2 GPUs]
    
    NodeA1_1[Node A1-1: 1 GPU]
    NodeA1_2[Node A1-2: 1 GPU]
    NodeA2_1[Node A2-1: 1 GPU]
    NodeA3_1[Node A3-1: 1 GPU]
    NodeA4_1[Node A4-1: 1 GPU]
    
    NodeB1_1[Node B1-1: 1 GPU]
    NodeB1_2[Node B1-2: 1 GPU]
    NodeB2_1[Node B2-1: 1 GPU]
    NodeB2_2[Node B2-2: 1 GPU]
    NodeB3_1[Node B3-1: 1 GPU]
    NodeB3_2[Node B3-2: 1 GPU]
    
    Cluster --> ZoneA
    Cluster --> ZoneB
    
    ZoneA --> RackA1
    ZoneA --> RackA2
    ZoneA --> RackA3
    ZoneA --> RackA4
    
    ZoneB --> RackB1
    ZoneB --> RackB2
    ZoneB --> RackB3
    
    RackA1 --> NodeA1_1
    RackA1 --> NodeA1_2
    RackA2 --> NodeA2_1
    RackA3 --> NodeA3_1
    RackA4 --> NodeA4_1
    
    RackB1 --> NodeB1_1
    RackB1 --> NodeB1_2
    RackB2 --> NodeB2_1
    RackB2 --> NodeB2_2
    RackB3 --> NodeB3_1
    RackB3 --> NodeB3_2
```

A workload is submitted with the following requirements:
- 3 tasks, each requiring 1 GPU
- Topology constraint: requires zone-level placement, prefers rack-level locality
```yaml
apiVersion: batch/v1
kind: Job
metadata:
  name: distributed-training
  annotations:
    kai.scheduler/topology: "cluster-topology"
    kai.scheduler/topology-required-placement: "topology.kubernetes.io/zone"
    kai.scheduler/topology-preferred-placement: "topology.kubernetes.io/rack"
spec:
  parallelism: 3
  completions: 3
  # ... job specification requiring 1 GPU per pod
```

### Scheduling Decision

**Step 1: Domain Selection (Bin-Packing)**

The scheduler filters out irrelevant domains that cannot accommodate the entire workload. In this case, all rack-level domains are filtered out because none has 3 or more GPUs available (Rack 1 has only 2 GPUs, the maximum). The scheduler then evaluates domains at the zone level as specified by the required placement constraint.

The scheduler evaluates both zones:
- Zone A: 5 available GPUs
- Zone B: 6 available GPUs

**Zone A is selected** because it has fewer available resources, promoting bin-packing.

**Step 2: Node Ordering Within Zone A (Pod Locality)**

Within Zone A, the scheduler prioritizes racks with more available resources to maximize pod concentration. Rack A1 has 2 GPUs available (the most), so the scheduler fills Rack A1 completely (2 pods) before moving to Rack A2 (1 pod).

**Result**: The 3 pods are placed on **2 racks** instead of spreading across 3 racks, maximizing pod proximity at the preferred rack level.

## Multi-Level Topology

Modern distributed workloads often have heterogeneous topology requirements. For instance, large-scale AI inference pipelines, data analytics workflows, or disaggregated microservices may consist of multiple components (or *roles*), each with different locality and resource needs.
The Multi-Level Topology Aware Scheduling mechanism enables fine-grained topology control for such workloads by allowing each SubGroup of a workload to specify its own topology constraints while still adhering to scheduling thresholds defined at each hierarchy level.
This is achieved through an extended PodGroup API that supports nested SubGroups, subgroup-level gang thresholds, and multi-level topology hierarchies.

#### PodGroup
A PodGroup represents a logical collection of pods that should be scheduled in a coordinated manner. It enables gang scheduling semantics, ensuring that the configured minimum threshold is available before the workload starts.
In addition, it allows control over the placement of all the pods within the workload by specifying topology constraints.

A PodGroup can express the threshold in one of two mutually exclusive ways:
- `minMember`: Minimum number of pods required for flat PodGroups.
- `minSubGroup`: Minimum number of direct child SubGroups required for hierarchical or replica-based PodGroups.

#### SubGroups
A PodGroup can contain one or more SubGroups, representing logical subsets of pods that share a common role or function within the workload.
Each SubGroup can define:
- A `minMember` value to control gang scheduling at leaf SubGroups.
- A `minSubGroup` value to control how many direct child SubGroups are required at mid-level SubGroups. When `minSubGroup` is omitted, all direct child SubGroups are required.
- A `topologyConstraint` to specify how pods or SubGroups at the lower level should be co-located in the cluster.
- An optional `parent` to establish hierarchical or cross-subgroup relationships.

Pods are assigned only to leaf SubGroups using the `kai.scheduler/subgroup-name` label.

#### Topology Constraint Fields
The `topologyConstraint` section defines where and how pods should be placed relative to cluster topology.  
This typically refers to topology domains such as:
- Rack
- Spine
- Zone
- Region

A topology constraint includes:
- `topology` — A reference to the cluster topology resource.
- `requiredTopologyLevel` — The level within the topology hierarchy that pods in the subgroup must share.
- `preferredTopologyLevel` — The level within the topology hierarchy that pods in the subgroup would prefer to share if possible.

## Segment-Based Placement

Distributed workloads often use hierarchical communication patterns. For example, a 16-worker training job may be organized as 4 tensor-parallel groups of 4 workers, where intra-group communication is frequent and benefits from tight locality (NVLink/NVSwitch on the same rack), while inter-group communication is less frequent and tolerates a larger blast radius.

Segment-based topology placement lets users express this with a few annotations on a workload's PodTemplate, without manually defining identical SubGroups in a `PodGroup` spec. The PodGrouper splits the replicas into fixed-size **segments** and creates a SubGroup for each segment, applying the requested topology constraint to every segment.

For the full design rationale see the [design document](../../developer/designs/segmented-subgroups/README.md).

### How Pods Are Assigned to Segments

Segment assignment is deterministic from a per-pod **index label** that the workload controller writes onto each pod (e.g. `training.kubeflow.org/replica-index` for Kubeflow jobs). For each pod, the PodGrouper reads this label and computes:

```
segment_index = floor(replica_index / segment-size)
```

So with `segment-size = 4`, pods with index 0-3 land in segment 0, pods 4-7 in segment 1, and so on. Different workload kinds use different default index labels — see the next section. LeaderWorkerSet uses a slight variation to account for the leader pod (see the [LeaderWorkerSet example](../../user/use-topology-aware-scheduling.md#example-leaderworkerset--leaderworker-policy) below).

### How Segmentation Maps to SubGroups

Given a replica with `R` pods and `segment-size = S`, the PodGrouper:

1. Creates `ceil(R / S)` segment SubGroups.
2. Sets `MinMember = S` on segments that fall within the replica's `MinMember` (mandatory segments). The last segment may be smaller if `R` is not divisible by `S`.
3. Sets `MinMember = 0` on segments beyond the replica's `MinMember` (elastic segments — they do not block allocation).
4. Applies the segment topology constraint to every segment SubGroup.
5. Routes each pod into its segment SubGroup using the index-based mapping described above.

Each segment SubGroup is independently scheduled into a domain that satisfies its topology constraint. Different segments may land in different domains.

### Elasticity

Segments interact naturally with elastic replicas:

- A replica with `MinMember = 12`, `replicas = 20`, `segment-size = 4` produces:
  - Segments 0-2 (pods 0-11): `MinMember = 4` each, mandatory.
  - Segments 3-4 (pods 12-19): `MinMember = 0` each, elastic — these segments can be skipped if no suitable domain is available.

This lets a job start as soon as its mandatory segments fit, while still attempting to place the elastic segments under the same constraint.

## Where to Go Next

- [Set Up Topology-Aware Scheduling](../../administer/set-up-topology-aware-scheduling.md): how an administrator creates the Topology.
- [Use Topology-Aware Scheduling](../../user/use-topology-aware-scheduling.md): the annotations and manifests for a workload.
- [Workloads, PodGroups and SubGroups](workloads-podgroups-and-subgroups.md): PodGroups and SubGroups.
- [Placement Strategies](placement-strategies.md): bin packing, which topology also uses to choose a domain.
