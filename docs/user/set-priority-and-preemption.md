# Set Priority and Preemption

Choose a priority for a workload, delay evictions, and turn on semi-preemptible workloads. To learn how priority and preemption work, see [Priority and Preemption](../overview/concepts/priority-and-preemption.md).

## Set the Priority

Some workloads have a predefined priorities. But, workload can have a custom priority using one of the following ways:
1. By setting `priorityClassName` label on the workload instance with the name of the desired priority class.
2. By setting `priorityClassName` label on the workload's pods with the name of the desired priority class.
3. By setting `pod.Spec.PriorityClassName` on the workload's pods with the name of the desired priority class.

## Priority Example

To limit queue resources, use the following command:
```
kubectl apply -f example/limited-queue.yaml
```
It will create a `test` queue that has a limit of 1 GPU.

To submit a pod with `train` priority (with a value of 50), use the following command:
```
kubectl apply -f example/train-priority-pod.yaml
```

After `train-pod` is running, submit a pod with `build` priority (with a value of 100), use the following command:
```
kubectl apply -f example/build-priority-pod.yaml
```
Since both pods request 1 GPU, which is the limit of the `test` queue, only one of the pods will be able to run. 
The scheduler will preempt lower priority `train-pod` and schedule higher priority `build-pod` instead.

## Delay Evictions with Preemption Delay

Set the delay with an annotation on the workload's pods (or on the workload object itself):

```yaml
metadata:
  annotations:
    kai.scheduler/preemption-delay: "5m"
```

The value is a Go duration (`"30s"`, `"5m"`, `"1h"`). Invalid values, including unit-less numbers, are ignored with a warning. Workloads without the annotation behave exactly as before.

Workloads that create PodGroups directly can set the equivalent spec field:

```yaml
apiVersion: scheduling.run.ai/v2alpha2
kind: PodGroup
spec:
  preemptionDelay: 5m
```

### See Why a Workload Is Waiting

While a workload is within its delay window, its PodGroup status explains it:

```
$ kubectl get podgroup <name> -o jsonpath='{.status.schedulingConditions[*].message}'
Workload is within its preemption delay window (5m0s) and may not trigger evictions before 2026-07-12T10:33:43Z. ...
```

### Preemption Delay Example

See [examples/preemption-delay](../../examples/preemption-delay) for a runnable scenario: a queue at capacity, a running low-priority workload, and a higher-priority pod with a 2-minute delay that waits out its window before preempting.

## Set Up Semi-Preemptible Workloads

Set the `preemptibility` field on the PodGroup, or the `kai.scheduler/preemptibility` label on the workload (the PodGrouper propagates it to the PodGroup).

**Elastic single group** (3 core pods, bursts beyond) — see [`semi-preemptible/podgroup-elastic.yaml`](../../examples/semi-preemptible/podgroup-elastic.yaml):
```yaml
apiVersion: scheduling.run.ai/v2alpha2
kind: PodGroup
spec:
  preemptibility: "semi-preemptible"
  minMember: 3            # 3 core (non-preemptible) pods; pods above 3 are elastic
```

**On a workload (label)**:
```yaml
metadata:
  labels:
    kai.scheduler/preemptibility: "semi-preemptible"
```

**Hand-authored multi-subgroup tree** (2 of 4 replica subgroups core, the rest elastic) — see [`semi-preemptible/podgroup-subgroups.yaml`](../../examples/semi-preemptible/podgroup-subgroups.yaml):
```yaml
spec:
  preemptibility: "semi-preemptible"
  minSubGroup: 2          # 2 of 4 replica subgroups are core; the rest are elastic
  subGroups:
    - name: replica-0     # core
      minMember: 2
    - name: replica-1     # core
      minMember: 2
    - name: replica-2     # elastic — evicted as a whole subgroup
      minMember: 2
    - name: replica-3     # elastic — evicted as a whole subgroup
      minMember: 2
```

The supported cases are a flat PodGroup whose pod count exceeds its `minMember`, elastic workloads (`minReplicas < replicas`), and hand-authored `minSubGroup` trees. Increasing `minMember` or `minSubGroup` on a running semi-preemptible PodGroup is rejected by the admission webhook (it would reclassify running elastic pods/subgroups as core); decreasing is allowed.

## Protect a Running Workload for a Minimum Time

The minimum runtime is set by the cluster administrator. See [Configure Minimum Runtime](../administer/configure-minimum-runtime.md).

## Stale Grace Period

TBD: where this page goes is open. For now, see [Stale Grace Period](run-batch-workloads.md#set-the-stale-grace-period).
