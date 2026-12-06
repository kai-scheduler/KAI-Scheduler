# GPU Sharing

KAI Scheduler supports fractional GPU scheduling, so that several workloads can share the same GPU device. A user asks for part of a GPU, either as a fraction or as an amount of GPU memory, and the scheduler places the pod on a GPU that has that much room left.

An administrator chooses one GPU sharing mode for the whole cluster, and the mode decides how strictly the limit is kept. Users then request fractional GPUs with pod annotations. A fractional GPU pod must use the KAI scheduler and must belong to a KAI queue.

## Fractions and Memory

A GPU is a single device with a fixed amount of memory. GPU sharing divides that memory between pods, and a pod asks for its part in one of two ways.

- **A fraction.** The pod asks for a share of one GPU, for example `0.5` for half. A fraction is a share of the GPU's memory, so on a GPU with 80 GiB, `0.5` means 40 GiB.
- **An amount of GPU memory.** The pod asks for a fixed amount, for example 4096 MiB. This is useful when the workload knows how much memory it needs, whatever the GPU is.

Both describe the same thing, a part of one GPU's memory. A fraction depends on the size of the GPU it lands on, and a memory amount does not.

A pod can also ask for part of several GPUs at once. The same amount is then taken from each of those GPUs.

The scheduler places the pod on a GPU that still has this much unpromised memory, and it adds the request to its count of what is promised on that GPU. Two pods that each ask for `0.5` can share one GPU. A third cannot join it, because nothing is left to promise. The same count is used for pod group accounting and for node scale adjustment.

## The GPU Sharing Modes

| Mode | What it does | Is the memory limit enforced? |
| --- | --- | --- |
| `Disabled` | Rejects fractional GPU workloads. | Not applicable. |
| `NonMemoryEnforced` | Schedules fractional GPU workloads without runtime memory isolation. This is the default mode. | No. KAI does not enforce the limit, so a container may see and use more GPU memory than it requested. |
| `HamiCore` | Schedules fractional GPU workloads and uses HAMi-core for CUDA memory isolation. | Yes, through HAMi-core. |
| `NvFractions` | Schedules fractional GPU workloads with per-container NvFractions annotations and the gpu-fractioning operator. | Yes, through the NvFractions runtime path, when CDI and NRI are configured. |

The `NonMemoryEnforced` and `HamiCore` modes use the `gpu-fraction` and `gpu-memory` annotations on the pod. NvFractions uses per-container memory annotations, and it still accepts `gpu-fraction` and `gpu-memory` for existing manifests.

KAI Scheduler does not support the NVIDIA device plugin `replicas` setting. Use the modes above instead.

## The Default Mode: NonMemoryEnforced

`NonMemoryEnforced` is the default GPU sharing mode. KAI Scheduler places the pods and counts what is promised on each GPU, but nothing enforces the limit while the pods run.

Each container can access the whole GPU. A container that checks `nvidia-smi` or the CUDA APIs can see and use all of the GPU memory, even if it asked for less. The request is used to place the pod and count what is already promised, and it is not a limit.

This mode suits a GPU shared by workloads that can be trusted to stay within what they asked for. When one workload must not be able to affect another, use `HamiCore` or `NvFractions`, which enforce the limit.

## HamiCore: Enforced Memory Limits

`HamiCore` is the GPU sharing mode for clusters where a pod must not use more GPU memory than it asked for. KAI Scheduler places and counts pods the same way as in the default mode, and a user asks for GPU memory the same way, with `gpu-fraction` or `gpu-memory`. The difference is that the limit is enforced while the pod runs.

The enforcement comes from HAMi-core, a CUDA interception library from the CNCF-incubated HAMi project. HAMi-core sits between the container and the GPU driver and watches the calls the container makes to allocate GPU memory, so each container can allocate only up to its requested amount.

HAMi-core is not part of KAI Scheduler itself. It is installed with a separate component, [kai-resource-isolator](https://github.com/Project-HAMi/KAI-resource-isolator), which puts the library into the pods that request GPU sharing and can also expose per-container memory use as metrics.

This mode suits a GPU shared by workloads from different teams or users, where one workload must not be able to affect another.

## NvFractions: Enforced Limits with Request and Limit

`NvFractions` is the GPU sharing mode that enforces memory limits through NVIDIA's own runtime. Like `HamiCore`, it makes sure a pod cannot use more GPU memory than it is allowed. The enforcement comes from the `gpu-fractioning` operator, which sets up CUDA memory limits at runtime and reports when each GPU node is ready to take NvFractions workloads. KAI Scheduler schedules a fractional workload only after `gpu-fractioning` and the target GPU node report ready.

It also changes how a pod asks. Instead of one fraction or memory amount for the pod, each container has a memory **request** and an optional **limit**, written as Kubernetes memory quantities, like a CPU or memory request and limit:

- The request is the guaranteed amount, and it is the value KAI schedules.
- The limit lets the container use spare GPU memory above its request while that memory is free. The runtime can take back the memory above the request when the GPU becomes contended.
- If only a limit is set, KAI uses the limit as the request.

A container with a request lower than its limit is called a dynamic fraction. It suits workloads that have a known baseline and occasional bursts of GPU memory use.

![Fixed and elastic GPU-memory allocations](../../gpu-sharing/nv-fraction/dynamic-fraction.png)

This mode suits clusters that want enforced limits and the ability to burst above a guaranteed amount.

## Compute Modes

GPU memory and GPU compute are chosen independently. In NvFractions, the compute mode decides how workloads in the same fractional GPU group share the compute of the GPU.

| Compute mode | How workloads run | Best fit |
| --- | --- | --- |
| `time-slicing` | Workloads take turns using the whole GPU compute. Unused time is available to other workloads. This is the default. | Bursty development, notebooks, and throughput-oriented or latency-tolerant inference. |
| `sm-sharing` | Workloads run concurrently and share the streaming multiprocessors (SMs) of the GPU. This requires MPS. | Steady or latency-sensitive inference, and coordinated multi-GPU or multi-pod workloads. |

Two pods that need different compute modes cannot share the same device. KAI therefore keeps workloads with different compute modes in separate fractional GPU groups. A pod that requests `sm-sharing` is not placed with a `time-slicing` pod, and the reverse is also true.

Choose `time-slicing` for workloads that can tolerate an occasional delay and do not use the GPU continuously. It has no MPS dependency and is the safest default for interactive development and batch work. Choose `sm-sharing` when concurrent GPU progress matters more than burst throughput. For example, it can give steadier latency for online inference, and it avoids one participant pausing while the other participants in a distributed job wait.

![Time-slicing and SM-sharing](../../gpu-sharing/nv-fraction/compute-mode.png)

## MPS

The NVIDIA Multi-Process Service (MPS) is an alternative, binary-compatible implementation of the CUDA API. It is designed to let cooperative multi-process CUDA applications, typically MPI jobs, use the Hyper-Q capabilities of recent NVIDIA GPUs. See the [NVIDIA MPS documentation](https://docs.nvidia.com/deploy/mps/index.html).

In KAI Scheduler, MPS is what the `sm-sharing` compute mode of NvFractions relies on. With `sm-sharing`, workloads on the same GPU run concurrently and share its streaming multiprocessors, and this needs an MPS server running on the GPU host. See [Compute Modes](#compute-modes).

## Reservation Pods

For fractional GPU workloads, KAI creates a reservation pod for each GPU that fractional pods share, in the `kai-resource-reservation` namespace. The reservation pod has a normal `nvidia.com/gpu` request for one full GPU, so Kubernetes does not hand that GPU to another workload. The reservation pod also tells KAI which GPU on the node it received, so that KAI can give that GPU to the fractional pods. All fractional pods on the same GPU use the same reservation pod.

## GPU Sharing and Autoscaling

A cluster autoscaler adds nodes when it finds pods that cannot be placed because the cluster lacks resources. It decides from the resource requests in the pod specification. A fractional GPU request is written in an annotation, not in the specification, so the autoscaler cannot see it.

To solve this, KAI Scheduler has a component called the node scale adjuster. When a pod that uses GPU sharing cannot be scheduled, the node scale adjuster starts a temporary utility pod that requests full GPUs and mimics the constraints of the original pod. The utility pod makes the autoscaler add a suitable node.

The node scale adjuster adds up the fractions requested by all unschedulable pods to decide how many utility pods to start. For example, two pods that each request 0.5 GPU lead to one utility pod that requests a full GPU. When pods request GPU memory instead of a fraction, the size of the new node is not known in advance, so the node scale adjuster assumes 0.1 GPU per pod. This means one utility pod for every 10 pods that request GPU memory.

### Karpenter

KAI Scheduler can run on clusters that use Karpenter to add and remove nodes. KAI marks its reservation pods with the `karpenter.sh/do-not-disrupt` annotation, which in most cases stops Karpenter from removing a node that hosts them. KAI Scheduler still chooses the node for every pod. Karpenter does not choose nodes for KAI pods and does not bind reservation pods.

## Where to Go Next

- [Set Up GPU Sharing](../../administer/set-up-gpu-sharing.md): how an administrator chooses and enables a mode.
- [Set Up NvFractions](../../administer/set-up-nvfractions.md), [Set Up HAMi-Core](../../administer/set-up-hami-core.md) and [Set Up MPS](../../administer/set-up-mps.md): the setup for each mode.
- [Set Up GPU Sharing Autoscaling](../../administer/set-up-gpu-sharing-autoscaling.md): how to turn on autoscaling for fractional GPU pods.
- [Share GPUs](../../user/share-gpus.md): how a user requests a fraction or an amount of GPU memory.
- [Troubleshoot GPU Sharing](../../troubleshooting/troubleshoot-gpu-sharing.md): what to check when a fractional pod is rejected or stays pending.
