# Quick Start Setup

## Scheduling queues
A workload must belong to a queue to be scheduled. KAI Scheduler creates the default queues `default-parent-queue` and `default-queue` when you install it, so no queue setup is needed for this quick start. The example pods in this page use `default-queue`.

To learn what queues are, see [Queues and Hierarchy](../../overview/concepts/queues-and-hierarchy.md). To create your own queues, see [Configure Queues, Quota, and Limits](../../administer/configure-queues-quota-and-limits.md). To send your own workloads to a queue, see [Submit a Workload](../../user/submit-a-workload.md).

### Submitting Example Pods
Run the commands in this section from the folder that contains this file. The following commands use a dedicated namespace named `kai-quickstart`. Create it first:
```
kubectl create namespace kai-quickstart
```

#### CPU-Only Pods
To submit a very simple pod that requests CPU and memory resources, use the following command:
```
kubectl apply -n kai-quickstart -f pods/cpu-only-pod.yaml
```

To check that KAI Scheduler scheduled the pod, run:
```
kubectl get pod cpu-only-pod -n kai-quickstart
```
The pod is scheduled when its status is `Running`.

#### GPU Pods
Before you run the below, make sure the [NVIDIA GPU-Operator](https://github.com/NVIDIA/gpu-operator) is installed in the cluster.

To submit a pod that requests a GPU resource, use the following command:
```
kubectl apply -n kai-quickstart -f pods/gpu-pod.yaml
```

When the pod is `Running`, read its output to confirm that it can see the GPU:
```
kubectl logs gpu-pod -n kai-quickstart
```
The output is the result of `nvidia-smi`, which lists the GPU assigned to the pod.

#### Fractional GPU Pods

KAI Scheduler can also schedule pods that request part of a GPU. Cluster administrators choose the GPU-sharing mode during installation:

* `NonMemoryEnforced` schedules fractional GPU workloads without runtime memory isolation.
* `HamiCore` is based on the [HAMI project](https://github.com/project-hami/hami) for memory isolation.
* `NvFractions` uses gpu-fractioning and CUDA memory limit enforcement.
* `Disabled` rejects fractional GPU workloads.

For installation, configuration, and examples, see [GPU Sharing](../../gpu-sharing/README.md).

### Cleaning Up
To delete the example pods, delete the namespace:
```
kubectl delete namespace kai-quickstart
```
