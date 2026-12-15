<!--
Copyright 2026 NVIDIA CORPORATION
SPDX-License-Identifier: Apache-2.0
-->

# GPU Compute Fractions

*Status: Proposed*

Related: [#2191](https://github.com/kai-scheduler/KAI-Scheduler/issues/2191) (parent), [#2192](https://github.com/kai-scheduler/KAI-Scheduler/issues/2192) (this design), [gpu-fractioning#157](https://github.com/kai-scheduler/gpu-fractioning/issues/157), [gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163).
Prior art: [#2341](https://github.com/kai-scheduler/KAI-Scheduler/issues/2341), [#2368](https://github.com/kai-scheduler/KAI-Scheduler/pull/2368), [gpu-fractioning#147](https://github.com/kai-scheduler/gpu-fractioning/pull/147).

## Motivation

Today a fractional workload in KAI asks for part of a GPU as a `gpu-fraction` or a `gpu-memory` amount, and only GPU memory is enforced. The compute it gets is whatever its sharing mode happens to give it: an equal turn under `time-slicing`, an unbounded share of the SMs under `sm-sharing`. Customers of both NVIDIA Run:ai and KAI report unpredictable performance on memory-only fractions, and a latency-sensitive workload cannot protect itself from a noisy neighbour.

This design lets a fractional workload state how much *compute* it needs on top of its memory fraction, in the vocabulary of Kubernetes extended resources: a `request`, the compute it is always entitled to, and an optional `limit` that lets it burst into idle capacity. It ships as **Alpha** in 0.22.

## Design at a glance

- **Two per-container annotations**, `.gpu-compute.request` and `.gpu-compute.limit`. Under `sm-sharing` the value is whole chunks (the unit MPS partitions in) and both keys are supported. Under `time-slicing` it is a share in `(0, 1)` and only `request` is. See [User API](#user-api).
- **KAI accounts only the `request`.** The sum of requests on a GPU never exceeds its capacity (the chunk count, or `1`), and a GPU runs one sharing mode. Burst is never charged. Quota stays memory-only. See [Compute ledger](#compute-ledger).
- **Admission rejects every statically invalid submission**; compute keys are immutable from pod creation. See [Validation](#validation).
- **gpu-fractioning owns enforcement and rounding.** It publishes a compute node condition and the chunk count, and maps request and limit to MPS. See [gpu-fractioning contract](#gpu-fractioning-contract).
- **No KAI switch.** `NvFractions` mode and the node's compute condition gate the feature. Memory-only pods are unchanged. See [Compatibility and rollout](#compatibility-and-rollout).

## Goals / Non-Goals

**Goals**

- A user-facing compute `request` and `limit` per fractional workload, modelled on Kubernetes resources.
- Fail-fast rejection at admission of every statically invalid submission, with an actionable error.
- Placement that never over-commits the compute requests of a GPU.
- A named contract with [gpu-fractioning](https://github.com/kai-scheduler/gpu-fractioning) for capability discovery, chunk count and enforcement.
- No behaviour change for existing memory-only fractional workloads.

**Non-Goals**

- GPU-compute queue quota / limit, and heterogeneous resources (both P1). Quota stays memory-only.
- Resizing a running fractional pod in place, for memory or compute.
- A compute amount above one device, or unequal amounts across devices. `gpu-fraction-num-devices` covers multi-device with equal amounts (see [Multi-device requests](#multi-device-requests)).
- A `limit` under `time-slicing`: MPS offers no cap on time-slice utilization.
- Fractions of a chunk, compute-based fair share, normalising compute across GPU models, MIG.
- DRA as the implementation track (the API stays portable to it, see [Unit and DRA portability](#unit-and-dra-portability)).
- Per-container compute metrics under `sm-sharing`: MPS does not expose them.
- Admin-enforced memory-to-compute ratios inside KAI (see [Fragmentation and fairness](#fragmentation-and-fairness)).
- Node-level enforcement internals: they belong to gpu-fractioning and are specified here only as a contract.

## Glossary

| Term | Meaning |
|---|---|
| **Chunk** | The smallest unit of SM capacity MPS can partition on a GPU. The `sm-sharing` API is expressed in chunks. gpu-fractioning publishes the chunk count of each GPU on the node; KAI uses it as the compute capacity. |
| **Share** | A fraction of a GPU's time window, `0 < v < 1`. The `time-slicing` API. |
| **`request`** | The compute the container is always entitled to: `r` chunks under `sm-sharing`, a share under `time-slicing`. The only amount the scheduler accounts. |
| **`limit`** | `sm-sharing` only. The most compute the container may use, in chunks. |
| **Burst** | Use of idle SMs above `request`: up to `limit`, or without bound when only `request` is set. Never charged, and given back by the runtime when another request needs it. |
| **`shareable`** | `sm-sharing` only. An MPS partition setting that lets it lend idle SMs. Derived by the binder, not a user key. |
| **Memory-only** | A fractional pod with no compute keys. It holds no compute reservation and runs on what the requests leave. |
| **Applied share** | `time-slicing` only. The share gpu-fractioning configured after rounding, written on the pod. |
| **Compute sharing mode** | `time-slicing` (default) or `sm-sharing` (MPS), set by `.gpu-compute.mode`. Per GPU: pods of different modes never share a GPU. |

## Background: fractions today

In `NvFractions` mode, admission (`pkg/admission/webhook/v1alpha2/nvfractions/`) validates the fraction annotations, with parsing in the `github.com/kai-scheduler/api` module (`utilities/resources`), and rejects any unknown `nvidia.com/container.` suffix. The scheduler keeps a per-GPU-group **memory** ledger in `GpuSharingNodeInfo`, requires the node condition `gpu-fractioning.nvidia.com/Ready`, and keeps the two modes on separate GPUs. The binder writes `.gpu-memory.request` and `.gpus.devices`. gpu-fractioning reads the per-container annotations and enforces the memory limit. There is no compute accounting anywhere in the path.

## User API

### Keys

Two new per-container pod annotations, next to the existing `.gpu-compute.mode`. Memory is requested exactly as today.

| Annotation | `sm-sharing` | `time-slicing` |
|---|---|---|
| `nvidia.com/container.<c>.gpu-compute.request` | Positive integer, in chunks | Decimal in `(0, 1)`, at most 3 decimal places |
| `nvidia.com/container.<c>.gpu-compute.limit` | Positive integer, in chunks | **Rejected** |

`<c>` is the name of the container that holds the GPU memory fraction. There is no pod-level shorthand; it can be added later without breaking anything. The value is parsed by mode (`.gpu-compute.mode`, `time-slicing` by default): `request: "1"` is one chunk under `sm-sharing` and is rejected under `time-slicing`. The amount is **per device** (see [Multi-device requests](#multi-device-requests)). A third key, `.gpu-compute.shareable`, exists on the pod but belongs to the binder.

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

| Mode | Keys | Floor | Cap | Ledger charge | `shareable` (derived) |
|---|---|---|---|---|---|
| `sm-sharing` | `request: r`, `limit: r` | `r` chunks | `r` chunks | `r` | `false` |
| `sm-sharing` | `request: r`, `limit: l`, `r < l` | `r` chunks | `l` chunks | `r` | `true` |
| `sm-sharing` | `request: r` | `r` chunks | none | `r` | `true` |
| `sm-sharing` | none | none | none, competes for all SMs as today | 0 | not written |
| `time-slicing` | `request: v` | `v` of the time window under contention | none | `v` | not written |
| `time-slicing` | none | none, the driver round-robins about `1/n` each as today | none | 0 | not written |

`sm-sharing` follows the Kubernetes extended-resource rules, in chunks. `limit` alone is rejected: a container without a request has no floor (Kubernetes would default the request to the limit; here it is always explicit). A container with `request == limit` is non-work-conserving: it gets exactly its chunks regardless of neighbours, for reproducible performance such as latency-sensitive serving or SLA tiers.

`time-slicing` has `request` only, because MPS cannot cap how much of the time window a client uses. The request is a weight: MPS documents that the percentage "controls timeslice length; it does not guarantee a percentage of GPU utilization". Weighted time-slicing is new work in gpu-fractioning; today the driver time-slices contexts with equal weight.

A compute request always sits on top of a memory fraction. Memory remains the allocating dimension and the only one counted against quota.

### The `shareable` key

Every `sm-sharing` partition has a `shareable` setting in the [MPS v3 interface](https://docs.nvidia.com/deploy/mps/620/mpsv3-interface.html). It is not a user key: KAI sets it to satisfy the MPS server's requirements, `true` for a container that can burst and `false` when `request == limit`. The binder writes it as `nvidia.com/container.<c>.gpu-compute.shareable` before the container starts. Admission rejects it on a new pod, and the scheduler ignores it.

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

**What the user sees.** `sm-sharing` is exact, so there is nothing to report. For `time-slicing`, gpu-fractioning rounds the share **up** to its step and writes `.gpu-compute.applied` (3 decimals). On a GPU split into 16 steps, `0.3` becomes 5/16 and `applied: "0.313"`. KAI keeps the request as the user wrote it.

**Pending, with a reason** (scheduler fit errors, surfaced as events and PodGroup conditions):

- `node n1 does not support GPU compute fractions (sm-sharing)`: the compute condition is missing or not `True`.
- `node n1 has enough GPU memory but not enough GPU compute (requested 2 chunks, free 1)`.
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

On a node whose GPUs have 8 chunks, this charges `0.8` memory and 6 chunks on each of two GPUs; the other 2 chunks of each stay available. A single container that needs more than one GPU of compute in one amount is rejected.

### Unit and DRA portability

The two modes divide the device differently: `sm-sharing` spatially (chunks), `time-slicing` temporally (a share of each period), so the unit follows the mode. A layer above KAI can translate percentages to chunks from the node's published chunk count. A DRA driver can later advertise the chunk count (or `1` under `time-slicing`) as a consumable capacity ([KEP-5075](https://kep.k8s.io/5075)), which also rounds requests up to a step. How `limit` is expressed there is left to that design.

## Validation

All static rules are enforced in the admission webhook, so they fail at `kubectl apply` time. Parsing and the rules live in the api module (`ExtractNvFractionsData`, `parseNvFractionsAnnotationKey`, `ValidateGPUFractionRequest`); `pkg/admission/webhook/v1alpha2/nvfractions/validation.go` calls them. The parser resolves the container's `.gpu-compute.mode` first, since it needs the mode to read a value.

| Rule | Rejected when |
|---|---|
| Value | Parsed by mode. `sm-sharing`: not a positive integer. `time-slicing`: does not parse, has more than 3 decimals, or is outside `(0, 1)`. A share of `1.0` is not a fraction: a whole GPU does not go through gpu-fractioning. |
| Needs memory | A compute key is set and the pod has no memory fraction (`gpu-fraction`, `gpu-memory`, `.gpu-memory.request` or `.gpu-memory.limit`). Defaulting a missing memory fraction to a whole GPU would silently hog the device; it can be added later without invalidating workloads. |
| Limit | `time-slicing` with `limit`; `sm-sharing` with `limit` and no `request`; `request` above `limit`. |
| Reserved key | `.gpu-compute.shareable` is present when the pod is created. |
| Container | A compute key names a container other than the fraction container. |
| Sharing mode | The cluster is not in `NvFractions` mode. The `gpusharing` plugin accepts `.gpu-compute.mode` today, so rejecting compute keys there is new (it shares `ValidateGPUFractionRequest` with `nvfractions`). |
| Immutable | A compute key is added, changed or removed after the pod is created. |
| Applied and shareable | `.gpu-compute.applied` and `.gpu-compute.shareable` are known keys, not requests: the parser accepts them, the scheduler ignores them, and the Immutable rule exempts them so fractiond and the binder can write them after creation. |

**Why immutable from creation, not from binding.** A pending pod can already be in a scheduler snapshot, so a late change would be admitted but not accounted. The runtime also cannot apply a live change: MPS rejects `namespace set` while a client is attached, and [gpu-fractioning#147](https://github.com/kai-scheduler/gpu-fractioning/pull/147) restarts the container instead. Immutability keeps the scheduler accounting a bound pod from the same request fractiond enforced. Memory keys are not immutable today (a separate existing gap, not part of this design). If resizing is added later, KAI admits and re-accounts the change and gpu-fractioning applies it.

Rejections that depend on co-location (guarantees exceeding the device, mixed modes) or on the node's chunk count are not properties of one submission, so admission cannot check them. The scheduler prevents them by construction: mode separation already exists (`IsGpuGroupComputeSharingModeCompatible`) and the ledger never lets requests exceed capacity. A pod that cannot be placed waits with an explicit compute reason. Rejecting a compute pod when no node in the cluster is capable was considered and dropped: capable nodes may join later, and admission would depend on cluster state.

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

What gpu-fractioning has to build is listed in the [Appendix](#appendix-required-from-gpu-fractioning) and tracked in [gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163). Today it has no CUDA version discovery, and its only threshold (driver major 615) only refines the reason on a condition that is already `False`.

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
  F -- yes --> L{"GPU fit, r = request (2 chunks)<br/>memory fits and<br/>8 − allocated − r ≥ 0?"}
  L -- no --> PL{"Pipeline check<br/>8 − allocated + releasing − r ≥ 0?"}
  PL -- no --> W2["Pending: not enough GPU compute<br/>(requested 2 chunks, free 1)"]
  PL -- "yes: pipelined, waits for<br/>the releasing pod to go" --> B
  L -- yes --> B["Binder PreBind<br/>.gpu-memory.request, .gpus.devices,<br/>.gpu-compute.shareable (derived)"]
  B --> K["Bind → kubelet"]
  K --> G{"fractiond at container creation<br/>sm-partition create --chunks=2<br/>MPS accepts?"}
  G -- no --> E["Container creation fails"]
  G -- yes --> OK["Running"]
```

W1 and W2 are retried every session; W2 clears when compute is released on a GPU of that node. Under `time-slicing` the same flow applies with shares and a capacity of `1`.

### Parsing, node filter and rounding

- **Parsing.** `NvFractionsContainerRequest` and `PodGPUFractionRequest` in the api module gain the request and limit, and `PodInfo.updatePodAdditionalFields` (`pkg/scheduler/api/pod_info/pod_info.go`) carries them into the task's GPU requirement. `time-slicing` shares are parsed as fixed-point integers (units of `1e-3`), never floats, so `0.29` is exactly `290`. Only the request is accounted. Bound pods are accounted from the same keys, which cannot drift because they are immutable.
- **Node filter.** `gpusharingnodevalidation` additionally requires the compute condition to be `True` for a pod with a compute key, and the chunk count for an `sm-sharing` pod.
- **Rounding.** `sm-sharing` needs none. `time-slicing` shares are rounded **up** by gpu-fractioning at container creation, against the device it configures, so a small request never becomes zero. The same request can therefore apply as different shares on different GPU models.

### Compute ledger

`GpuSharingNodeInfo` gains `UsedSharedGPUsCompute`, `AllocatedSharedGPUsCompute` and `ReleasingSharedGPUsCompute`, keyed by GPU group. A group runs one mode, so its unit follows the mode: chunks under `sm-sharing`, share units (`1e-3`) under `time-slicing`. They mirror the memory ledger through its whole lifecycle, including pipelining and statement rollback.

- **Capacity** is the published chunk count under `sm-sharing`, and `1` under `time-slicing`.
- **Charge** is the `request`. `limit` is never charged. Memory-only pods are charged zero. Pods that can burst and pods that cannot may share a GPU; all are charged their request.
- **Fit.** `IsTaskFitOnGpuGroup` adds a compute check that mirrors the memory pipeline check: `capacity − allocated + releasing − r ≥ 0`. `EnoughIdleResourcesOnGpu` gets the same term without `releasing`, so a compute pod is never bound immediately onto compute still being released. The failure message is "enough GPU memory but not enough GPU compute".
- **Pipelining.** Compute a terminating pod is releasing counts as free only for placement; the pending pod is pipelined onto it and bound once the releasing pod is gone.
- **Burst is never allocated.** A workload bursting above its request holds no ledger entry for the excess. Giving the burst back when a new request lands is the runtime's job. This is unrelated to KAI's reclaim action.
- **Topology pre-filter** (`AvailableSharedGPUFractions`) stays memory-based for the Alpha. For compute pods it can over-estimate free capacity in a domain: a wasted simulation, never a wrong placement.

**Quota and fair share are unchanged.** A fractional pod is charged its memory portion whatever its compute request. GPU ordering and victim selection are unchanged. Compute-aware packing is future work ([#1373](https://github.com/kai-scheduler/KAI-Scheduler/issues/1373)).

### BindRequest, binder and metrics

The BindRequest is unchanged. The binder translates memory (portion vs. bytes) because the two sides speak different units; for compute they speak the same unit, so `request` and `limit` are passed as the user wrote them. The binder adds one derived key: for an `sm-sharing` compute container it writes `.gpu-compute.shareable` (`false` when `request == limit`, otherwise `true`). The new annotation constants and validation land first in the api module; after a tag, `go.mod` is bumped here.

The per-GPU compute allocation gauge (`gpu_compute_allocated_portion`) is owned by gpu-fractioning, as the component that enforces the amount. The scheduler exposes none, as it has none for memory.

## gpu-fractioning contract

KAI decides how much compute each container gets. gpu-fractioning decides how, including rounding. KAI never learns the runtime's rounding granularity, and gpu-fractioning never learns the scheduler's ledger. The one new input to KAI is the chunk count.

### KAI ⇄ gpu-fractioning API

Every value travels on the pod or the node: no new types, no runtime calls between components.

| # | Direction | What | Where | Written by |
|---|---|---|---|---|
| 0 | gpu-fractioning → KAI | Memory and compute support | node conditions `gpu-fractioning.nvidia.com/Ready` (existing) and the compute condition (new) | operator, from `mpsd` |
| 0b | gpu-fractioning → KAI | Chunks per GPU | node | gpu-fractioning |
| 1 | user → KAI and gpu-fractioning | Request, limit | `nvidia.com/container.<c>.gpu-compute.request` / `.limit` | user |
| 1b | KAI → gpu-fractioning | Shareable (`sm-sharing`), derived from request and limit | `nvidia.com/container.<c>.gpu-compute.shareable` | binder |
| 2 | gpu-fractioning → user | Applied share (`time-slicing`) | `nvidia.com/container.<c>.gpu-compute.applied` | fractiond |

- **Request (1)** is read by KAI for accounting and by fractiond for enforcement; immutability means both see the same value.
- **Shareable (1b)** is written before the container starts and read only by fractiond. KAI never reads it back.
- **Applied (2)** is written by fractiond once MPS has accepted the share. If the request cannot be honoured, fractiond fails the container's creation; it never runs with a weaker guarantee. KAI does not read it.

**Guarantees, per row:**

| Row | Must guarantee | MPS mapping |
|---|---|---|
| `sm-sharing`, `request == limit` | The container always has its chunks and never uses more. | `--chunks=request`, `--max-chunks=0`, `--shareable` from the key (`false`) |
| `sm-sharing`, `request < limit` | At least its chunks, and idle SMs up to `limit`. Giving back the burst never needs the container's cooperation. | `--chunks=request`, `--max-chunks=limit`, `--shareable` from the key (`true`) |
| `sm-sharing`, `request` alone | As above, without an upper bound. | `--chunks=request`, `--max-chunks=unlimited`, `--shareable` from the key (`true`) |
| `time-slicing`, `request` | Under contention, at least its share of each time period (weighted time-slicing). Idle time is redistributed. | A dedicated MPS server per container with `server set --timeslice-pct` |

`--max-chunks` is the total chunks the partition may use, not the extra beyond `--chunks` ([MPS v3 interface](https://docs.nvidia.com/deploy/mps/620/mpsv3-interface.html)). The mapping is a starting point for [gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163), which owns the exact commands. MPS lends SMs only from shareable partitions that have no clients attached.

**Across all rows:**

- **Memory-only containers** on the same GPU must not reduce any container below its guarantee.
- **Graceful reclaim.** When a burst is given back, SMs are drained and the in-flight operation completes first. MPS provides this in the driver release compute fractions require (r620, not yet published).
- **Advertise honestly.** The compute condition is `True` only when every guarantee holds on the node.
- **Honour what KAI admits.** KAI places requests on a GPU only if they sum to at most the capacity. Under `sm-sharing` that is whole chunks, so gpu-fractioning can always create the partitions. Under `time-slicing`, rounding up can push the sum over the device; how that is avoided is gpu-fractioning's choice, and until then the overflowing container fails at creation.
- **Report back.** fractiond writes `.gpu-compute.applied`, which needs `patch` on pods for its node's pods. The memory path reports nothing today.

**Owner.** gpu-fractioning ([#157](https://github.com/kai-scheduler/gpu-fractioning/issues/157), [#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163)). Named owner: **TBD**.

## Observability

| What | Where |
|---|---|
| Compute requested and accounted | The request annotation on the pod |
| Share enforced after rounding (`time-slicing`) | `.gpu-compute.applied` on the pod |
| Why a pod is pending | Compute-specific fit reasons in events and PodGroup conditions |
| Which nodes are capable, chunks per GPU | The compute node condition, and the chunk count on the node |
| Compute allocated per GPU | `gpu_compute_allocated_portion`, exposed by gpu-fractioning |
| Device-level SM utilisation | gpu-fractioning metricsd (`gpu_fractioning_gpu_sm_utilization_percent`) |

Per-container compute usage is not observable under `sm-sharing`: MPS provides no per-client counters.

## Fragmentation and fairness

Any memory:compute ratio is valid, and the application owner is responsible for using what was requested. Two consequences are accepted for the Alpha and documented: **stranded capacity** (a GPU can run out of compute while memory is free, or the reverse) and **quota escape** (quota counts memory only, so a queue can take compute beyond its memory-based share). Admins who need a policy can enforce one today with native Kubernetes admission policy (a `ValidatingAdmissionPolicy` over the `.gpu-compute.*` annotations); no KAI code is involved. The structural fix is P1: a `gpu-compute` queue resource, along the lines of [`accounted-resource-api.md`](../accounted-resource-api.md).

## Compatibility and rollout

There is no KAI switch, as with fractions today. Alpha is marked in the docs only. Compute keys take effect when the scheduler runs in `NvFractions` mode (in any other mode admission rejects them), and compute pods run only on nodes whose compute condition is `True`.

- **Memory-only pods** keep the same placement, quota and runtime behaviour. They may share a GPU with compute pods of the same mode: they default to `time-slicing`, charge 0 compute and never block a compute pod.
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
| `shareable` as a user key (earlier draft) | A user has nothing useful to choose: a container that can burst needs `true`, and for `request == limit` it only decides whether idle chunks are lent. KAI derives it instead. A key can be exposed later; removing one cannot. |
| gpu-fractioning derives `shareable` itself | Puts a KAI policy in the runtime and leaves the value invisible on the pod. The binder writes it explicitly. |
| A `limit` under `time-slicing` | MPS cannot cap time-slice utilization. Accepting and ignoring it would hide intent. |
| One percentage unit for both modes (earlier draft) | `sm-sharing` would need rounding to chunks anyway, and the same percentage would apply differently on GPUs with different chunk counts. A layer above KAI can translate percentages to chunks. |
| KAI rounds a percentage to chunks and writes a `.gpu-compute.granted` share (earlier draft) | Put hardware granularity in the scheduler and broke on mixed GPU models. Superseded by requesting chunks directly. |
| Charging `limit` in the ledger | Burst is opportunistic and reclaimable; charging it would strand capacity. |
| Charging quota `max(memory, compute)`, or charging memory-only pods compute | Changes quota semantics, and how many memory-only pods fit, for an Alpha. Compute quota is planned as its own resource. |
| A KAI Alpha switch (feature gate or Helm field) | `NvFractions` mode and the compute condition already gate the feature, and a second switch would have to stay aligned with gpu-fractioning. |
| KAI compares CUDA/driver versions against thresholds | Puts gpu-fractioning's support matrix in the scheduler. |
| A single tiered `Ready` condition (`none` / `memory` / `full`) | Ambiguous as capabilities grow. Separate conditions evolve independently. |
| A compute amount above one device | Splits an amount unevenly across GPUs and breaks the per-GPU ledger. `gpu-fraction-num-devices` covers it. |
| Defaulting `request` to `limit` when only `limit` is set (Kubernetes behaviour) | Hides an unset floor. Can be relaxed later without invalidating workloads. |

## Test plan

- **Unit (api):** parsing of chunks and fixed-point shares (`0.29` is exactly `290`), every request/limit combination, and `.gpu-compute.shareable` rejected on a new pod.
- **Unit (scheduler):** ledger add/remove/release/rollback in chunks and in shares; fit with no-burst, bursting and memory-only pods summing to exactly the capacity; the capability filter and a missing chunk count.
- **Unit (binder):** `.gpu-compute.shareable` is `false` for `request == limit`, `true` for `request < limit` and `request` alone, and not written under `time-slicing` or for memory-only pods.
- **Admission and action tests:** compute keys immutable after creation, `.applied` and `.shareable` exempt; fake nodes (`pkg/scheduler/test_utils/nodes_fake`) with each condition combination and a chunk count.
- **gpu-fractioning:** each CUDA × driver combination for both conditions; the mapping of each row to an MPS partition or timeslice.
- **E2E:** three node states simulated (`Ready=False`; `Ready=True` without the compute condition; both `True`) with a chunk count, stamped as `stampNvFractionsNodes` does today, covering placement, rejection and pending reasons. Enforcement is covered by gpu-fractioning's own tests on real GPUs.

## Appendix: required from gpu-fractioning

What gpu-fractioning delivers for the compute API to work. Tracked in [gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163).

| # | Deliverable | KAI depends on it for |
|---|---|---|
| 1 | **CUDA version discovery.** `mpsd` reads the CUDA driver version (read nowhere today) and publishes it as `gpu-fractioning.kai.scheduler/cuda-driver-version`. | Row 2: the compute condition cannot be evaluated without it. |
| 2 | **Compute condition** (working name `gpu-fractioning.nvidia.com/ComputeReady`): `True` only at CUDA ≥ 13.5, driver ≥ r620, no MIG, and only when every guarantee in row 4 holds. Otherwise `False` with a reason. | The scheduler node filter. A missing condition means not capable. |
| 3 | **Chunk count per GPU on the node**, published once. GPUs within a node are homogeneous. | The `sm-sharing` ledger capacity. |
| 4 | **Enforce the keys** at container creation, from `.gpu-compute.mode`, `.request`, `.limit` and `.shareable`: `sm-sharing` as an MPS SM partition, `time-slicing` as one MPS server per container with a timeslice share. Mapping in the [guarantees table](#kai--gpu-fractioning-api). The request is a floor, burst is reclaimable without the workload's cooperation, and `request == limit` gets no burst. | Every request / limit combination KAI admits. |
| 5 | **Fail closed.** A request that cannot be honoured fails the container's creation. | The ledger assumes an admitted pod either gets its request or does not run. |
| 6 | **Round `time-slicing` shares up** to the MPS step and write `.gpu-compute.applied` (3 decimals). Needs `patch` on pods for the node's pods. | User visibility only. |
| 7 | **Gauge `gpu_compute_allocated_portion`**, one series per shared GPU. Name and labels are gpu-fractioning's to define. | Observability only. |

**What KAI guarantees in return:** admission rejects invalid forms, so fractiond only sees combinations from the [valid combinations](#valid-combinations) table; compute keys are immutable from creation (except `.applied` and `.shareable`); placement keeps the sum of requests on a GPU within its capacity; a compute pod lands only on a node with `Ready=True` and the compute condition `True`; and the binder writes `.gpu-memory.request`, `.gpus.devices` and, for `sm-sharing`, `.gpu-compute.shareable` before the container starts.
