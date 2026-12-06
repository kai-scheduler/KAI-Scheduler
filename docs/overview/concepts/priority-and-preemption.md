# Priority and Preemption

Priority is the value of the Kubernetes PriorityClass that a workload carries, and the scheduler uses it in two ways: it schedules higher-priority workloads first inside a queue, and it can preempt, which means evict, lower-priority workloads in the same queue to make room for a higher-priority one. Whether a workload can be preempted depends on its preemptibility, which can be preemptible, non-preemptible, or semi-preemptible. This page explains how a workload gets its priority and its preemptibility, when preemption happens, and how a preemption delay holds back a workload that is waiting for resources. Taking resources from another queue is a different mechanism, reclaim, which is explained in [Fair Share and Reclaim](fair-share-and-reclaim.md).

## Priority and Preemptibility

### Priority Classes

The priority of a workload is the value of a Kubernetes PriorityClass, and a higher value means a higher priority. KAI Scheduler installs four PriorityClasses:

| Priority class | Value | Used for |
| --- | --- | --- |
| `train` | 50 | Preemptible training workloads |
| `build-preemptible` | 75 | Preemptible build and interactive workloads |
| `build` | 100 | Non-preemptible build and interactive workloads |
| `inference` | 125 | Non-preemptible inference workloads |

KAI Scheduler supports any PriorityClass in the cluster. A workload whose PriorityClass does not exist receives the default priority, which is the value of the cluster's default PriorityClass, or 50 if the cluster has none.

### Workload Default Priority

A workload has one priority class. For most workload types, the Pod Grouper looks for it in three places, in this order: the `priorityClassName` label on the workload, the `priorityClassName` label on its pods, and the `priorityClassName` field of the pod spec. It skips any value that is not the name of an existing PriorityClass. Some workload types have their own label. For example, Ray workloads use the `ray.io/priority-class-name` label, which takes precedence over these. When none of the places gives a valid class, the Pod Grouper uses a default that depends on the workload type:

1. Inference for a Kubernetes Deployment or a Knative Service.
2. Build for a Kubeflow Notebook.
3. Train for most other workloads.

### Preemptibility

A workload is preemptible, non-preemptible, or semi-preemptible, which is described in [Semi-Preemptible Workloads](#semi-preemptible-workloads). By default the priority decides: a priority below 100 is preemptible, and a priority of 100 or higher is non-preemptible. To override the default, set the `kai.scheduler/preemptibility` label on the workload or its pods, or the `preemptibility` field of the PodGroup. See [Set Priority and Preemption](../../user/set-priority-and-preemption.md).

A non-preemptible workload can only use the in-quota resources of its queue. It cannot go over quota, and it cannot be preempted or reclaimed. See [Queues and Hierarchy](queues-and-hierarchy.md).

### Semi-Preemptible Workloads

> **Alpha.** Semi-preemptible is alpha functionality. The behavior may change in future releases, and it is not recommended for production workloads yet. One known limitation: the scheduler recomputes the core pods in every scheduling cycle, so a SubGroup that reaches its own minimum only after the workload has started can take the core place of a SubGroup that was already running. This changes how much of the workload counts against the quota as non-preemptible.

A semi-preemptible workload is non-preemptible up to its minimal required shape and preemptible above it. The minimal required shape is the `minMember` pods of each leaf group and, in a workload with SubGroups, the `minSubGroup` child SubGroups of each parent group. The pods in the minimal shape are the core pods. They stay within the quota of the queue and the scheduler cannot preempt or reclaim them. Everything above the minimal shape is elastic: it can run over quota, and the scheduler preempts or reclaims it first. This lets an inference or elastic training workload keep a guaranteed minimum and still use spare capacity when there is some.

When more pods or SubGroups run than the minimum requires, the scheduler picks the core ones in this way. Among the child SubGroups of a group, the ones that already have their own minimum running come first, and the rest are ordered by name, so the choice stays the same from one cycle to the next. In a leaf group, the core pods are the first ones in the scheduler's pod order, and the pods beyond `minMember` are elastic.

An elastic SubGroup is also elastic inside: reclaim shrinks it toward its own `minMember` one pod at a time, and only when it is at that minimum does the scheduler drop it as a whole SubGroup. A core SubGroup shrinks to its `minMember` in the same way, because the pods above its minimum are elastic too, but the scheduler never drops it.

Two special cases follow. A semi-preemptible workload whose pod count equals its `minMember` behaves like a non-preemptible workload, because it has no elastic part. A semi-preemptible workload with a `minMember` of 0 behaves like a preemptible one, because it has no core part.

### What Priority Does

1. **Scheduling order.** Inside a queue, the scheduler tries to schedule higher-priority workloads first.
2. **Preemption.** When a queue has no room, a higher-priority workload can evict lower-priority preemptible workloads in the same queue. See the next section.

Priority only counts inside a queue. The priority of a queue is a separate setting that decides which queues receive surplus resources first. [How Scheduling Works](how-scheduling-works/README.md) compares the two.

## Preemption

Preemption lets a higher-priority workload take the place of a lower-priority one in the same queue. It happens only when all of these are true:

1. The preemptor has pending pods, and its preemption delay, if it has one, has passed.
2. The preemptor and the victim are in the same queue.
3. The victim is preemptible, or semi-preemptible, in which case the scheduler can take only the pods above its minimal required shape.
4. The victim has strictly lower priority than the preemptor.
5. The victim has at least one running pod.

A non-preemptible workload can also trigger preemption, but only if starting it keeps its queue within its quota. A preemption delay holds a pending workload back from preempting. It is explained below.

### Preemption Delay

When a pending workload cannot fit in the cluster, the scheduler can evict other workloads to make room for it. In a cluster with an autoscaler, this competes with the autoscaler: workloads are evicted even when a new node would arrive within minutes. A preemption delay gives a pending workload a waiting window in which it does not evict anyone. During the window the workload stays pending and unschedulable, so the cluster autoscaler can react to it and add capacity. If enough capacity appears, the workload is scheduled without disrupting any other workload. If not, the workload can start evicting when the window ends.

A workload that is within its window:

- Does not trigger preemption, reclaim, or consolidation.
- Is still scheduled normally into free capacity. The delay never slows plain allocation.
- Can still be evicted once it is running. The delay does not protect a workload from eviction. For that, use [preemptibility](#preemptibility).

The window starts when the workload is created. If the workload is evicted and becomes pending again, a new window starts from the time of the eviction, so each placement attempt gives the autoscaler a fresh window.

You set the delay with the `kai.scheduler/preemption-delay` annotation or the `preemptionDelay` field of the PodGroup. See [Set Priority and Preemption](../../user/set-priority-and-preemption.md).

## Where to Go Next

- [Set Priority and Preemption](../../user/set-priority-and-preemption.md): how to set a priority class, use a preemption delay, and turn on semi-preemptible workloads.
- [Fair Share and Reclaim](fair-share-and-reclaim.md): how resources are reclaimed between queues.
- [How Scheduling Works](how-scheduling-works/README.md): how workload priority differs from queue priority, and how preemption and reclaim work.
