# Workloads, PodGroups and SubGroups

A **workload** is a unit of work that you run on the cluster, such as a training job or an inference service. It can be a single pod or many pods. KAI Scheduler schedules each workload as one **PodGroup**, a Kubernetes object that represents the pods of the workload and holds the settings that apply to all of them: the queue, the priority, how many pods must start together, and where they must be placed. For workloads made of several parts with different roles, a PodGroup can also contain **SubGroups**, smaller groups of pods that each have their own minimum.

## Workloads and PodGroups

A workload can be a single pod or many pods spread across nodes. A large training workload can use dozens of nodes, and an inference workload can use many pods (replicas).

Every workload gets a PodGroup, even a single pod. A PodGroup represents the pods that belong to one workload, so a distributed PyTorch training workload with 32 workers is one PodGroup. The PodGroup belongs to one queue, and to the shard whose label it carries.

The scheduler handles each pod as part of its PodGroup. It applies the settings of the group consistently to all of its pods: the minimum number of pods, the priority, whether the group can be preempted, where it must be placed, and so on.

A PodGroup can require that its pods start together. This matters for workloads made of several pods. A training job with 8 worker pods, for example, only makes progress when all 8 are running. If the scheduler placed pods one by one, it could start 5 of them and leave 3 waiting, and the 5 running pods would hold GPUs while doing no useful work. The PodGroup gives the scheduler the information it needs to avoid this. How the scheduler uses it is explained in [Gang Scheduling and Elasticity](gang-scheduling-and-elasticity.md).

Whether a PodGroup requires this depends on its minimum number of pods. A Kubernetes Job, for example, gets a minimum of 1 by default, so its pods can start one by one.

## How a Workload Gets a PodGroup

A PodGroup is created in one of two ways. In most cases, the Pod Grouper creates it for you. You can also create a PodGroup yourself, as described in [External PodGroups](#external-podgroups).

The Pod Grouper is a controller of KAI Scheduler. It watches the pods that use the scheduler (`schedulerName: kai-scheduler`). For each new pod, it does the following:

1. It finds the top-level object that owns the pod, such as a Job, a Deployment, or a PyTorchJob. For some owners, such as an Argo Workflow, it uses the next owner down instead. A pod with no owner is its own top-level object.
2. It creates the PodGroup for that owner, or updates it if it already exists. By default, the name is `pg-<owner-name>-<owner-uid>`. Some workload types use a different name.
3. It fills in the PodGroup from the labels and annotations of the owner. A setting that is not provided gets a default that depends on the type of workload. For example, a Job gets the `train` priority class and a minimum of 1 pod, and a Deployment gets the `inference` priority class.
4. It writes the name of the PodGroup on each pod, in the `pod-group-name` annotation.

All the pods of one workload have the same top-level owner, so they end up in the same PodGroup.

The Pod Grouper skips a pod when the pod or any of its owners has the `kai.scheduler/skip-podgrouper: "true"` annotation. This is how external PodGroups are supported.

## What a PodGroup Holds

A PodGroup is a Kubernetes custom resource of the kind `PodGroup`, in the API group `scheduling.run.ai` (version `v2alpha2`). It is namespaced and lives in the namespace of its workload. See the [CRD Reference](../../reference/crd-reference.md).

A PodGroup has two parts. The spec says what the scheduler should do, and the status records what the scheduler has done.

The spec holds these settings. When the Pod Grouper creates the PodGroup, it reads each one from a label or annotation on the workload, listed in the last column. For a PodGroup that you create yourself, you write the setting in the spec.

| Setting | What it does | Label or annotation on the workload |
| --- | --- | --- |
| Minimum members (`minMember`) | The number of pods that must be schedulable before any pod of the group starts. If there are not enough resources for all of them, no pod starts. A value of 0 means there is no gang requirement, and the pods are scheduled elastically, which means each pod is placed when resources are available. | The `kai.scheduler/batch-min-member` annotation. The value must be 1 or more. For a Job, the default is 1. |
| Queue | The queue the group belongs to. If the queue does not exist, the group is not scheduled. | The `kai.scheduler/queue` label. It is read from the top-level workload first and then from the pod. |
| Priority | The priority class of the group. See [Priority and Preemption](priority-and-preemption.md). | The `priorityClassName` label on the top-level workload or the pod, or the priority class of the pod. If none is set, the default for the workload type is used. |
| Preemptibility | Whether the group can be preempted by higher-priority workloads. When it is not set, it follows from the priority class. | The `kai.scheduler/preemptibility` label. |
| Preemption delay | How long a pending group waits before it can trigger evictions. See [Priority and Preemption](priority-and-preemption.md). | The `kai.scheduler/preemption-delay` annotation. |
| Stale grace period | How long a stale group keeps running before it is evicted. See [Gang Scheduling and Elasticity](gang-scheduling-and-elasticity.md). | The `kai.scheduler/staleness-grace-period` annotation. |
| Topology constraint | Where in the data center the pods must or should be placed. See [Topology-Aware Scheduling](topology-aware-scheduling.md). | The `kai.scheduler/topology` annotations. |
| SubGroups | Smaller groups inside the PodGroup. See the next section. | The `kai.scheduler/subgroup-name` label on the pods, or the `kai.scheduler/segment-size` annotation for segments. |

The status is written by the scheduler. It holds the conditions of the group, the resources the group requested and the resources it was allocated, and the scheduling state. When a group cannot be scheduled, the status also explains why. You read the status but you do not set it.

For every field, see the [CRD Reference](../../reference/crd-reference.md).

## Multi-Level SubGroups

Some workloads are built from several parts with different roles. In a distributed inference workload, for example, each replica can be a leader and a set of workers, and the replicas can be grouped into sets. Each part needs its own minimum number of pods, so the PodGroup holds them as SubGroups. SubGroups form a hierarchy: the PodGroup is at the top, SubGroups sit under it, and each SubGroup points to its parent. A SubGroup without a parent sits directly under the PodGroup. Pods belong only to the lowest level, the leaf SubGroups.

Each SubGroup has a name and can define:

- **`minMember`** - The minimum number of pods for a SubGroup that holds pods directly. This is a leaf SubGroup.
- **`minSubGroup`** - The minimum number of direct child SubGroups for a SubGroup that holds other SubGroups. When it is omitted, all direct children are required.
- **`parent`** - The name of the SubGroup that contains this one. A SubGroup without a parent sits directly under the PodGroup.
- **Topology constraint** - Where the pods of this SubGroup must be placed. See [Topology-Aware Scheduling](topology-aware-scheduling.md).

A PodGroup itself also follows this rule: it uses either `minMember` or `minSubGroup`, never both. Each pod names its SubGroup with the `kai.scheduler/subgroup-name` label.

## Example

This PodGroup, written by hand, has two SubGroups, a leader that needs 1 pod and workers that need 3 pods. Both are required, so the workload starts only when 4 pods can be placed.

```yaml
apiVersion: scheduling.run.ai/v2alpha2
kind: PodGroup
metadata:
  name: example
spec:
  queue: default-queue
  priorityClassName: train
  minSubGroup: 2
  subGroups:
    - name: leader
      minMember: 1
    - name: workers
      minMember: 3
```

A pod joins this group with an annotation for the PodGroup and a label for the SubGroup:

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: worker-1
  annotations:
    pod-group-name: example
  labels:
    kai.scheduler/subgroup-name: workers
```

## PodGroups and Queues

A PodGroup belongs to exactly one queue, which is set in `spec.queue`. For a PodGroup created by the Pod Grouper, the queue comes from the `kai.scheduler/queue` label, which is read from the top-level workload first and then from the pod. A workload with no label goes to `default-queue`. For a PodGroup that you create yourself, the queue in the spec is the one that counts, and the queue labels on the pods are not used. All the pods of a group are therefore charged to the same queue. See [Queues and Hierarchy](queues-and-hierarchy.md).

## External PodGroups

You can create a PodGroup yourself, or have another controller create it. This is useful when several workloads must be scheduled together as one group, or when an outside controller owns the lifecycle of the group.

To use an external PodGroup:

- Create the PodGroup in the same namespace as the pods.
- Set the `pod-group-name` annotation on the pods to the name of the PodGroup. For a workload, set it on the pod template.
- Set the `kai.scheduler/subgroup-name` label on the pods when the PodGroup uses SubGroups.
- Set the `kai.scheduler/skip-podgrouper: "true"` annotation on the workload, or on any owner of its pods. The Pod Grouper then does not create another PodGroup and does not change the membership.

The scheduler treats an external PodGroup as follows:

- The queue in `spec.queue` is the one that counts.
- If a pod names a PodGroup that does not exist yet, the scheduler leaves the pod unchanged.
- If a pod names a SubGroup that does not exist in the PodGroup, the scheduler ignores that pod for scheduling and sets a pod condition that explains the invalid SubGroup.

For the steps, see [Run Batch Workloads](../../user/run-batch-workloads.md#external-podgroups).

## Where to Go Next

- [Gang Scheduling and Elasticity](gang-scheduling-and-elasticity.md) - How the scheduler uses the minimum members and SubGroups.
- [Queues and Hierarchy](queues-and-hierarchy.md) - How a queue is chosen and what it controls.
- [Priority and Preemption](priority-and-preemption.md) - How the priority and preemptibility of a group are set.
- [Topology-Aware Scheduling](topology-aware-scheduling.md) - Placement constraints on a PodGroup and its SubGroups.
- [Submit a Workload](../../user/submit-a-workload.md) - The steps to set the queue and priority.
- [Run Batch Workloads](../../user/run-batch-workloads.md) - The steps to set the minimum number of pods and to use an external PodGroup.
- [Pod Grouper](../../developer/pod-grouper.md) - How each type of workload is grouped.
- [CRD Reference](../../reference/crd-reference.md) - Every field of the PodGroup.
