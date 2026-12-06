# Use Topology-Aware Scheduling

Ask for topology-aware placement for a workload. For how topology-aware scheduling works, see [Topology-Aware Scheduling](../overview/concepts/topology-aware-scheduling.md).

## Before You Begin

The administrator has created a Topology. See [Set Up Topology-Aware Scheduling](../administer/set-up-topology-aware-scheduling.md).

## Set Topology Constraints

### Required Placement

To enforce strict rack-level locality, a workload can be annotated as follows:
```yaml
kai.scheduler/topology: "cluster-topology"
kai.scheduler/topology-required-placement: "cloud.provider.com/topology-rack"
```

### Preferred Placement

For soft affinity, the annotation can specify a preferred placement:
```yaml
kai.scheduler/topology: "cluster-topology"
kai.scheduler/topology-preferred-placement: "cloud.provider.com/topology-rack"
```

### Required and Preferred Together

Such constraint can be expressed as:
```yaml
kai.scheduler/topology: "cluster-topology"
kai.scheduler/topology-required-placement: "cloud.provider.com/topology-block"
kai.scheduler/topology-preferred-placement: "cloud.provider.com/topology-rack"
```

## Multi-Level Constraints

### Independent SubGroup Constraints

The following example defines a PodGroup with two independent SubGroups (`subgroup-a` and `subgroup-b`).

Each SubGroup:
- Has its own `minMember` requirement for gang scheduling.
- Requires all its pods to be scheduled on the same rack, defined by the topology key `topology/rack`.

```yaml
apiVersion: scheduling.run.ai/v2alpha2
kind: PodGroup
metadata:
  name: sample1
spec:
  queue: test
  priorityClassName: inference
  minSubGroup: 2
  subGroups:
    - name: subgroup-a
      minMember: 2
      topologyConstraint:
        topology: "cluster-topology"
        requiredTopologyLevel: "topology/rack"
    - name: subgroup-b
      minMember: 3
      topologyConstraint:
        topology: "cluster-topology"
        requiredTopologyLevel: "topology/rack"
```

The desired scheduling result is that both SubGroups are required, and pods of each SubGroup are scheduled on the same rack, possibly on different racks for each SubGroup.

#### Example Pods
The following pod examples reference the sample1 PodGroup and are associated with their respective SubGroups:

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: pod-a1
  annotations:
    pod-group-name: sample1
  labels:
    kai.scheduler/subgroup-name: subgroup-a
spec:
  containers:
    - name: worker
      image: ubuntu
      command: ["sleep", "infinity"]


apiVersion: v1
kind: Pod
metadata:
  name: pod-b1
  annotations:
    pod-group-name: sample1
  labels:
    kai.scheduler/subgroup-name: subgroup-b
spec:
  containers:
    - name: worker
      image: ubuntu
      command: ["sleep", "infinity"]
```

### Cross-SubGroup and Hierarchical Constraints

More complex scheduling scenarios require coordination across SubGroups to enforce locality at multiple topology levels.
For example:
- The entire workload is scheduled within a single zone.
- SubGroups A and B must be co-located under the same spine (assuming spine is a higher-level topology domain).
- Each leaf SubGroup must still ensure its pods are placed within the same rack.
- Another SubGroup (C) can operate independently under a different rack-level constraint.

The example below illustrates this configuration:

```yaml
apiVersion: scheduling.run.ai/v2alpha2
kind: PodGroup
metadata:
  name: sample2
spec:
  queue: test
  priorityClassName: inference
  minSubGroup: 2
  topologyConstraint:
    topology: "cluster-topology"
    requiredTopologyLevel: "topology/zone"
  subGroups:
    - name: subgroup-ab
      minSubGroup: 2
      topologyConstraint:
        topology: "cluster-topology"
        requiredTopologyLevel: "topology/spine"
    - name: subgroup-a
      minMember: 1
      parent: subgroup-ab
      topologyConstraint:
        topology: "cluster-topology"
        requiredTopologyLevel: "topology/rack"
    - name: subgroup-b
      minMember: 2
      parent: subgroup-ab
      topologyConstraint:
        topology: "cluster-topology"
        requiredTopologyLevel: "topology/rack"
    - name: subgroup-c
      minMember: 3
      topologyConstraint:
        topology: "cluster-topology"
        requiredTopologyLevel: "topology/rack"
```

#### Example Pods for Hierarchical PodGroup

The following example definitions demonstrate how pods are associated with their respective subgroups within the `sample2` PodGroup.
Each pod specifies:
- The annotation `pod-group-name` to associate with the PodGroup.
- The label `kai.scheduler/subgroup-name` to specify the subgroup membership.

The scheduler activates placement once the PodGroup and SubGroup thresholds are met. In `sample2`, `minSubGroup: 2` at the PodGroup level requires both direct children (`subgroup-ab` and `subgroup-c`), and `minSubGroup: 2` on `subgroup-ab` requires both `subgroup-a` and `subgroup-b`.

```yaml
## Subgroup A
apiVersion: v1
kind: Pod
metadata:
  name: pod-a1
  annotations:
    pod-group-name: sample2
  labels:
    kai.scheduler/subgroup-name: subgroup-a
spec:
  containers:
    - name: worker
      image: ubuntu
      command: ["sleep", "infinity"]


## Subgroup B
apiVersion: v1
kind: Pod
metadata:
  name: pod-b1
  annotations:
    pod-group-name: sample2
  labels:
    kai.scheduler/subgroup-name: subgroup-b
spec:
  containers:
    - name: worker
      image: ubuntu
      command: ["sleep", "infinity"]


## Subgroup C
apiVersion: v1
kind: Pod
metadata:
  name: pod-c1
  annotations:
    pod-group-name: sample2
  labels:
    kai.scheduler/subgroup-name: subgroup-c
spec:
  containers:
    - name: worker
      image: ubuntu
      command: ["sleep", "infinity"]
```

## Segment-Based Placement

### Annotations

Segment annotations are placed on the **PodTemplate** of the replica that should be segmented (e.g. the `Worker` template of a `PyTorchJob`, or the `workerTemplate` of a `LeaderWorkerSet`).


| Annotation                                           | Required                 | Description                                                                                |
| ---------------------------------------------------- | ------------------------ | ------------------------------------------------------------------------------------------ |
| `kai.scheduler/topology`                             | Yes                      | Name of the `Topology` resource to use. May also be set at the workload level.             |
| `kai.scheduler/segment-size`                         | Yes                      | Number of pods per segment. Must be greater than 1 and not greater than the replica count. |
| `kai.scheduler/segment-topology-required-placement`  | One of these is required | Topology level that all pods within a segment must share (hard constraint).                |
| `kai.scheduler/segment-topology-preferred-placement` |                          | Topology level that pods within a segment should share when possible (soft constraint).    |


Notes:

- The `kai.scheduler/topology` annotation may be set on the workload root or on the PodTemplate. When both are set, the PodTemplate annotation wins.
- If `kai.scheduler/topology` cannot be resolved, segment annotations are ignored.
- For LeaderWorkerSet, `segment-size` may also be set via `spec.leaderWorkerTemplate.subGroupPolicy.subGroupSize`. The annotation takes effect only when that field is not set.

### Supported Workloads

| Workload Kind           | Default Index Label                        | Notes                                                                                                                                              |
| ----------------------- | ------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| `PyTorchJob` (Kubeflow) | `training.kubeflow.org/replica-index`      | Segmentation applies to the `Worker` replica only.                                                                                                 |
| `LeaderWorkerSet`       | `leaderworkerset.sigs.k8s.io/worker-index` | The leader pod has index 0; workers start at 1. Segmentation honours `subGroupPolicyType` (`LeaderWorker` or `LeaderExcluded`).                     |


Segmentation for other workload kinds is not currently wired up. For those workloads, use a hand-written `PodGroup` with explicit subgroups as described in [Multi-Level Topology Aware Scheduling](../overview/concepts/topology-aware-scheduling.md#multi-level-topology).

### Example: PyTorchJob — Single-Level (Rack)

A PyTorchJob with 16 workers, split into 4 segments of 4 workers, each segment co-located on the same rack.

```yaml
apiVersion: kubeflow.org/v1
kind: PyTorchJob
metadata:
  name: pytorch-tp4
spec:
  pytorchReplicaSpecs:
    Master:
      replicas: 1
      template:
        spec:
          containers:
            - name: pytorch
              image: pytorch/pytorch:latest
    Worker:
      replicas: 16
      template:
        metadata:
          annotations:
            kai.scheduler/topology: "cluster-topology"
            kai.scheduler/segment-size: "4"
            kai.scheduler/segment-topology-required-placement: "cloud.provider.com/topology-rack"
        spec:
          containers:
            - name: pytorch
              image: pytorch/pytorch:latest
```

Result: workers 0-3 are placed on one rack, 4-7 on a (possibly different) rack, and so on. Different segments may land on different racks.

### Example: PyTorchJob — Multi-Level (Zone + Rack)

The whole job is constrained to a single zone, while each segment of 4 workers is co-located on a single rack inside that zone.

```yaml
apiVersion: kubeflow.org/v1
kind: PyTorchJob
metadata:
  name: pytorch-tp4-zoned
  annotations:
    kai.scheduler/topology: "cluster-topology"
    kai.scheduler/topology-required-placement: "topology.kubernetes.io/zone"
spec:
  pytorchReplicaSpecs:
    Master:
      replicas: 1
      template:
        spec:
          containers:
            - name: pytorch
              image: pytorch/pytorch:latest
    Worker:
      replicas: 16
      template:
        metadata:
          annotations:
            kai.scheduler/segment-size: "4"
            kai.scheduler/segment-topology-required-placement: "cloud.provider.com/topology-rack"
        spec:
          containers:
            - name: pytorch
              image: pytorch/pytorch:latest
```

The workload-level annotation pins the entire job to one zone; the PodTemplate-level segment annotation enforces rack co-location within each group of 4 workers.

### Example: LeaderWorkerSet — LeaderWorker Policy

A LeaderWorkerSet with 1 leader and 4 workers per group, split into segments of 2. With the default `LeaderWorker` policy, the leader is grouped together with the workers in the first segment.

```yaml
apiVersion: leaderworkerset.x-k8s.io/v1
kind: LeaderWorkerSet
metadata:
  name: lws-segmented
spec:
  replicas: 1
  leaderWorkerTemplate:
    size: 5
    subGroupPolicy:
      subGroupSize: 2
      subGroupPolicyType: LeaderWorker
    leaderTemplate:
      spec:
        containers:
          - name: leader
            image: my/image:latest
    workerTemplate:
      metadata:
        annotations:
          kai.scheduler/topology: "cluster-topology"
          kai.scheduler/segment-topology-required-placement: "cloud.provider.com/topology-rack"
      spec:
        containers:
          - name: worker
            image: my/image:latest
```

For `LeaderExcluded` policy the leader sits in its own SubGroup outside the segments. `LeaderExcluded` is only supported when `(size - 1)` is divisible by `subGroupSize`.

### Limitations and Notes

- **Pod index is not the distributed-training rank.** Segments are assigned at scheduling time using the static pod-index label set by the workload controller. Frameworks that reassign ranks dynamically at runtime (for example, `torchrun` with elastic membership) may end up with rank assignments that do not match the segment layout. Segment-based co-location still applies, but users should be aware that the rank a process sees inside the container is independent of which segment its pod belongs to. For frameworks where rank tracks pod index, a process can compute its segment as `segment_index = pod_index / segment_size`.
- **`segment-size` must be > 1 and ≤ replica count.** Other values are rejected.
- **`LeaderExcluded` requires divisibility.** For LeaderWorkerSet, `LeaderExcluded` requires `(size - 1)` to be divisible by `subGroupSize`.
- **Topology required.** If `kai.scheduler/topology` cannot be resolved (neither on the workload nor on the PodTemplate), segment annotations are silently ignored.
- **Limited workload coverage.** Today only `PyTorchJob` (Worker replica) and `LeaderWorkerSet` honour these annotations. For other workloads, define segments explicitly via the `PodGroup` API — see [Multi-Level Topology Aware Scheduling](../overview/concepts/topology-aware-scheduling.md#multi-level-topology).
- **Interaction with semi-preemptible.** Combining `segment-size` with `preemptibility: semi-preemptible` is allowed, but its effect depends on the emitted tree: a LeaderWorkerSet segmented tree is fully gang and has no elastic surplus, so the workload behaves as non-preemptible, while a `PyTorchJob` with `minReplicas` leaves trailing segments at `minAvailable: 0` and those pods stay elastic. See [semi-preemptible](../overview/concepts/priority-and-preemption.md#semi-preemptible-workloads).
