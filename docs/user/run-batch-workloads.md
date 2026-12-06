# Run Batch Workloads

Run batch workloads with KAI Scheduler. For how gang scheduling works, see [Gang Scheduling and Elasticity](../overview/concepts/gang-scheduling-and-elasticity.md).

## BatchJob

To run a simple batch job with multiple pods that will be scheduled separately, run the following command:
```
kubectl apply -f example/batch-job.yaml
```
This will create 2 pods that will be scheduled separately. Both pods will either run at the same time or sequentially, depending on the available resources in the cluster.

## Min Member Override

To require a minimum number of pods to be scheduled together (gang scheduling) for a batch Job or JobSet, use the `kai.scheduler/batch-min-member` annotation on the Job or JobSet resource:
```
kubectl apply -f example/batch-job-min-member.yaml
```
This will create a job with parallelism of 6, but requires at least 2 pods to be scheduled together before any pod starts running. This is useful for workloads like hyperparameter optimization (HPO) where you want a minimum level of parallelism but don't need all pods running simultaneously.

For JobSets, KAI creates a single PodGroup per JobSet with a parent SubGroup per replicatedJob and a leaf SubGroup per replica. The `kai.scheduler/batch-min-member` annotation behaves at two levels:

- On the **JobSet** resource: overrides the root `minSubGroup` (how many top-level subgroups must be schedulable). If the user didn't set an override, the value will be 1 if the jobset has an "InOrder" policy. Otherwise ("AnyOrder"), the value will be equal to the amount of replicatedJob provided in the jobset. 
- On a **replicatedJob's `template.metadata.annotations`**: overrides the `minMember` of every leaf SubGroup of that replicatedJob. Defaults to `template.spec.parallelism` when absent.

## External PodGroups

KAI also supports PodGroups that are created outside the podgrouper. This is useful when multiple workloads should join the same gang or when an external controller owns the PodGroup lifecycle.

Use the following contract:

- Create the `PodGroup` explicitly.
- Set `pod-group-name` on the pod template metadata to join that PodGroup.
- Set `kai.scheduler/subgroup-name` on the pod template metadata labels when using non-default subgroups.
- Set `kai.scheduler/skip-podgrouper: "true"` on the workload or any readable owner in the owner chain to prevent podgrouper from creating or rewriting PodGroup membership.

Example:

```bash
kubectl apply -f examples/batch/external-podgroup-job.yaml
```

Behavior notes:

- `PodGroup.spec.queue` is authoritative for scheduling.
- If a pod references a PodGroup that does not exist yet, KAI leaves that case unchanged and does not set a new pod condition.
- If a pod references a subgroup that does not exist in the PodGroup, KAI ignores only that pod for scheduling and sets a pod condition explaining the invalid subgroup.

## PyTorchJob

To run in a distributed way across multiple pods, you can use PyTorchJob.

### Prerequisites
This requires the [kubeflow-training-operator-v1](https://www.kubeflow.org/docs/components/trainer/legacy-v1/) to be installed in the cluster.

### Instructions
Apply the following command to create a sample PyTorchJob with a master pod and two worker pods:
```
kubectl apply -f example/pytorch-job.yaml
```
Since gang scheduling is used, all 3 pods will be scheduled together, or none will be scheduled until resources become available in the cluster. 

## Set the Stale Grace Period

You can configure the grace period via two methods:

### 1. PodGroup spec

Set the grace period on a workload that creates a PodGroup:

```yaml
apiVersion: scheduling.run.ai/v2alpha2
kind: PodGroup
spec:
  stalenessGracePeriod: 1m
```

### 2. Annotation

Set the annotation `kai.scheduler/staleness-grace-period` on the PodGroup, a parent resource, or individual pods:

```yaml
apiVersion: v1
kind: Pod
metadata:
  annotations:
    kai.scheduler/staleness-grace-period: "1m"
```

The value is a Go duration (`"30s"`, `"5m"`, `"1h"`). Invalid values cause the field to be ignored. Negative values disable stale eviction for the podgroup entirely. Missing field uses the scheduler's global default (configurable via `globalDefaultStalenessGracePeriod` in the scheduler config, default is 60s).

### Example

See [examples/staleness-grace-period](../../examples/staleness-grace-period) for a runnable scenario: a 2-pod gang where 1 pod remains running but the group is no longer gang-satisfied. With a 30 second grace period, the scheduler waits before evicting the stale pods.
