# Dynamic Resource Allocation (DRA)

Dynamic Resource Allocation (DRA) is the Kubernetes way of managing GPUs and other accelerator devices. A pod does not ask for a number of devices in its resource limits. Instead, it refers to a **ResourceClaim**, which is a request for devices of a certain kind. The devices that each node offers are described by **ResourceSlices**, and a **DeviceClass** names a kind of device. A driver for the hardware, supplied by the hardware vendor, publishes the ResourceSlices and prepares the devices for the pod.

KAI Scheduler supports DRA for vendor-specific hardware, such as GPUs from NVIDIA or AMD. The NVIDIA DRA driver, for example, supports NVIDIA Multi-Node NVLink on GB200 GPUs through a ComputeDomain resource, which lets you define resource templates and refer to them from your workloads.

## How KAI Scheduler Supports DRA

The [Binder](../../developer/binder.md) handles the ResourceClaims. When the scheduler decides where a pod should run, it checks the ResourceSlices of the node to see whether the devices are available. It then creates a `BindRequest`, which is the message the scheduler sends to the binder. A BindRequest holds:

- The pod to be scheduled.
- The selected node.
- Information about the resource allocations, including GPU resources.
- The DRA binding information.
- Retry settings.

The binder uses this information to bind the pod.

GPUs requested through DRA are counted in the same GPU accounting that KAI Scheduler uses for quota, fair share, and preemption.

## DRA-Backed Extended Resources

Many existing workloads ask for GPUs in the classic way, with a resource limit such as `nvidia.com/gpu: 2`. This form relies on the device plugin, which publishes the resource in the allocatable resources of each node. A node that is managed only by a DRA driver has no `nvidia.com/gpu` entry, so these workloads cannot run on it.

Kubernetes solves this with DRA-backed extended resources. A DeviceClass can be given an extended resource name, and a pod that asks for that name is routed through DRA, while the pod specification stays unchanged. KAI Scheduler supports this, so a workload that uses the classic form can be scheduled onto a DRA-managed node without changes. A DeviceClass can be reached by either of two names:

- **The implicit name.** Every DeviceClass can be reached as `deviceclass.resource.kubernetes.io/<class-name>`. No configuration is needed.
- **The explicit name.** An administrator sets `extendedResourceName` on the DeviceClass, so that pods can keep using a familiar name such as `nvidia.com/gpu`. This is the main way to move existing workloads to DRA.

```yaml
apiVersion: resource.k8s.io/v1
kind: DeviceClass
metadata:
  name: nvidia-gpu
spec:
  extendedResourceName: nvidia.com/gpu
```

With this DeviceClass, a container can ask for a GPU in the usual way, and the scheduler allocates it through DRA:

```yaml
containers:
- name: trainer
  resources:
    limits:
      nvidia.com/gpu: "1"
```

### Mixed Clusters

The scheduler decides per node. If a resource is in the allocatable resources of a node, the device plugin path is used. If it is not, the DRA path is used. A cluster can therefore have device plugin nodes and DRA nodes at the same time, for example while nodes are moved to DRA one by one, and a pod can run on either kind of node without any change.

If two DeviceClasses set the same explicit name, the newer one is used and the older one is silently ignored. Avoid this configuration.

## Limits

DRA-backed extended resources have these limits:

- There is no quota or fair share accounting for DRA-backed extended resources other than GPUs.
- Fractional GPU requests, which means GPU sharing, are not supported on DRA-backed extended resources. A GPU sharing pod is rejected on a DRA node.
- MIG devices are not supported through DRA-backed extended resources.

> [!NOTE]
> TBD. These limits come from the DRA-backed extended resources design document, which is marked as a draft. They need to be confirmed with engineering.

## Where to Go Next

- [Set Up Dynamic Resource Allocation (DRA)](../../administer/set-up-dynamic-resource-allocation.md): how an administrator enables DRA.
- [Use Dynamic Resource Allocation (DRA)](../../user/use-dynamic-resource-allocation.md): how a user requests a DRA device for a workload.
- [GPU Sharing](gpu-sharing.md): the other way to share GPUs, which does not work on DRA-backed extended resources.
