# Queues and Hierarchy

A queue is the unit that KAI Scheduler uses to divide the resources of a cluster among the teams, projects, or departments that share it. Each workload belongs to exactly one queue, and a workload must belong to a queue to be scheduled.

A queue has three resource settings:

- **Quota** - The resources guaranteed to the queue. They are always available to it, regardless of what other queues are doing.
- **Over-quota resources** - The resources a queue can use beyond its quota when the cluster has spare capacity.
- **Limit** - The maximum amount of resources the queue can use.

When several queues compete for the spare capacity, queue priority and over-quota weight determine how it is divided.

Queues can form a hierarchy. A queue that has child queues is a **parent queue**. It divides its resources among its child queues, and the scheduler does not schedule workloads that belong to it. A queue that has no child queues is a **leaf queue**. Only workloads in leaf queues are scheduled. For example, a department queue can be the parent of the queues of its teams.

## Default Queues

After installing KAI Scheduler, a default queue hierarchy is automatically created:
- `default-parent-queue` - Parent queue, at the top of the hierarchy. By default, this queue has no reserved resource quotas, allowing governance of resource distribution for its leaf queues.
- `default-queue` - Leaf queue, a child of `default-parent-queue`. Workloads should reference this queue.

Both queues are created with a quota of 0 and no limit. A workload in `default-queue` therefore has no guaranteed resources. Preemptible workloads can use the over-quota resources that are available, but non-preemptible workloads stay pending until the queue has a quota.

The expected default queues are in [default-queues.yaml](../../getting-started/quickstart/default-queues.yaml).

## Queue Attributes

| Attribute | Description | Units |
|-----------|-------------|-------|
| **Parent Queue** | The name of the queue's parent. A queue with no parent is a top-level queue. | Queue name |
| **Display Name** | An optional label for the queue, used for logging. | Text |
| **Quota** | Guaranteed resource allocation | CPU: millicores, Memory: MB, GPU: units |
| **Queue Priority** | Decides which queue is served first. Higher-priority queues receive the surplus first and are considered first for allocation. Priority only compares queues with the same parent. When `queuePriorityInQuotaReclaim` is enabled (a setting on the scheduling shard, off by default), it also affects reclaim of in-quota resources. See [Configure Fair Share and Reclaim](../../administer/configure-fair-share-and-reclaim.md#priority-based-in-quota-reclaim). Default: 100. | Integer (higher = first) |
| **Over-Quota Weight** | Resource distribution weight within a priority level. It is set for each resource. If it is not set, the weight is 0, and the queue receives none of the surplus for that resource. | Integer |
| **Limit** | Hard cap on resource consumption | Same as quota |
| **Preempt Min Runtime** | How long a running job in this queue is protected before it can be preempted. See [Configure Minimum Runtime](../../administer/configure-minimum-runtime.md). | Duration, for example `"30s"` |
| **Reclaim Min Runtime** | How long a running job in this queue is protected before it can be reclaimed. See [Configure Minimum Runtime](../../administer/configure-minimum-runtime.md). | Duration, for example `"30s"` |
| **Consolidation Min Runtime** | How long a running job in this queue is protected before it can be moved by consolidation. See [Configure Minimum Runtime](../../administer/configure-minimum-runtime.md). | Duration, for example `"5m"` |

Limits and quota are also enforced when running pods are resized in place; see [In-Place Pod Resize](in-place-resize.md).

## Resource Management

A queue manages three kinds of resources: CPU, memory, and GPU. The scheduler divides each kind on its own, so a queue can be at its limit for GPUs and well within it for CPU.

### Quota

The quota is the amount of a resource that a queue is guaranteed. It is available to the queue whenever its workloads need it. It is not a reservation: a queue only receives what its workloads request, and quota it does not use can be used by other queues.

A non-preemptible workload can only run within the quota. If starting it would take its queue, or any queue above it in the hierarchy, past its quota, the workload stays pending with the reason `NonPreemptibleOverQuota`. Preemptible workloads are not held to the quota. A quota of `-1` means unlimited quota.

### Over-Quota and Over-Quota Weight

When the cluster has more resources than all the quotas need, the remaining resources are the **surplus**. The part of the surplus that a queue uses is its **over-quota** resources. A queue can use them for preemptible workloads, up to its limit.

The scheduler gives the surplus to the queues with the highest priority first. Among queues of the same priority, it splits the surplus by over-quota weight: a queue with a weight of 2 receives twice as much as a queue with a weight of 1, and a queue with a weight of 0 receives none. No queue receives more than it requests. For the full calculation, see [Fair Share and Reclaim](fair-share-and-reclaim.md).

### Limit

The limit is the most a queue can use, quota and over-quota together. If starting a workload would take its queue, or any queue above it in the hierarchy, past the limit, the workload stays pending with the reason `OverLimit`. See [Special Values](#special-values) for what an unset limit and a limit of `-1` mean.

### Priority Among Sibling Queues

Queue priority decides which queues receive the surplus first. It only compares queues that share the same parent, which are sibling queues, and it does not change the quota that a queue is guaranteed.

### How the Hierarchy Divides Resources

The division starts at the top of the hierarchy. The top-level queues divide the resources of the shard, and the share that each of them receives is the amount that its child queues divide in turn, down to the leaf queues. At every level the same two steps apply: first each queue receives its quota, then the surplus is shared by priority and weight.

The quota and the limit are checked along the whole chain. A workload must fit within its own queue and within every queue above it.

When a workload stays pending because of a queue, its PodGroup status gives the reason. See [Troubleshoot Pending Workloads](../../troubleshooting/troubleshoot-pending-workloads.md).

## API Reference

A queue is a cluster-scoped Kubernetes custom resource of the kind `Queue`, in the API group `scheduling.run.ai` (version `v2`). For all the custom resources of KAI Scheduler, see the [CRD Reference](../../reference/crd-reference.md).

### Queue Specification
```yaml
apiVersion: scheduling.run.ai/v2
kind: Queue
metadata:
  name: example-queue
spec:
  displayName: "Example Queue"           # Optional: logging purposes
  parentQueue: "parent-queue"            # Optional: hierarchical structure
  priority: 100                          # Optional: allocation precedence
  preemptMinRuntime: "30s"               # Optional: protection from preemption
  reclaimMinRuntime: "30s"               # Optional: protection from reclaim
  consolidationMinRuntime: "5m"          # Optional: protection from consolidation
  resources:
    cpu: ResourceQuota
    memory: ResourceQuota
    gpu: ResourceQuota
```

### Resource Quota Structure
```yaml
resources:
  cpu:
    quota: 2000                          # 2 CPU cores guaranteed
    overQuotaWeight: 1                   # Distribution weight
    limit: 4000                          # Max 4 CPU cores
  memory:
    quota: 4096                          # 4GB guaranteed
    overQuotaWeight: 1
    limit: 8192                          # Max 8GB
  gpu:
    quota: 2                             # 2 GPU units guaranteed
    overQuotaWeight: 1
    limit: 4                             # Max 4 GPU units
```

## Resource Configuration

### Special Values
| Field | Value | Behavior |
|-------|-------|----------|
| `quota` | `-1` | Unlimited quota |
| `quota` | `0` or unset | No guaranteed resources (default) |
| `limit` | `-1` | No limit |
| `limit` | `0` or unset | No resources of this type can be allocated to the queue, including its quota (default) |

Each resource (`cpu`, `memory`, `gpu`) is checked on its own. If a queue omits a resource or its `limit`, the limit for that resource is `0`, and workloads that request it stay pending with an `OverLimit` condition such as `Limit is 0 GB`. Set `limit: -1` for every resource you do not want to cap.

### Resource Units

The quota and the limit of a queue use these units:

| Resource | Unit |
|----------|------|
| CPU | Millicores. 1000 millicores = 1 CPU core. |
| Memory | Megabytes. 1 MB = 10⁶ bytes. |
| GPU | GPU units. See [GPU Units](#gpu-units). |

#### GPU Units

A queue counts GPU resources in aggregate GPU units. Each GPU request is converted to units as follows:

| Request | Units |
|---------|-------|
| Whole GPU (`nvidia.com/gpu`) | 1 unit for each GPU. |
| Fractional GPU | The requested fraction for each device. For example, two pods that each request `gpu-fraction: "0.5"` use 1 unit together. A memory-based fractional request is converted to GPU units from the requested memory and the GPU memory capacity. See [GPU Sharing](../../gpu-sharing/README.md#choose-an-annotation-style). |
| [MIG](https://docs.nvidia.com/datacenter/tesla/mig-user-guide/latest/introduction.html) device (`nvidia.com/mig-Xg.Ygb`) | X units, where X is the number before `g` in the profile name. See [supported MIG profiles](https://docs.nvidia.com/datacenter/tesla/mig-user-guide/latest/supported-mig-profiles.html). |

Whole GPUs, fractional requests, and MIG devices share the same quota and limit. The quota and the limit do not reserve a particular MIG profile or guarantee that a matching device is available. GPU units are not physical GPU equivalents: a whole GPU counts as 1 unit, and a `mig-7g.*` device counts as 7 units.

## Examples

### GPU Quota with MIG and Fractional Requests

For a queue with `gpu.quota: 2` and `gpu.limit: 2`, two `mig-1g.*` devices, one `mig-2g.*` device, or two whole GPUs each consume 2 GPU units and reach the limit. One `mig-3g.*` device consumes 3 units and exceeds the limit. Requests within the limit still require suitable devices to be available.

Two pods each requesting `gpu-fraction: "0.5"` consume 1 unit together. Adding one `mig-1g.*` device consumes the second unit and reaches the same limit.

### Basic Queue
```yaml
apiVersion: scheduling.run.ai/v2
kind: Queue
metadata:
  name: research-team
spec:
  displayName: "Research Team"
  resources:
    cpu:
      quota: 1000
      limit: 2000
    memory:
      quota: 0
      limit: -1
    gpu:
      quota: 1
      limit: 2
```

### Hierarchical Queue 
```yaml
apiVersion: scheduling.run.ai/v2
kind: Queue
metadata:
  name: ml-team
spec:
  displayName: "ML Team"
  parentQueue: "research-team"
  priority: 200
  resources:
    cpu:
      quota: 500
      overQuotaWeight: 2
      limit: -1
    memory:
      quota: 0
      limit: -1
    gpu:
      quota: 1
      overQuotaWeight: 1
      limit: -1
```

### Unlimited Queue
`-1` is not filled in for you: set it on every resource.
```yaml
apiVersion: scheduling.run.ai/v2
kind: Queue
metadata:
  name: burst-queue
spec:
  resources:
    cpu:
      quota: -1                          # Unlimited quota
      limit: -1                          # No limit
    memory:
      quota: -1                          # Unlimited quota
      limit: -1                          # No limit
    gpu:
      quota: 0                           # No guarantee
      limit: -1                          # No limit
```

## How a Workload Reaches Its Queue

A workload chooses its queue with the `kai.scheduler/queue` label. The scheduler reads the label from the top-level workload object first and then from the pod. A workload with no label goes to `default-queue`. The Pod Grouper, a component of KAI Scheduler, usually creates a PodGroup for the workload, and the PodGroup belongs to that queue.

A workload on a queue that does not exist stays pending. For the steps to set the label, see [Submit a Workload](../../user/submit-a-workload.md).

## Where to Go Next

- [Configure Queues, Quota, and Limits](../../administer/configure-queues-quota-and-limits.md) - How to create, change, and delete queues.
- [Submit a Workload](../../user/submit-a-workload.md) - How to send a workload to a queue.
- [How Scheduling Works](how-scheduling-works/README.md) - How queues, priority, fairness, preemption, and reclaim interact.
