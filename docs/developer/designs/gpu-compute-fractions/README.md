<!--
Copyright 2026 NVIDIA CORPORATION
SPDX-License-Identifier: Apache-2.0
-->

# GPU Compute Fractions

*Status: Proposed*

Related: [#2191](https://github.com/kai-scheduler/KAI-Scheduler/issues/2191) (parent), [#2192](https://github.com/kai-scheduler/KAI-Scheduler/issues/2192) (this design), [gpu-fractioning#157](https://github.com/kai-scheduler/gpu-fractioning/issues/157), [gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163).
gpu-fractioning design: [gpu-fractioning#226](https://github.com/kai-scheduler/gpu-fractioning/pull/226).
Prior art: [#2341](https://github.com/kai-scheduler/KAI-Scheduler/issues/2341), [#2368](https://github.com/kai-scheduler/KAI-Scheduler/pull/2368), [gpu-fractioning#147](https://github.com/kai-scheduler/gpu-fractioning/pull/147).

## Motivation

Today a fractional workload in KAI asks for part of a GPU as a `gpu-fraction` or a `gpu-memory` amount, and only GPU memory is enforced. The compute it gets is whatever its sharing mode happens to give it: an equal turn under `time-slicing`, an unbounded share of the SMs under `sm-sharing`. Customers of both NVIDIA Run:ai and KAI report unpredictable performance on memory-only fractions, and a latency-sensitive workload cannot protect itself from a noisy neighbour.

This design lets a fractional workload state how much *compute* it needs on top of its memory fraction, in the vocabulary of Kubernetes resource requests and limits: a `request`, the compute it is always entitled to, and an optional `limit` that lets it burst into idle capacity. It ships as **Alpha** in 0.22.

## Design at a glance

- **Two per-container annotations**, `.gpu-compute.request` and `.gpu-compute.limit`. Under `sm-sharing` the value is whole chunks (the unit MPS partitions in) and both keys are supported. Under `time-slicing` it is a share in whole percents (`0.01` to `0.99`) and only `request` is. See [User API](#user-api).
- **KAI accounts only the `request`.** The sum of requests on a GPU never exceeds its capacity (the chunk count, or 100%), and a GPU runs one sharing mode. Memory-only and compute pods never share a GPU. Burst is never charged. Quota stays memory-only. See [Compute ledger](#compute-ledger).
- **Admission rejects every statically invalid submission**; the compute request and limit are immutable from pod creation. See [Validation](#validation).
- **gpu-fractioning owns enforcement.** It publishes a compute node condition and the chunk count, and maps request and limit to MPS. Its side is designed in [gpu-fractioning#226](https://github.com/kai-scheduler/gpu-fractioning/pull/226). See [gpu-fractioning contract](#gpu-fractioning-contract).
- **No KAI switch.** `NvFractions` mode and the node's compute condition gate the feature. Memory-only pods need no change. See [Compatibility and rollout](#compatibility-and-rollout).

## Goals / Non-Goals

**Goals**

- A user-facing compute `request` and `limit` per fractional workload, modelled on Kubernetes resources.
- Fail-fast rejection at admission of every statically invalid submission, with an actionable error.
- Placement that never over-commits the compute requests of a GPU.
- A named contract with [gpu-fractioning](https://github.com/kai-scheduler/gpu-fractioning) for capability discovery, chunk count and enforcement.
- No change to what memory-only fractional workloads request or get at runtime. Only their placement changes: they never share a GPU with a compute pod.

**Non-Goals**

- GPU-compute queue quota / limit, and heterogeneous resources (both P1). Quota stays memory-only.
- Resizing a running fractional pod in place, for memory or compute.
- Per-GPU placement errors. Fit errors name the node-level cause, not why each GPU on each node was rejected. This matches memory-only fractions today, which also report per node: GPUs within a node are assumed homogeneous (one memory size and one chunk count per node), and per-GPU reasons do not scale to large clusters. It can be added later, for example for nodes with mixed GPUs.
- A compute amount above one device, or unequal amounts across devices. `gpu-fraction-num-devices` covers multi-device with equal amounts (see [Multi-device requests](#multi-device-requests)).
- A `limit` under `time-slicing`: MPS offers no cap on time-slice utilization.
- Fractions of a chunk, compute-based fair share, normalising compute across GPU models, MIG.
- DRA as the implementation track (the API stays portable to it, see [Unit and DRA portability](#unit-and-dra-portability)).
- Per-container compute metrics under `sm-sharing`: MPS does not expose them.
- Admin-enforced memory-to-compute ratios inside KAI (see [Fragmentation and fairness](#fragmentation-and-fairness)).
- Node-level enforcement internals and MPS settings such as `shareable`: they belong to gpu-fractioning ([gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163), designed in [gpu-fractioning#226](https://github.com/kai-scheduler/gpu-fractioning/pull/226)) and appear here only as a contract.

## Glossary

| Term | Meaning |
|---|---|
| **Chunk** | The smallest unit of SM capacity MPS can partition on a GPU (see [SM partitions](https://docs.nvidia.com/deploy/mps/latest/mpsv3-interface.html#sm-partitions) in the MPS docs). The `sm-sharing` API is expressed in chunks. gpu-fractioning publishes the chunk count of each GPU on the node; KAI uses it as the compute capacity. |
| **Share** | A fraction of a GPU's time window in whole percents, `0.01` to `0.99`. The `time-slicing` API. |
| **`request`** | The compute the container is always entitled to: `r` chunks under `sm-sharing`, a share under `time-slicing`. The only amount the scheduler accounts. |
| **`limit`** | `sm-sharing` only. The most compute the container may use, in chunks. |
| **Burst** | Use of idle SMs above `request`: up to `limit`, or without bound when only `request` is set. Never charged, and given back by the runtime when another request needs it. |
| **Memory-only pod** | A fractional pod with no compute keys, in either sharing mode. It holds no compute reservation and shares a GPU only with other memory-only pods. |
| **Compute pod** | A fractional pod with a `.gpu-compute.request`, in either sharing mode. It shares a GPU only with other compute pods. |
| **Compute sharing mode** | `time-slicing` (default) or `sm-sharing` (MPS), set by `.gpu-compute.mode`. Per GPU: pods of different modes never share a GPU. |

## Background: fractions today

In `NvFractions` mode, admission (`pkg/admission/webhook/v1alpha2/nvfractions/`) validates the fraction annotations, with parsing in the `github.com/kai-scheduler/api` module (`utilities/resources`), and rejects any unknown `nvidia.com/container.` suffix. The scheduler keeps a per-GPU-group **memory** ledger in `GpuSharingNodeInfo`, requires the node condition `gpu-fractioning.nvidia.com/Ready`, and keeps the two modes on separate GPUs. The binder writes `.gpu-memory.request` and `.gpus.devices`. gpu-fractioning reads the per-container annotations and enforces the memory limit. There is no compute accounting anywhere in the path.

## User API

### Keys

Two new per-container pod annotations, next to the existing `.gpu-compute.mode`. Memory is requested exactly as today.

| Annotation | `sm-sharing` | `time-slicing` |
|---|---|---|
| `nvidia.com/container.<c>.gpu-compute.request` | Positive integer, in chunks | `0.01` to `0.99`, at most 2 decimal places (1% granularity) |
| `nvidia.com/container.<c>.gpu-compute.limit` | Positive integer, in chunks | **Rejected** |

`<c>` is the name of the container that holds the GPU memory fraction. There is no pod-level shorthand; it can be added later without breaking anything. The value is parsed by mode (`.gpu-compute.mode`, `time-slicing` by default): `request: "1"` is one chunk under `sm-sharing` and is rejected under `time-slicing`. The amount is **per device** (see [Multi-device requests](#multi-device-requests)).

### Valid combinations

`r` and `l` are the `request` and `limit` values, in chunks under `sm-sharing`.

| `request` | `limit` | `sm-sharing` | `time-slicing` |
|---|---|---|---|
| none | none | Valid, memory-only | Valid, memory-only |
| `r` | none | Valid, burst without bound | Valid |
| none | `l` | Rejected (`limit` needs `request`) | Rejected (`limit`) |
| `r` | `l`, `r < l` | Valid, burst up to `l` | Rejected (`limit`) |
| `r` | `l`, `r == l` | Valid, no burst | Rejected (`limit`) |
| `r` | `l`, `r > l` | Rejected (`request` above `limit`) | Rejected (`limit`) |

What each valid row gives:

| Mode | Keys | Floor | Cap | Ledger charge |
|---|---|---|---|---|
| `sm-sharing` | `request: r`, `limit: r` | `r` chunks | `r` chunks | `r` |
| `sm-sharing` | `request: r`, `limit: l`, `r < l` | `r` chunks | `l` chunks | `r` |
| `sm-sharing` | `request: r` | `r` chunks | none | `r` |
| `sm-sharing` | none | none | none, competes for all SMs with other memory-only containers, as today | 0 |
| `time-slicing` | `request: v` | at least a share `v` of the time window under contention (see below) | none | `v` |
| `time-slicing` | none | none, equal turns with other memory-only containers, as today | none | 0 |

`sm-sharing` follows the Kubernetes request/limit model of cpu and memory, in chunks. `limit` alone is rejected, and `request: 0` is not offered: MPS needs at least 1 chunk per partition, so there is no zero floor (Kubernetes would default the request to the limit; here it is always explicit). A container with `request == limit` is non-work-conserving: it gets exactly its chunks regardless of neighbours, for reproducible performance such as latency-sensitive serving or SLA tiers.

`time-slicing` has `request` only, because MPS cannot cap how much of the time window a client uses. The request is a weight: MPS documents that the percentage "controls timeslice length; it does not guarantee a percentage of GPU utilization". Weighted time-slicing is new work in gpu-fractioning; today the driver time-slices contexts with equal weight.

Every container on a `time-slicing` GPU that holds compute pods is weighted, because memory-only pods never share it (see [GPU separation](#gpu-separation)), and the weights sum to at most 100%. Under contention each container therefore gets at least its share of the time window. MPS cannot change a server's weight while clients are attached, so gpu-fractioning sets it at container creation.

A compute request always sits on top of a memory fraction. Memory remains the allocating dimension and the only one counted against quota.

### GPU separation

A GPU holds pods of one sharing mode, and either memory-only pods or compute pods, never both. This applies to both modes.

`request` and `limit` exist only in the MPS API for SM partitions and weighted servers, which memory-only fractions do not use. A request cannot be guaranteed next to a memory-only pod (details in [gpu-fractioning#226](https://github.com/kai-scheduler/gpu-fractioning/pull/226)):

- **`sm-sharing`:** once a GPU has a partition, a client without one cannot start on the same MPS server. On separate servers the two take turns, so the requested chunks are held only part of the time.
- **`time-slicing`:** a memory-only pod's server has no weight and takes a full turn, so a compute pod can get less than its request.

The scheduler enforces the separation (see [Compute ledger](#compute-ledger)). The cost is listed in [Fragmentation and fairness](#fragmentation-and-fairness).

### The `shareable` key

`shareable` is an `sm-sharing` setting of the [MPS v3 interface](https://docs.nvidia.com/deploy/mps/620/mpsv3-interface.html#sm-partitions): whether a container's own SMs may be lent to others while it has no MPS client attached. It is applied in gpu-fractioning, which owns the setting and its default. KAI does not read, write or validate it, and it has no effect on scheduling. See the gpu-fractioning design in [gpu-fractioning#226](https://github.com/kai-scheduler/gpu-fractioning/pull/226), tracked in [gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163).

### Examples

**a) Inference serving, no burst** (`sm-sharing`, 3 chunks):

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: llm-serving
  labels:
    kai.scheduler/queue: team-a
  annotations:
    nvidia.com/container.server.gpu-memory.request: 20Gi
    nvidia.com/container.server.gpu-compute.mode: sm-sharing
    nvidia.com/container.server.gpu-compute.request: "3"
    nvidia.com/container.server.gpu-compute.limit: "3"
spec:
  schedulerName: kai-scheduler
  containers:
    - name: server
      image: vllm/vllm-openai
```

**b) Training with a share** (`time-slicing`, the default mode, with the legacy pod-level memory key):

```yaml
metadata:
  annotations:
    gpu-fraction: "0.25"
    nvidia.com/container.trainer.gpu-compute.request: "0.5"
```

**c) Burst up to a limit** (`sm-sharing`, 2 chunks guaranteed, up to 4). Dropping the `limit` line makes it burst without bound:

```yaml
metadata:
  annotations:
    nvidia.com/container.worker.gpu-memory.request: 8Gi
    nvidia.com/container.worker.gpu-compute.mode: sm-sharing
    nvidia.com/container.worker.gpu-compute.request: "2"
    nvidia.com/container.worker.gpu-compute.limit: "4"
```

A pod with only `gpu-fraction: "0.5"` is memory-only and behaves as today.

**Granularity.** Both modes are exact, so nothing is rounded and nothing is reported back. `sm-sharing` is whole chunks. `time-slicing` shares have 1% granularity, the unit MPS weights servers in (`--timeslice-pct` is an integer from 0 to 100), so `0.3` is 30%.

**Pending, with a reason** (scheduler fit errors, surfaced as events and PodGroup conditions):

- `node n1 does not support GPU compute fractions (sm-sharing)`: the compute condition is missing or not `True`.
- `node n1 has no GPU with 2 free compute chunks`: other GPUs may have the memory, or the compute, but none has both.
- `node n1 has no GPU with 25% free compute`: same cause under `time-slicing`, where the amount is a share in whole percents.
- `node n1 has no GPU for compute fractions: GPUs with enough room are used by memory-only fractions`: see [GPU separation](#gpu-separation). A memory-only pod gets the mirrored reason.
- `node n1 GPUs have 8 compute chunks, requested 10`: the chunk count is node-specific, so admission cannot check it.

### Multi-device requests

`gpu-fraction-num-devices` applies the same memory fraction and the same compute request on each device, and the ledger charges each GPU group:

```yaml
metadata:
  annotations:
    gpu-fraction: "0.8"
    gpu-fraction-num-devices: "2"
    nvidia.com/container.trainer.gpu-compute.mode: sm-sharing
    nvidia.com/container.trainer.gpu-compute.request: "6"
    nvidia.com/container.trainer.gpu-compute.limit: "6"
```

On a node whose GPUs have 8 chunks, this charges `0.8` memory and 6 chunks on each of two GPUs; the other 2 chunks of each stay available to other compute pods. A single container that needs more than one GPU of compute in one amount is rejected.

### Unit and DRA portability

The two modes divide the device differently: `sm-sharing` spatially (chunks), `time-slicing` temporally (a share of each period), so the unit follows the mode. A layer above KAI can translate percentages to chunks from the node's published chunk count. A DRA driver can later advertise the chunk count (or `100` under `time-slicing`, in percents) as a consumable capacity ([KEP-5075](https://kep.k8s.io/5075)). How `limit` is expressed there is left to that design.

## Validation

All static rules are enforced in the admission webhook, so they fail at `kubectl apply` time. Parsing and the rules live in the api module (`ExtractNvFractionsData`, `parseNvFractionsAnnotationKey`, `ValidateGPUFractionRequest`); `pkg/admission/webhook/v1alpha2/nvfractions/validation.go` calls them. The parser resolves the container's `.gpu-compute.mode` first, since it needs the mode to read a value.

| Rule | Rejected when |
|---|---|
| Value | Parsed by mode. `sm-sharing`: not a positive integer. `time-slicing`: does not parse, has more than 2 decimals (1% granularity, the unit MPS weights servers in), or is outside `[0.01, 0.99]`. A share of `1.0` is not a fraction: a whole GPU does not go through gpu-fractioning. |
| Needs memory | A compute key is set and the pod has no memory fraction (`gpu-fraction`, `gpu-memory`, `.gpu-memory.request` or `.gpu-memory.limit`). Defaulting a missing memory fraction to a whole GPU would silently hog the device; it can be added later without invalidating workloads. |
| Limit | `time-slicing` with `limit`; `sm-sharing` with `limit` and no `request`; `request` above `limit`. |
| Container | A compute key names a container other than the pod's fraction container. A pod already may have only one: admission rejects two fraction containers, and a fraction container next to a whole-GPU request. |
| Sharing mode | The cluster is not in `NvFractions` mode. The `gpusharing` plugin accepts `.gpu-compute.mode` today, so rejecting compute keys there is new (it shares `ValidateGPUFractionRequest` with `nvfractions`). |
| Immutable | `.gpu-compute.request` or `.gpu-compute.limit` is added, changed or removed after the pod is created. `.gpu-compute.mode` is not covered: it exists today and stays mutable, like the memory keys. Changing it on a pod that holds compute keys is unsupported. |

**Why immutable from creation, not from binding.** A pending pod can already be in a scheduler snapshot, so a late change would be admitted but not accounted. The runtime also cannot apply a live change: MPS rejects `namespace set` while a client is attached, and [gpu-fractioning#147](https://github.com/kai-scheduler/gpu-fractioning/pull/147) restarts the container instead. Immutability keeps the scheduler accounting a bound pod from the same request fractiond enforced. Memory keys are not immutable today (a separate existing gap, not part of this design). If resizing is added later, KAI admits and re-accounts the change and gpu-fractioning applies it.

Rejections that depend on co-location (guarantees exceeding the device, mixed modes, memory-only next to compute) or on the node's chunk count are not properties of one submission, so admission cannot check them. The scheduler prevents them by construction: mode separation already exists (`IsGpuGroupComputeSharingModeCompatible`), and the ledger keeps memory-only and compute pods apart and never lets requests exceed capacity. A pod that cannot be placed waits with an explicit compute reason. Rejecting a compute pod when no node in the cluster is capable was considered and dropped: capable nodes may join later, and admission would depend on cluster state.

## Capability discovery

Memory fractions and compute fractions need different CUDA and driver versions, and more capabilities are likely. Each is therefore its own node condition, published by gpu-fractioning. KAI only reads them and never parses a version.

| Condition | Meaning | CUDA driver version | NVIDIA driver version |
|---|---|---|---|
| `gpu-fractioning.nvidia.com/Ready` (existing) | Memory fractions are supported, as today | `≥ 13.4` | `≥ r615` |
| compute condition (working name `gpu-fractioning.nvidia.com/ComputeReady`, new) | Compute fractions are supported | `≥ 13.5` | `≥ r620` |

Checks are ANDed within each condition. Compute support implies memory support, so compute `True` with `Ready` false is treated as not capable.

| Pod | Required node conditions | Otherwise |
|---|---|---|
| Memory-only fraction | `Ready=True` | Rejected on the node (unchanged) |
| Compute fraction | `Ready=True` and compute condition `True` | "does not support GPU compute fractions" |

- **A missing compute condition means not capable** (for example an older gpu-fractioning). This fails safe.
- **One condition covers both modes.** A node with MIG-enabled GPUs never reports it `True`.
- **The reason on a false condition** (`GPUDriverVersionUnsupported`, `CUDAVersionUnsupported`, `MIGEnabled`) is for humans; KAI reads only the status.
- **Chunk count.** `sm-sharing` is accounted in chunks, so KAI needs the chunk count per GPU. gpu-fractioning publishes it on the node, once. GPUs within a node are assumed homogeneous (the Alpha does not support mixed counts). A node that supports compute but publishes no chunk count is not eligible for `sm-sharing` compute pods.
- **Recomputed when `mpsd` starts.** A driver upgrade already drains and restarts `mpsd`, so conditions follow driver changes. A node losing compute support becomes ineligible for new compute pods; running pods are unaffected.

What gpu-fractioning has to build is listed in the [Appendix](#appendix-required-from-gpu-fractioning), tracked in [gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163) and designed in [gpu-fractioning#226](https://github.com/kai-scheduler/gpu-fractioning/pull/226). Today it has no CUDA version discovery, and its only threshold (driver major 615) only refines the reason on a condition that is already `False`.

## Design

### End-to-end flow

From `kubectl apply` to a running container, for `request: "2"` in `sm-sharing` on a GPU with 8 chunks:

```mermaid
flowchart TD
  U["kubectl apply<br/>gpu-fraction: 0.5<br/>.gpu-compute.request: 2"] --> A{"Admission<br/>value, needs memory,<br/>request/limit rules, container, sharing mode"}
  A -- invalid --> X["Rejected at apply time"]
  A -- valid --> P["Pod pending"]
  P --> F{"Node filter<br/>Ready=True and<br/>compute condition True?"}
  F -- "no capable node" --> W1["Pending: node does not support<br/>GPU compute fractions"]
  F -- yes --> L{"GPU fit, r = request (2 chunks)<br/>memory fits,<br/>no memory-only pods on the GPU and<br/>8 − allocated − r ≥ 0?"}
  L -- no --> PL{"Pipeline check<br/>8 − allocated + releasing − r ≥ 0?"}
  PL -- no --> W2["Pending: no GPU with<br/>2 free compute chunks, or used<br/>by memory-only pods"]
  PL -- "yes: pipelined, waits for<br/>the releasing pod to go" --> B
  L -- yes --> B["Binder PreBind<br/>.gpu-memory.request, .gpus.devices"]
  B --> K["Bind → kubelet"]
  K --> G{"fractiond at container creation<br/>sm-partition create --chunks=2<br/>MPS accepts?"}
  G -- no --> E["Container creation fails"]
  G -- yes --> OK["Running"]
```

W1 and W2 are retried every session; W2 clears when compute is released on a GPU of that node, or when a GPU is emptied. Under `time-slicing` the same flow applies with percents and a capacity of `100`.

### Parsing and node filter

- **Parsing.** `NvFractionsContainerRequest` and `PodGPUFractionRequest` in the api module gain the request and limit, and `PodInfo.updatePodAdditionalFields` (`pkg/scheduler/api/pod_info/pod_info.go`) carries them into the task's GPU requirement. `time-slicing` shares are parsed as integer percents, never floats (`0.29` is `29`). Only the request is accounted. Bound pods are accounted from the same keys, which cannot drift because they are immutable.
- **Node filter.** `gpusharingnodevalidation` additionally requires the compute condition to be `True` for a pod with a compute key, and the chunk count for an `sm-sharing` pod.

### Compute ledger

`GpuSharingNodeInfo` gains `UsedSharedGPUsCompute`, `AllocatedSharedGPUsCompute` and `ReleasingSharedGPUsCompute`, keyed by GPU group. A group runs one mode, so its unit follows the mode: chunks under `sm-sharing`, percents under `time-slicing`. They mirror the memory ledger through its whole lifecycle, including pipelining and statement rollback.

- **Capacity** is the published chunk count under `sm-sharing`, and `100` (percent) under `time-slicing`.
- **Charge** is the `request`. `limit` is never charged. Memory-only pods are charged zero. Pods that can burst and pods that cannot may share a GPU; all are charged their request.
- **Fit.** `IsTaskFitOnGpuGroup` adds a compute check that mirrors the memory pipeline check: `capacity − allocated + releasing − r ≥ 0`. `EnoughIdleResourcesOnGpu` gets the same term without `releasing`, so a compute pod is never bound immediately onto compute still being released. The failure surfaces as the pending reason `no GPU with N free compute chunks` (see "Pending, with a reason" under User API).
- **Separation.** `IsTaskFitOnGpuGroup` also rejects a GPU group that holds the other kind of pod, next to the existing mode check. This needs no new state: a compute pod always charges at least 1, so a group in use holds compute pods exactly when its `UsedSharedGPUsCompute` is above 0. A GPU can change kind only once all its pods are gone or releasing, when it is treated as any releasing GPU.
- **Pipelining.** Compute a terminating pod is releasing counts as free only for placement; the pending pod is pipelined onto it and bound once the releasing pod is gone.
- **Burst is never allocated.** A workload bursting above its request holds no ledger entry for the excess. Giving the burst back when a new request lands is the runtime's job. This is unrelated to KAI's reclaim action.
- **Topology pre-filter** (`AvailableSharedGPUFractions`) stays memory-based for the Alpha. It ignores compute and [GPU separation](#gpu-separation), so it can over-estimate free capacity in a domain for both kinds of pod: a wasted simulation, never a wrong placement.

**Quota and fair share are unchanged.** A fractional pod is charged its memory portion whatever its compute request. GPU ordering and victim selection are unchanged. Compute-aware packing is future work ([#1373](https://github.com/kai-scheduler/KAI-Scheduler/issues/1373)).

### BindRequest, binder and metrics

The BindRequest is unchanged. The binder translates memory (portion vs. bytes) because the two sides speak different units; for compute they speak the same unit, so `request` and `limit` are passed as the user wrote them. The binder writes nothing for compute. The new annotation constants and validation land first in the api module; after a tag, `go.mod` is bumped here.

The per-GPU compute allocation gauge (`gpu_compute_allocated_portion`) is owned by gpu-fractioning, as the component that enforces the amount. The scheduler exposes none, as it has none for memory.

## gpu-fractioning contract

KAI decides how much compute each container gets. gpu-fractioning decides how. gpu-fractioning never learns the scheduler's ledger. This section states only what the two sides rely on; the gpu-fractioning design is in [gpu-fractioning#226](https://github.com/kai-scheduler/gpu-fractioning/pull/226), tracked in [gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163).

### KAI ⇄ gpu-fractioning API

Every value travels on the pod or the node: no new types, no runtime calls between components.

| # | Direction | What | Where | Written by |
|---|---|---|---|---|
| 0 | gpu-fractioning → KAI | Memory and compute support | node conditions `gpu-fractioning.nvidia.com/Ready` (existing) and the compute condition (new) | operator, from `mpsd` |
| 0b | gpu-fractioning → KAI | Chunks per GPU | node | gpu-fractioning |
| 1 | user → KAI and gpu-fractioning | Request, limit | `nvidia.com/container.<c>.gpu-compute.request` / `.limit` | user |

- **Request (1)** is read by KAI for accounting and by fractiond for enforcement; immutability means both see the same value.
- **`shareable`** is not part of this contract (see [The `shareable` key](#the-shareable-key)). KAI admission rejects unknown `nvidia.com/container.` suffixes, so a pod annotation for it needs a different prefix.
- **Fail closed.** If MPS cannot honour a request, fractiond fails the container's creation; it never runs with a weaker guarantee.

**Guarantees, per row:**

| Row | Must guarantee | MPS mapping |
|---|---|---|
| `sm-sharing`, `request == limit` | The container always has its chunks and never uses more. | `--chunks=request`, `--max-chunks=0` |
| `sm-sharing`, `request < limit` | At least its chunks, and idle SMs up to `limit`. Giving back the burst never needs the container's cooperation. | `--chunks=request`, `--max-chunks=limit` |
| `sm-sharing`, `request` alone | As above, without an upper bound. | `--chunks=request`, `--max-chunks=unlimited` |
| `time-slicing`, `request` | At least its share of each time period under contention (weighted time-slicing). Idle time is redistributed. | A dedicated MPS server per container with `server set --timeslice-pct` (integer percent) |

`--max-chunks` is the total chunks the partition may use, not the extra beyond `--chunks` ([MPS v3 interface](https://docs.nvidia.com/deploy/mps/620/mpsv3-interface.html)). The mapping is a starting point; [gpu-fractioning#226](https://github.com/kai-scheduler/gpu-fractioning/pull/226) owns the exact commands.

**Across all rows:**

- **Graceful reclaim.** When a burst is given back, SMs are drained and the in-flight operation completes first. MPS provides this in the driver release compute fractions require (r620).
- **Advertise honestly.** The compute condition is `True` only when every guarantee holds on the node.
- **Honour what KAI admits.** KAI places requests on a GPU only if they sum to at most the capacity, and never next to a memory-only pod. Under `sm-sharing` that is whole chunks. Under `time-slicing` that is whole percents summing to at most 100, which `--timeslice-pct` takes directly.

**Owner.** gpu-fractioning ([#157](https://github.com/kai-scheduler/gpu-fractioning/issues/157), [#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163)). Named owner: **TBD**.

## Observability

| What | Where |
|---|---|
| Compute requested and accounted | The request annotation on the pod |
| Why a pod is pending | Compute-specific fit reasons in events and PodGroup conditions |
| Which nodes are capable, chunks per GPU | The compute node condition, and the chunk count on the node |
| Compute allocated per GPU | `gpu_compute_allocated_portion`, exposed by gpu-fractioning |
| Device-level SM utilisation | gpu-fractioning metricsd (`gpu_fractioning_gpu_sm_utilization_percent`) |

Per-container compute usage is not observable under `sm-sharing`: MPS provides no per-client counters.

## Fragmentation and fairness

Any memory:compute ratio is valid, and the application owner is responsible for using what was requested. Three consequences are accepted for the Alpha and documented: **stranded capacity** (a GPU can run out of compute while memory is free, or the reverse), **separate GPUs** (one small memory-only pod keeps compute pods off the rest of its GPU, and the reverse) and **quota escape** (quota counts memory only, so a queue can take compute beyond its memory-based share). Admins who need a policy can enforce one today with native Kubernetes admission policy (a `ValidatingAdmissionPolicy` over the `.gpu-compute.*` annotations); no KAI code is involved. The structural fix is P1: a `gpu-compute` queue resource, along the lines of [`accounted-resource-api.md`](../accounted-resource-api.md).

## Compatibility and rollout

There is no KAI switch, as with fractions today. Alpha is marked in the docs only. Compute keys take effect when the scheduler runs in `NvFractions` mode (in any other mode admission rejects them), and compute pods run only on nodes whose compute condition is `True`.

- **Memory-only pods** keep the same quota and runtime behaviour. Their placement changes only where compute pods run: the two never share a GPU (see [GPU separation](#gpu-separation)), so each kind can wait for GPUs the other is using.
- **Existing workloads need no update** when compute fractions are enabled. A running memory-only pod keeps the compute it gets today, because a compute pod never lands on its GPU.
- **Nodes without compute support** (older CUDA or driver, older gpu-fractioning, MIG) only offer memory fractions, as today.
- **New KAI, old gpu-fractioning:** no compute condition, so compute pods stay pending with an explicit reason. A compute request is never accepted and then left unenforced.
- **Old KAI, new gpu-fractioning:** admission rejects unknown `nvidia.com/container.` suffixes, so compute keys fail at submission.
- **Downgrade.** Compute pods are supported from v0.22. Downgrading below it with compute pods running is unsupported: an older scheduler's `ExtractNvFractionsData` fails on the unknown suffixes and drops the pod's GPU requirement.
- **Upgrade order:** scheduler before admission, since admission accepts compute keys as soon as it runs the new release.
- **node-scale-adjuster** is unchanged. A new node becomes eligible once its compute condition is `True`.

## Alternatives considered

| Alternative | Why not |
|---|---|
| Two policies, `min-guaranteed` and `fixed` (earlier draft) | A new vocabulary for what Kubernetes expresses with `request` / `limit`. The MPS partition API (`chunks`, `max-chunks`) maps onto request/limit directly. |
| A `limit` under `time-slicing` | MPS cannot cap time-slice utilization. Accepting and ignoring it would hide intent. |
| One percentage unit for both modes (earlier draft) | `sm-sharing` would need rounding to chunks anyway, and the same percentage would apply differently on GPUs with different chunk counts. A layer above KAI can translate percentages to chunks. |
| KAI rounds a percentage to chunks and writes a `.gpu-compute.granted` share (earlier draft) | Put hardware granularity in the scheduler and broke on mixed GPU models. Superseded by requesting chunks directly. |
| Charging `limit` in the ledger | Burst is opportunistic and reclaimable; charging it would strand capacity. |
| Charging quota `max(memory, compute)`, or charging memory-only pods compute | Changes quota semantics, and how many memory-only pods fit, for an Alpha. Compute quota is planned as its own resource. |
| A KAI Alpha switch (feature gate or Helm field) | `NvFractions` mode and the compute condition already gate the feature, and a second switch would have to stay aligned with gpu-fractioning. |
| KAI compares CUDA/driver versions against thresholds | Puts gpu-fractioning's support matrix in the scheduler. |
| A single tiered `Ready` condition (`none` / `memory` / `full`) | Ambiguous as capabilities grow. Separate conditions evolve independently. |
| Sub-percent `time-slicing` shares (3 decimals, earlier draft) | `--timeslice-pct` is an integer percent, so finer shares would be rounded by gpu-fractioning. KAI would account a value that is not the one enforced, and rounded shares could push a GPU over 100% at container creation. 1% also matches the granularity of existing fractions. |
| Letting memory-only and compute pods share a GPU, with memory-only pods on the leftover compute (earlier draft) | They use different MPS APIs, and a request cannot be guaranteed next to a memory-only pod (see [GPU separation](#gpu-separation)). |
| A compute amount above one device | Splits an amount unevenly across GPUs and breaks the per-GPU ledger. `gpu-fraction-num-devices` covers it. |
| Defaulting `request` to `limit` when only `limit` is set (Kubernetes behaviour) | Hides an unset floor. Can be relaxed later without invalidating workloads. |

## Test plan

- **Unit (api):** parsing of chunks and integer-percent shares (`0.29` is `29`; `0.295` is rejected), and every request/limit combination.
- **Unit (scheduler):** ledger add/remove/release/rollback in chunks and in shares; fit with no-burst and bursting pods summing to exactly the capacity; memory-only and compute pods kept on separate GPUs, in both modes and both directions, including releasing and pipelined pods; the capability filter and a missing chunk count.
- **Admission and action tests:** compute request and limit immutable after creation; fake nodes (`pkg/scheduler/test_utils/nodes_fake`) with each condition combination and a chunk count.
- **gpu-fractioning:** each CUDA × driver combination for both conditions; the mapping of each row to an MPS partition or timeslice.
- **E2E:** three node states simulated (`Ready=False`; `Ready=True` without the compute condition; both `True`) with a chunk count, stamped as `stampNvFractionsNodes` does today, covering placement, rejection and pending reasons. Enforcement is covered by gpu-fractioning's own tests on real GPUs.

## Appendix: required from gpu-fractioning

What gpu-fractioning delivers for the compute API to work. Tracked in [gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163) and designed in [gpu-fractioning#226](https://github.com/kai-scheduler/gpu-fractioning/pull/226).

| # | Deliverable | KAI depends on it for |
|---|---|---|
| 1 | **Compute condition** (working name `gpu-fractioning.nvidia.com/ComputeReady`, after the existing `Ready` condition): `True` only when the CUDA and driver minimums in [Capability discovery](#capability-discovery) are met, no GPU is in MIG mode, and the node's MPS supports SM partitions and timeslice servers. Otherwise `False` with a reason. | The scheduler node filter. A missing condition means not capable. |
| 2 | **Chunk count per GPU**, published on the node and refreshed with the compute condition. The mechanism (label, annotation or status) is gpu-fractioning's to choose. GPUs within a node are homogeneous. | The `sm-sharing` ledger capacity. A node without it is not eligible for `sm-sharing` compute pods. |
| 3 | **Enforce the keys** at container creation, from `.gpu-compute.mode`, `.request` and `.limit`, meeting every guarantee in the [guarantees table](#kai--gpu-fractioning-api):<br>• `sm-sharing`: an MPS SM partition.<br>• `time-slicing`: one MPS server per container with a timeslice share. This needs weighted time-slicing, which is new (today the driver weights contexts equally).<br>• Burst is given back gracefully (driver r620). | Every request / limit combination KAI admits. |
| 4 | **Fail closed.** A request that cannot be honoured fails the container's creation. | The ledger assumes an admitted pod either gets its request or does not run. |
| 5 | **Gauge `gpu_compute_allocated_portion`**, one series per shared GPU. Name and labels are gpu-fractioning's to define. | Observability only. |

**What KAI guarantees in return:** admission rejects invalid forms, so fractiond only sees combinations from the [valid combinations](#valid-combinations) table; the compute request and limit are immutable from creation; placement keeps the sum of requests on a GPU within its capacity; memory-only and compute pods never share a GPU; a compute pod lands only on a node with `Ready=True` and the compute condition `True`; and the binder writes `.gpu-memory.request` and `.gpus.devices` as today.
