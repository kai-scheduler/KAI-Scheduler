<!--
Copyright 2026 NVIDIA CORPORATION
SPDX-License-Identifier: Apache-2.0
-->

# GPU Compute Fractions

*Status: Proposed*

Related: [#2191](https://github.com/kai-scheduler/KAI-Scheduler/issues/2191) (parent), [#2192](https://github.com/kai-scheduler/KAI-Scheduler/issues/2192) (this design), [gpu-fractioning#157](https://github.com/kai-scheduler/gpu-fractioning/issues/157), [gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163).
Prior art: [#2341](https://github.com/kai-scheduler/KAI-Scheduler/issues/2341), [#2368](https://github.com/kai-scheduler/KAI-Scheduler/pull/2368), [gpu-fractioning#147](https://github.com/kai-scheduler/gpu-fractioning/pull/147).

## Motivation

Today, before this feature, a fractional workload in KAI asks for part of a GPU as a generic `gpu-fraction` or as a `gpu-memory` amount, and the only thing enforced is GPU memory. The compute it receives is whatever its sharing mode happens to give it: an equal turn under `time-slicing`, or an unbounded share of the SMs under `sm-sharing`. Customers of both NVIDIA Run:ai and KAI have repeatedly reported unpredictable performance on memory-only fractions, because the compute they receive depends on what else runs on the GPU, and a latency-sensitive workload has no way to protect itself from a noisy neighbour on the same GPU.

This design lets a fractional workload state how much *compute* it needs, on top of its GPU memory fraction, in the vocabulary of Kubernetes extended resources: a `request` and a `limit`, with the same QoS classes (Guaranteed, Burstable, BestEffort). It ships as **Alpha** in 0.20.

## Goals / Non-Goals

**Goals**

- A user-facing compute `request` and `limit` per fractional workload, modelled on Kubernetes resources and QoS. `sm-sharing` is requested in whole chunks and supports both; `time-slicing` is requested as a share and supports `request` only.
- Fail-fast rejection at admission of every statically invalid submission, with an actionable error.
- Scheduler placement that never over-commits the compute requests of a GPU.
- Rounding of time-slicing shares to the hardware's granularity owned by gpu-fractioning and visible on the pod, the same split as GPU memory today.
- A named contract between KAI and [gpu-fractioning](https://github.com/kai-scheduler/gpu-fractioning) for capability discovery, chunk count and enforcement.
- No behaviour change for existing memory-only fractional workloads on GPUs that hold no compute pods. What a memory-only pod receives next to compute pods is [open question 9](#open-questions).

**Non-Goals**

- GPU-compute queue `quota` / `limit` parameters (deferred to P1). Quota stays counted on GPU memory only.
- Heterogeneous resources (deferred to P1).
- Resizing a running fractional pod in place, for memory or compute. It is not supported, and the user docs say so.
- A compute amount above one device: a `sm-sharing` request is at most the chunk count of one GPU, and a `time-slicing` share is below `1.0`. A container that needs compute on several devices uses `gpu-fraction-num-devices` (see [Multi-device requests](#multi-device-requests)). Unequal amounts across devices are not supported.
- A `limit` under `time-slicing`: MPS offers no cap on time-slice utilization (see [User API](#user-api)).
- Fractions of a chunk.

**Out of scope**

- DRA as the implementation track. The API is chosen to stay portable to DRA (see [Unit and DRA portability](#unit-and-dra-portability)).
- Compute-based fair-share.
- Admin-enforced memory-to-compute ratios inside KAI (admins can enforce them with native Kubernetes policy; see [Fragmentation and fairness](#fragmentation-and-fairness)).
- Per-container compute metrics under `sm-sharing`. MPS does not expose them.
- Normalising compute across GPU models. The same request means different absolute capability on different parts.
- MIG.
- Node-level enforcement internals. They belong to gpu-fractioning and are specified here only as a contract.

## Glossary

| Term | Meaning |
|---|---|
| **Chunk** | The smallest indivisible unit of SM capacity MPS can partition on a GPU. The `sm-sharing` API is expressed in chunks. gpu-fractioning publishes the chunk count of each GPU on the node (where is [open question 7](#open-questions)); KAI uses it as the compute capacity of a GPU. |
| **Share** | A dimensionless fraction of a GPU's time window, `0 < v < 1`. The `time-slicing` API. |
| **`request`** | The compute the container is always entitled to: `r` chunks under `sm-sharing`, a share under `time-slicing`. The only compute amount the scheduler accounts. |
| **`limit`** | `sm-sharing` only. The most compute the container may use, in chunks. `limit > request` lets it burst into idle capacity. |
| **`shareable`** | `sm-sharing` only, optional, default `true`. Lets the container's partition lend its idle SMs, and is what makes a Burstable container's borrowed capacity reclaimable. |
| **QoS class** | **Guaranteed**: `request == limit`, no burst. **Burstable**: `request` alone, or `request < limit`. **BestEffort**: no compute keys (memory-only), holds no compute guarantee and runs on what the guarantees leave. |
| **Applied share** | `time-slicing` only. The share gpu-fractioning actually configured after rounding the request to its granularity. Written on the pod by gpu-fractioning. `sm-sharing` is exact and has no applied value. |
| **Compute sharing mode** | `time-slicing` (default) or `sm-sharing` (MPS), set by `.gpu-compute.mode`. The mode is per GPU: two modes contradict each other, so pods of different modes never share a GPU. |
| **Memory / compute support** | Two independent node capabilities, each published by gpu-fractioning as its own node condition: memory fractions need CUDA ≥ 13.4 and driver ≥ r615, compute fractions need CUDA ≥ 13.5 and driver ≥ r620. |

## Background: fractions today

In `NvFractions` mode a fractional request flows through four components:

```mermaid
flowchart LR
  U["Pod annotations<br/>gpu-fraction / gpu-memory /<br/>nvidia.com/container.&lt;c&gt;.gpu-memory.*<br/>.gpu-compute.mode"] --> A["Admission<br/>nvfractions Mutate/Validate"]
  A --> S["Scheduler<br/>GPU memory ledger<br/>per gpuGroup"]
  S -- "BindRequest<br/>ReceivedGPU{Count, Portion}" --> B["Binder<br/>nvfractions PreBind"]
  B -- ".gpu-memory.request<br/>.gpus.devices" --> R["gpu-fractioning<br/>fractiond + mpsd"]
```

- **Admission** (`pkg/admission/webhook/v1alpha2/nvfractions/`) translates legacy memory keys and validates fraction annotations. Parsing and most rules live in the `github.com/kai-scheduler/api` module (`utilities/resources`); `parseNvFractionsAnnotationKey` rejects any unknown suffix under `nvidia.com/container.`.
- **Scheduler** keeps a per-GPU-group memory ledger in `GpuSharingNodeInfo` (`UsedSharedGPUsMemory`, `AllocatedSharedGPUsMemory`, `ReleasingSharedGPUsMemory`, in `pkg/scheduler/api/node_info/gpu_sharing_node_info.go`). `IsTaskFitOnGpuGroup` checks memory and, via `IsGpuGroupComputeSharingModeCompatible`, keeps `time-slicing` and `sm-sharing` pods on separate GPUs. `gpusharingnodevalidation` requires the node condition `gpu-fractioning.nvidia.com/Ready`.
- **BindRequest** carries `ReceivedGPU{Count, Portion}` and `SelectedFractionalGpuGroups[{ID, ComputeSharingMode}]` (`createBindRequest` in `pkg/scheduler/cache/cache.go`).
- **Binder** (`pkg/binder/plugins/nvfractions/nv_fractions.go`) writes `.gpu-memory.request` (only when the pod has none) and the binder-only `.gpus.devices`. The mode is persisted on the GPU reservation pod.
- **gpu-fractioning** reads the per-container annotations, enforces the memory limit, and routes all `sm-sharing` containers to one shared MPS server with no compute cap. It publishes the node condition above and the label `gpu-fractioning.kai.scheduler/nvidia-driver-version.major`. Its only version threshold is a driver-major floor (615) that explains an already-failing node rather than gating one (see [Node support](#node-support)).

There is no compute accounting anywhere in the path today.

## Decision summary

| # | Decision (#2192) | Outcome | Section |
|---|---|---|---|
| 1 | Unit of request | Per mode. `sm-sharing`: whole chunks (positive integer), the unit MPS partitions in. `time-slicing`: a dimensionless share `0 < v < 1` of the time window. | [User API](#user-api) |
| 2 | Naming | `request` / `limit` / `shareable`, mirroring Kubernetes resources and QoS (Guaranteed, Burstable, BestEffort). | [User API](#user-api) |
| 3 | Rounding and granularity | `sm-sharing` is exact: chunks are integers and KAI accounts them against the chunk count of the GPU. `time-slicing` shares are rounded up by gpu-fractioning, which writes the applied share on the pod. | [Rounding](#rounding) |
| 4 | Who translates, and where | gpu-fractioning maps a request and limit to MPS (`sm-partition` chunks / `max-chunks` / `shareable`, or a timeslice percentage). KAI only accounts requests, and reads the chunk count from the node. | [gpu-fractioning contract](#gpu-fractioning-contract) |
| 5 | Who validates and rejects | Admission rejects every statically invalid submission. Co-location that exceeds the device or mixes modes is prevented by construction in the scheduler. | [Validation](#validation) |
| 6 | Device selection and fragmentation | Any memory:compute ratio is allowed. Quota stays memory-only. Enforcing fair ratios is left to the cluster admin. | [Fragmentation and fairness](#fragmentation-and-fairness) |
| 7 | Enforcement per mode | Specified as a per-row contract on gpu-fractioning. The KAI ledger guarantees the sum of requests on a GPU never exceeds its capacity; gpu-fractioning must honour any such set. | [gpu-fractioning contract](#gpu-fractioning-contract) |
| 8 | Defaults and backward compatibility | Memory-only requests remain the default, with unchanged placement and quota; their compute share next to compute pods is [open question 9](#open-questions). Memory and compute support are two separate node conditions, each computed by gpu-fractioning from the CUDA and driver versions (ANDed). A node that supports only memory fractions keeps offering them. | [Node support](#node-support) |
| 9 | Observability | Applied share on the pod (time-slicing), compute-specific fit reasons, the two node conditions, a per-GPU allocation gauge owned by gpu-fractioning. Usage is device-level only. | [Observability](#observability) |
| 10 | `limit` under `time-slicing` | Rejected: MPS offers no cap on time-slice utilization. | [User API](#user-api) |
| — | Co-location with memory-only pods | Allowed in the same mode. Memory-only pods are BestEffort: charged zero compute. | [Compute ledger](#compute-ledger) |
| — | Capability API | Two node conditions. The existing `gpu-fractioning.nvidia.com/Ready` keeps meaning memory fractions are supported; a new compute condition (working name `gpu-fractioning.nvidia.com/ComputeReady`) says compute fractions are. No labels, no tier enum. | [Capability discovery](#capability-discovery) |
| — | KAI ⇄ gpu-fractioning API | Request (user) → node conditions and chunk count (gpu-fractioning) → applied share (gpu-fractioning, time-slicing). The request keys are read by both sides as is; KAI adds no compute key. | [KAI ⇄ gpu-fractioning API](#kai--gpu-fractioning-api) |
| — | Spec changes | Resizing is a non-goal. Compute keys are immutable from pod creation. | [Spec changes after creation](#spec-changes-after-creation) |
| — | Alpha gating | No KAI switch. Alpha is marked in the docs only. Compute keys take effect when the scheduler runs in `NvFractions` GPU sharing mode, on nodes whose compute condition is true. | [Rollout and gating](#rollout-and-gating) |

## User API

### Keys

Three new per-container pod annotations, next to the existing `.gpu-compute.mode`. They apply to compute only: memory is requested exactly as today (`gpu-fraction`, `gpu-memory`, `.gpu-memory.request`).

| Annotation | `sm-sharing` | `time-slicing` |
|---|---|---|
| `nvidia.com/container.<c>.gpu-compute.request` | Positive integer, in chunks | Decimal in `(0, 1)`, at most 3 decimal places |
| `nvidia.com/container.<c>.gpu-compute.limit` | Positive integer, in chunks | **Rejected** |
| `nvidia.com/container.<c>.gpu-compute.shareable` | `"true"` / `"false"`, default `"true"` | Ignored |

`<c>` must be the name of the container that holds the GPU memory fraction. There is no pod-level shorthand: the compute mode is already per-container only, and a shorthand can be added later without breaking anything. Workload controllers set the keys on the pod template.

The value is parsed according to the mode (`.gpu-compute.mode`, `time-slicing` by default): `request: "1"` is one chunk under `sm-sharing`, and is rejected under `time-slicing`, where a share is below one device.

The compute amount is **per device**: see [Multi-device requests](#multi-device-requests) for a workload that needs more than one device.

### Valid combinations

Which keys go with which mode. `r` and `l` are the `request` and `limit` values, in chunks under `sm-sharing`.

| Keys set | `sm-sharing` | `time-slicing` |
|---|---|---|
| none (memory-only) | Valid, BestEffort | Valid, BestEffort |
| `request` | Valid, Burstable (no upper bound) | Valid |
| `request` + `limit`, `r == l` | Valid, Guaranteed | Rejected (`limit`) |
| `request` + `limit`, `r < l` | Valid, Burstable (needs `shareable: "true"`) | Rejected (`limit`) |
| `request` + `limit`, `r > l` | Rejected | Rejected (`limit`) |
| `limit` alone | Rejected (needs `request`) | Rejected (`limit`) |
| `shareable` alone | Rejected (needs `request`) | Rejected (needs `request`) |
| `shareable: "false"` with a Burstable container | Rejected | n/a, ignored |
| `shareable` next to a valid `request` under `time-slicing` | n/a | Valid, `shareable` ignored |

```mermaid
flowchart TD
  M{"Mode<br/>.gpu-compute.mode"} -- "sm-sharing" --> S{"Keys set?"}
  M -- "time-slicing (default)" --> T{"Keys set?"}
  S -- "none" --> BE["BestEffort"]
  S -- "request only" --> B1["Burstable, no upper bound<br/>shareable must be true"]
  S -- "request + limit" --> C{"request vs limit"}
  S -- "limit or shareable only" --> R1["Rejected"]
  C -- "equal" --> G["Guaranteed"]
  C -- "request &lt; limit" --> B2["Burstable up to limit<br/>shareable must be true"]
  C -- "request &gt; limit" --> R1
  T -- "none" --> BE
  T -- "request" --> OK["Valid: share in (0, 1)<br/>shareable ignored"]
  T -- "limit" --> R2["Rejected"]
  T -- "shareable only" --> R2
```

### Semantics

| Mode | Keys | QoS | Floor | Cap | Beyond the floor | Ledger charge |
|---|---|---|---|---|---|---|
| `sm-sharing` | `request: r`, `limit: r` | Guaranteed | `r` chunks | `r` chunks | No burst | `r` |
| `sm-sharing` | `request: r`, `limit: l`, `r < l` | Burstable | `r` chunks | `l` chunks | Borrows up to `l − r` chunks of idle SMs | `r` |
| `sm-sharing` | `request: r` | Burstable | `r` chunks | none | Borrows idle SMs without bound | `r` |
| `sm-sharing` | none (memory-only) | BestEffort | — | — | No partition: competes for all SMs, as today | 0 |
| `time-slicing` | `request: v` | Burstable | `v` of the time window under contention | none (the limit is the whole window) | Bursts into the idle time of neighbours | `v` |
| `time-slicing` | none (memory-only) | BestEffort | — | — | No share of its own: the driver round-robins between busy containers, about `1/n` each, as today | 0 |

`sm-sharing` follows the Kubernetes extended-resource rules, in chunks:

- `request` alone is respected and is Burstable.
- `request` with `limit`: `request == limit` is Guaranteed, as in Kubernetes. `request < limit` is Burstable.
- `limit` alone is not respected: a container without a request has no floor, so it is rejected (Kubernetes would default the request to the limit; here the request is always explicit).
- `request > limit` is not valid.
- A Burstable container (`request` alone, or `request < limit`) requires `shareable: "true"`: capacity a container borrows can be taken back only if the partitions involved are shareable. `shareable: "false"` is allowed only on a Guaranteed container, where it keeps the partition's idle SMs reserved.
- A compute spec with neither `request` nor `limit` (for example only `shareable`) is not valid. A pod with no compute keys at all is a memory-only pod and is valid, as today.

`time-slicing` has `request` only. MPS offers no way to cap how much of the time window a client uses, so there is nothing to put in a `limit`, and a limit is rejected rather than ignored. `shareable` has no meaning and is ignored if present. The request is a weight on the time window, and MPS documents that the percentage "controls timeslice length; it does not guarantee a percentage of GPU utilization" ([open question 4](#open-questions)). Weighted time-slicing is new work in gpu-fractioning; today each container gets its own MPS context on the default socket and the driver time-slices those contexts with equal weight.

A `sm-sharing` Guaranteed container is non-work-conserving: it receives exactly its chunks regardless of neighbours. It exists for reproducible, benchmarkable performance: latency-sensitive serving, SLA tiers, multi-tenant resale. Because the ledger keeps the sum of requests on a GPU within its capacity, the request is a guarantee.

Compute is never over-provisioned: the sum of requests on a GPU never exceeds its capacity (the chunk count under `sm-sharing`, `1` under `time-slicing`), and a GPU runs one compute sharing mode at a time.

A compute request always sits on top of a GPU memory fraction. GPU memory remains the allocating dimension and the only dimension counted against queue quota.

### Examples

**a) Inference serving, Guaranteed** (`sm-sharing`, 3 chunks, no burst):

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

**b) Training with a share** (`time-slicing`). It is the default mode, so the mode key is omitted. Memory uses the legacy pod-level key:

```yaml
metadata:
  annotations:
    gpu-fraction: "0.25"
    nvidia.com/container.trainer.gpu-compute.request: "0.5"
```

**c) Concurrent kernels, Burstable with a ceiling** (`sm-sharing`, 2 chunks guaranteed, up to 4):

```yaml
metadata:
  annotations:
    nvidia.com/container.worker.gpu-memory.request: 8Gi
    nvidia.com/container.worker.gpu-compute.mode: sm-sharing
    nvidia.com/container.worker.gpu-compute.request: "2"
    nvidia.com/container.worker.gpu-compute.limit: "4"
```

**d) Burstable without a ceiling** (`sm-sharing`, `request` alone):

```yaml
metadata:
  annotations:
    nvidia.com/container.worker.gpu-memory.request: 8Gi
    nvidia.com/container.worker.gpu-compute.mode: sm-sharing
    nvidia.com/container.worker.gpu-compute.request: "2"
```

**e) Memory-only** (BestEffort compute; as today on a GPU without compute pods):

```yaml
metadata:
  annotations:
    gpu-fraction: "0.5"
```

**What the user sees once the container starts.** `sm-sharing` is exact: the partition has the requested chunks, and there is nothing to report. For `time-slicing`, on a GPU that gpu-fractioning splits into 16 steps (illustrative), gpu-fractioning writes `applied`:

| Example | Requested | KAI accounts | gpu-fractioning enforces | `applied` (3 decimals) |
|---|---|---|---|---|
| a, c, d | `request` in chunks | `r` chunks | exactly `r` chunks | not written |
| b | `request: 0.5` | `0.5` | 0.5 × 16 = **8** steps | `nvidia.com/container.trainer.gpu-compute.applied: "0.5"` |
| — | `request: 0.3` | `0.3` | 0.3 × 16 = 4.8 → **5** steps (up) = 5/16 | `.gpu-compute.applied: "0.313"` |

Rounding up also means a small time-slicing request never becomes zero steps. KAI keeps the request as the user wrote it; the difference is visible only in `applied`. `applied` is the enforced share rounded to 3 decimals for display: gpu-fractioning enforces by steps, not the displayed value.

**Rejected at admission:**

| Submission | Error |
|---|---|
| Any compute key with no memory key | `gpu-compute.request requires a GPU memory fraction (gpu-fraction, gpu-memory or .gpu-memory.request)` |
| `sm-sharing`: `request` or `limit` that is `"0"`, `"1.5"`, `"-1"` or `"abc"` | `gpu-compute.request must be a positive integer number of chunks under sm-sharing` |
| `time-slicing`: `request` that is `"1"`, `"1.0"`, `"1.5"`, `"0"`, `"0.1234"` or `"abc"` | `gpu-compute.request must be a decimal in (0, 1) under time-slicing` |
| `time-slicing` with `limit` | `gpu-compute.limit is not supported with time-slicing; use gpu-compute.request` |
| `sm-sharing` with `limit` and no `request` | `gpu-compute.limit requires gpu-compute.request` |
| `sm-sharing` with `request` above `limit` | `gpu-compute.request must not exceed gpu-compute.limit` |
| `sm-sharing` Burstable with `shareable: "false"` | `gpu-compute.shareable=false is allowed only when request equals limit` |
| Only `shareable` (no `request` and no `limit`) | `gpu-compute.shareable requires gpu-compute.request` |
| `shareable` that is not `"true"` or `"false"` | `gpu-compute.shareable must be true or false` |

A `time-slicing` share of `1.0` is not a fraction: a workload that wants a whole GPU requests a whole GPU, which does not go through gpu-fractioning, so the compute keys are never a way to claim a whole device.

**Pending, with a reason** (scheduler fit errors, surfaced as events and PodGroup conditions):

- `node n1 does not support GPU compute fractions (sm-sharing)`: the node's compute condition is missing or not `True`, for example because its CUDA is 13.4 or its driver is below r620.
- `node n1 has enough GPU memory but not enough GPU compute (requested 2 chunks, free 1)`.
- `node n1 GPUs have 8 compute chunks, requested 10`: the request is above the chunk count of one GPU. The count is node-specific, so admission cannot check it.

A `time-slicing` request gpu-fractioning cannot honour after rounding, for example shares whose rounded sum exceeds the GPU (open question 1), fails at container creation (see [gpu-fractioning contract](#gpu-fractioning-contract)).

### Multi-device requests

A compute amount is per device. `gpu-fraction-num-devices` applies the same memory fraction and the same compute request on each device, and the ledger charges each GPU group:

```yaml
metadata:
  annotations:
    gpu-fraction: "0.8"
    gpu-fraction-num-devices: "2"
    nvidia.com/container.trainer.gpu-compute.mode: sm-sharing
    nvidia.com/container.trainer.gpu-compute.request: "6"
    nvidia.com/container.trainer.gpu-compute.limit: "6"
```

On a node whose GPUs have 8 chunks, this charges `0.8` memory and 6 chunks on GPU A and the same on GPU B. The remaining 2 chunks of each GPU stay available to other pods. A container that needs more than one GPU of compute in a single amount is rejected; `num-devices` covers it with equal amounts.

Worked example on a node with 4 GPUs (A to D), 8 chunks each, all in `sm-sharing`. Each row is placed after the previous ones; each cell is allocated memory / allocated chunks:

| Pod | Request | Placed on | A | B | C | D |
|---|---|---|---|---|---|---|
| p1 | `gpu-fraction: 0.8`, `num-devices: 2`, `request: 6`, `limit: 6` | A, B | 0.8 / 6 | 0.8 / 6 | 0 / 0 | 0 / 0 |
| p2 | `gpu-fraction: 0.2`, `request: 2` | A | 1.0 / 8 | 0.8 / 6 | 0 / 0 | 0 / 0 |
| p3 | `gpu-fraction: 0.1`, `request: 3` | C | 1.0 / 8 | 0.8 / 6 | 0.1 / 3 | 0 / 0 |

p3 does not fit on A (full) or B (memory fits, only 2 chunks free), so it goes to C. A `time-slicing` pod would not be placed on A or B at all while p1 and p2 run there (one mode per GPU).

### Unit and DRA portability

DRA is not supported today (see [Non-Goals](#goals--non-goals)). The units are chosen so that it can be added later without changing the API.

The two modes divide the device differently: `sm-sharing` divides it spatially (concurrent SMs, in chunks), `time-slicing` temporally (all SMs for a share of each period). One unit cannot mean both, so the unit follows the mode. A user who thinks in percentages can be served by a layer above KAI that translates them to chunks from the node's published chunk count.

A DRA driver can advertise a consumable compute capacity per device: the chunk count under `sm-sharing`, or `1` under `time-slicing` (a share of `0.3` becomes `300m`). DRA consumable capacity ([KEP-5075](https://kep.k8s.io/5075)) already expresses granularity as `requestPolicy.validRange.step` and rounds a request *up* to the next step, which matches `time-slicing` rounding. How `limit` and `shareable` are expressed is left to that design.

## Validation

All static rules are enforced in one place, the admission webhook, so they fail at `kubectl apply` time. Parsing and the rules live in the api module (`ExtractNvFractionsData`, `parseNvFractionsAnnotationKey`, `ValidateGPUFractionRequest`); `pkg/admission/webhook/v1alpha2/nvfractions/validation.go` calls them.

| Rule | Rejected when |
|---|---|
| Value | Parsed by mode. `sm-sharing`: not a positive integer. `time-slicing`: does not parse, has more than 3 decimals, or is outside `(0, 1)` (`1.0` and above are rejected: see [Multi-device requests](#multi-device-requests)). |
| Needs memory | A compute key is set and the pod has no memory fraction (`gpu-fraction`, `gpu-memory`, `.gpu-memory.request` or `.gpu-memory.limit`). This also rules out whole-GPU pods. A missing memory key is not defaulted to a whole GPU: that would silently hog the device, since a pod cannot run without memory. Widening the API later to default it would not invalidate any accepted workload. |
| Limit in time-slicing | `limit` is set and the mode is `time-slicing`, explicitly or by default. |
| QoS | `sm-sharing`: `limit` without `request`; `request` above `limit`; `shareable: "false"` on a Burstable container; `shareable` with neither `request` nor `limit`; a `shareable` value that is not a boolean. |
| Container | A compute key names a container other than the fraction container. |
| Sharing mode | The cluster is not in `NvFractions` mode. The `gpusharing` admission plugin accepts `.gpu-compute.mode` today, so the rejection of compute keys there is new and explicit (it shares `ValidateGPUFractionRequest` with `nvfractions`). |
| Immutable | A compute key is added, changed or removed after the pod is created, whether or not it is bound. A pending pod may already be in a scheduler snapshot, so a late change would be admitted but not accounted. The runtime also cannot apply a live change; see [Spec changes after creation](#spec-changes-after-creation). |
| Applied | `.gpu-compute.applied` is a known key, not a request: the parser accepts it and the scheduler ignores it. Without this, `parseNvFractionsAnnotationKey` rejects fractiond's own annotation, and the Immutable rule exempts it so fractiond can write it after binding. |

The parser needs the mode to read a value, so it resolves `.gpu-compute.mode` of the container first (default `time-slicing`).

The rejections listed in #2191 that depend on co-location (guarantees that exceed the device, or a mix of sharing modes) are not properties of a single submission and cannot be checked at admission. A request above the chunk count of a GPU is also not static: the count is node-specific. The scheduler prevents all three by construction: mode separation already exists (`IsGpuGroupComputeSharingModeCompatible`), and the compute ledger below never lets the sum of requests on a GPU exceed its capacity. A pod that cannot be placed waits with an explicit compute reason, like any pod waiting for capacity.

Rejecting a compute pod at admission when no node in the cluster is capable was considered and rejected: capable nodes may join later (autoscaling, driver upgrades), and admission would depend on cluster state.

## Capability discovery

### Node support

Memory fractions and compute fractions need different CUDA and driver versions, and more capabilities are likely to follow. One condition, boolean or tiered, becomes ambiguous as the set grows, and a tiered reason is an enum that every new capability must extend. Each capability is therefore its own node condition, published by gpu-fractioning:

| Condition | Meaning | CUDA driver version | NVIDIA driver version |
|---|---|---|---|
| `gpu-fractioning.nvidia.com/Ready` (existing) | Memory fractions are supported, as today | `≥ 13.4` | `≥ r615` |
| compute condition (working name `gpu-fractioning.nvidia.com/ComputeReady`, new) | Compute fractions are supported | `≥ 13.5` | `≥ r620` |

The CUDA and driver checks are ANDed within each condition. The memory driver floor is today's (`minGPUDriverMajor = 615`). Both driver thresholds are whole branches, so the existing major-only label is enough. Compute support implies memory support, so a node with the compute condition true and `Ready` false is treated as not capable.

**Today.** gpu-fractioning has one threshold, and it is not a gate:

- `mpsd` reads the driver version via NVML at startup and labels the node with the major branch only (`gpu-fractioning.kai.scheduler/nvidia-driver-version.major`, `mpsd/internal/driverlabel`). The CUDA version is not read anywhere.
- The operator's floor (`minGPUDriverMajor = 615`, `operator/internal/controller/dependency_checker.go`) only *refines the reason* on a `gpu-fractioning.nvidia.com/Ready` condition that is already `False`. The condition itself is driven by daemon-pod readiness.
- KAI reads only the condition (`gpusharingnodevalidation`). It never sees a version.

**Proposal.** The conditions are part of the KAI ⇄ gpu-fractioning API. **gpu-fractioning owns the work:** it discovers the versions, evaluates each capability and publishes one condition per capability. KAI only reads them. It never parses a version.

| Pod | Required node conditions | Otherwise |
|---|---|---|
| Memory-only fraction | `Ready=True` | Rejected on the node (unchanged code path) |
| Compute fraction | `Ready=True` and compute condition `True` | "does not support GPU compute fractions" |

- **The reason on a false condition** is for humans (`GPUDriverVersionUnsupported`, `CUDAVersionUnsupported`, `MIGEnabled`). KAI reads only the status.
- **A missing compute condition means not compute-capable,** for example on an older gpu-fractioning. This fails safe.
- **Both modes.** The compute condition covers `sm-sharing` and `time-slicing`, so it alone decides. Whether `sm-sharing` is enabled on the node is handled as for memory fractions today.
- **MIG.** A node with MIG-enabled GPUs never reports the compute condition `True`.
- **Chunk count (new input for KAI).** `sm-sharing` is accounted in chunks, so KAI needs the chunk count of the GPUs on a node. MPS reports it and gpu-fractioning publishes it on the node as capacity (location and format are [open question 7](#open-questions)), once and not per scheduling cycle. GPUs within a node are assumed homogeneous; a node with different chunk counts is not supported in the Alpha. A node that supports compute but publishes no chunk count is not eligible for `sm-sharing` compute pods.
- **Discoverable:** `kubectl get node n1 -o jsonpath='{.status.conditions[?(@.type=="gpu-fractioning.nvidia.com/ComputeReady")]}'`.

Work required in gpu-fractioning (tracked in [gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163)):

- **Discovery.** `mpsd` also reads the CUDA driver version (`nvml.SystemGetCudaDriverVersion_v2`, e.g. `13050` → `13.5`) and publishes it next to the driver major as `gpu-fractioning.kai.scheduler/cuda-driver-version`. It is for operators and debugging; KAI does not read it.
- **The compute condition.** The operator publishes it from the versions `mpsd` read: `True` at CUDA ≥ 13.5 and driver ≥ r620 without MIG, otherwise `False` with a reason.
- **Chunk count.** `mpsd` publishes the chunk count per GPU on the node.

The conditions are recomputed when `mpsd` starts. A driver upgrade already drains and restarts `mpsd` (the `nvidia.com/gpu-driver-upgrade-state` node affinity), so they follow driver changes. A node losing compute support becomes ineligible for new compute pods; running pods are unaffected.

This proposal is the KAI input to [gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163).

## Design

### End-to-end flow

From `kubectl apply` to a running container, for `request: "2"` in `sm-sharing` on a GPU with 8 chunks:

```mermaid
flowchart TD
  U["kubectl apply<br/>gpu-fraction: 0.5<br/>.gpu-compute.request: 2"] --> A{"Admission<br/>value, needs memory,<br/>QoS rules, container, sharing mode"}
  A -- invalid --> X["Rejected at apply time"]
  A -- valid --> P["Pod pending"]
  P --> F{"Node filter<br/>Ready=True and<br/>compute condition True?"}
  F -- "no capable node" --> W1["Pending: node does not support<br/>GPU compute fractions"]
  F -- yes --> L{"GPU fit, r = request (2 chunks)<br/>memory fits and<br/>8 − allocated − r ≥ 0?"}
  L -- no --> PL{"Pipeline check<br/>8 − allocated + releasing − r ≥ 0?"}
  PL -- no --> W2["Pending: not enough GPU compute<br/>(requested 2 chunks, free 1)"]
  PL -- "yes: pipelined, waits for<br/>the releasing pod to go" --> B
  L -- yes --> B["Binder PreBind<br/>.gpu-memory.request, .gpus.devices<br/>(unchanged; no compute key)"]
  B --> K["Bind → kubelet"]
  K --> G{"fractiond at container creation<br/>sm-partition create --chunks=2<br/>MPS accepts?"}
  G -- no --> E["Container creation fails"]
  G -- yes --> OK["Running"]
```

W1 and W2 are retried every session; W2 clears when compute is released on a GPU of that node. `releasing` counts only in the pipeline check. Under `time-slicing` the same flow applies with shares, a capacity of `1`, and `.gpu-compute.applied` written on the running pod.

### Request parsing

`NvFractionsContainerRequest` and `PodGPUFractionRequest` in the api module gain the request, limit and shareable. `PodInfo.updatePodAdditionalFields` (`pkg/scheduler/api/pod_info/pod_info.go`) carries them into the task's GPU requirement. `sm-sharing` values are integers. `time-slicing` shares are parsed as fixed-point integers (units of `1e-3`), never as floats, so `0.29 × 1000` is exactly `290`. Only the request is accounted; `limit` and `shareable` are carried for gpu-fractioning and admission.

Bound pods are accounted from the same request keys. They cannot drift from what the runtime enforces because admission makes them immutable from creation (see [Validation](#validation)).

### Node filter

`gpusharingnodevalidation` (`pkg/scheduler/plugins/gpusharingnodevalidation/`), which already gates `NvFractions` pods on the `gpu-fractioning.nvidia.com/Ready` condition, additionally requires the compute condition to be `True` for a pod with a compute key, and the chunk count to be published for an `sm-sharing` pod. A missing or false condition produces the "does not support GPU compute fractions" fit error.

### Rounding

`sm-sharing` needs none: the request is a whole number of chunks and KAI accounts it as is.

`time-slicing` shares are rounded by gpu-fractioning, because only it knows the granularity MPS offers. It rounds **up** to the next step at container creation, against the device it configures, so a small request never becomes zero and the share is never below what was promised. The result is written on the pod as `applied`.

The same request can therefore apply as different shares on different GPU models.

### Compute ledger

`GpuSharingNodeInfo` gains `UsedSharedGPUsCompute`, `AllocatedSharedGPUsCompute` and `ReleasingSharedGPUsCompute`, keyed by GPU group. A GPU group runs one mode, so its unit follows the mode: chunks (integers) under `sm-sharing`, share units (`1e-3`) under `time-slicing`. They mirror the memory ledger through its whole lifecycle: `addSharedGPUTaskResourcesPerPodGroup` / `removeSharedTaskResourcesPerPodGroup`, pipelining onto releasing capacity (below), and statement rollback (`pkg/scheduler/framework/statement.go`).

- **Capacity** of each GPU is the chunk count published on the node under `sm-sharing`, and `1` under `time-slicing`.
- **Charge** is the task's `request`. `limit` is never charged. Memory-only pods are charged zero and run on whatever the requests leave, plus idle capacity.
- **Fit:** `IsTaskFitOnGpuGroup` adds a compute check for compute pods that mirrors `enoughResourcesOnGpu`, the pipeline check: `capacity − allocated + releasing − r ≥ 0`, where `r` is the pod's request (`Used` already includes `Allocated`). `FittingGPUs` (`framework/session.go`) inherits it. The failure message is "enough GPU memory but not enough GPU compute", instead of today's GPU memory message.
- **Bind now or pipeline:** `EnoughIdleResourcesOnGpu` (`pkg/scheduler/gpu_sharing/gpuSharing.go`) gets the same compute term without `releasing` (`capacity − allocated − r ≥ 0`), so a compute pod is never bound immediately onto compute that is still being released.
- **Pipelining.** Compute that a terminating pod is releasing counts as free only for placement: the pending pod is *pipelined* onto it, as for memory, and is bound only once the releasing pod is gone. A pipelined task moves its charge from `Releasing` to `Used`, as the memory ledger does. The scheduler never over-provisions: a pipelined pod is accounted against capacity that is about to exist.
- **Topology pre-filter:** `AvailableSharedGPUFractions` (used by `pkg/scheduler/plugins/topology/job_filtering.go`) stays memory-based for the Alpha. For compute pods it can over-estimate free capacity in a domain; the cost is a wasted simulation, never a wrong placement, because the fit check above still applies.
- Guaranteed and Burstable pods of the same mode may share a GPU; both are charged their request.
- **Multi-device** requests (`gpu-fraction-num-devices`): the amount applies per device, and each GPU group is charged (see [Multi-device requests](#multi-device-requests)).
- **Burst capacity is never allocated.** A Burstable workload bursting above its request holds no ledger entry for the excess. When the scheduler places a new request on that GPU, giving back the burst is the runtime's job (see the contract). This is unrelated to KAI's reclaim action.

### Quota and fair share

Unchanged. A fractional pod is charged its memory portion (`pkg/scheduler/plugins/proportion/proportion.go`), whatever its compute request. GPU ordering (`gpupack` / `gpuspread`) and victim selection are unchanged. Compute-aware packing is future work ([#1373](https://github.com/kai-scheduler/KAI-Scheduler/issues/1373)).

### BindRequest and binder

Unchanged. The binder translates a memory portion into `.gpu-memory.request` because the scheduler and gpu-fractioning speak different units for memory (portion vs. bytes). For compute they speak the same unit (chunks, or a share), and the user's keys are already in gpu-fractioning's vocabulary, so there is nothing to translate. The new annotation constants and validation land first in the api module; after a tag, `go.mod` is bumped here.

### Metrics

The per-GPU compute allocation gauge (`gpu_compute_allocated_portion`, one series per shared GPU) is owned by gpu-fractioning, the component that decides and enforces the amount. The scheduler exposes no compute gauge, as it has none for memory. Name and labels are gpu-fractioning's to define.

## gpu-fractioning contract

KAI decides how much compute each container gets. gpu-fractioning decides how, including rounding time-slicing shares to what the hardware can do. The contract:

### The memory handshake today

The compute API follows the GPU memory handshake as it exists today (KAI `pkg/binder/plugins/nvfractions/nv_fractions.go`, gpu-fractioning `fractiond/internal/annotations` and `plugin.go`):

| Step | Memory today | Compute |
|---|---|---|
| Scheduler accounts | A portion of the device, exact | The request: chunks of the device (`sm-sharing`) or a share (`time-slicing`), exact |
| Handover | Binder writes `nvidia.com/container.<c>.gpu-memory.request` (portion × `nvidia.com/gpu.memory`) and `.gpus.devices`; skipped when the user already set `.gpu-memory.request` | Nothing written: the user's `.gpu-compute.request` / `.limit` / `.shareable` are already in gpu-fractioning's vocabulary |
| Runtime rounds | fractiond rounds the quantity up to whole MiB, privately | `sm-sharing`: nothing to round. `time-slicing`: fractiond rounds the share up to its step, privately |
| Failure | Malformed key: container creation fails (fail-closed) | Request cannot be honoured: container creation fails (fail-closed) |
| Reported back | Nothing | `.gpu-compute.applied` (`time-slicing` only) |

In both, KAI never learns the runtime's rounding granularity, and gpu-fractioning never learns the scheduler's ledger. The one new input to KAI is the chunk count, because `sm-sharing` is expressed in it.

### KAI ⇄ gpu-fractioning API

Every value travels on the pod or the node: no new types, and no runtime calls between components.

| # | Direction | What | Where | Written by |
|---|---|---|---|---|
| 0 | gpu-fractioning → KAI | Memory and compute support | node conditions `gpu-fractioning.nvidia.com/Ready` (existing) and the compute condition (new) | operator, from `mpsd` |
| 0b | gpu-fractioning → KAI and users | Chunks per GPU | node, location TBD ([open question 7](#open-questions)); used by KAI as the `sm-sharing` capacity | gpu-fractioning |
| 1 | user → KAI and gpu-fractioning | Request, limit, shareable | `nvidia.com/container.<c>.gpu-compute.request` / `.limit` / `.shareable` | user |
| 2 | gpu-fractioning → user | Applied share (`time-slicing`) | `nvidia.com/container.<c>.gpu-compute.applied` | fractiond |

- **Request (1)** is read by KAI for accounting and by fractiond for enforcement. Admission makes it immutable from creation, so both sides see the same value for the pod's lifetime.
- **Applied (2)** is written by fractiond once MPS has accepted the share, at container creation, rounded to 3 decimal places. If the request cannot be honoured, fractiond fails the container's creation; it never runs the container with a weaker guarantee. KAI does not read `applied`: it shows the user what rounding did. Admission accepts the key (see [Validation](#validation)).

**Inputs.** At container creation fractiond reads `.gpu-compute.mode` and the `.gpu-compute.request` / `.limit` / `.shareable` keys per container. A container with none of the compute keys is BestEffort.

**Guarantees, per advertised row:**

| Row | Must guarantee | MPS mapping |
|---|---|---|
| `sm-sharing`, Guaranteed (`request == limit`) | The container always has access to its chunks and never uses more. | SM partition with `--chunks=request`, `--max-chunks=0`, `--shareable` from the key |
| `sm-sharing`, Burstable (`request < limit`) | The container always has access to at least its chunks, and may use idle SMs up to `limit`. Giving back the burst never needs the container's cooperation. | SM partition with `--chunks=request`, `--max-chunks=limit − request`, `--shareable=true` |
| `sm-sharing`, Burstable (`request` alone) | As above, without an upper bound. | SM partition with `--chunks=request`, `--max-chunks=unlimited`, `--shareable=true` |
| `time-slicing`, `request` | Under contention the container receives at least its share of each time period (weighted time-slicing). Idle time is redistributed. The period is fixed by the lower-level API; KAI only supplies the share. | A dedicated MPS server per container with `server set --timeslice-pct` (gpu-fractioning can spawn as many servers as needed) |

The mapping is a starting point for [gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163), which owns the exact commands. MPS lends SMs only from shareable partitions that have no clients attached ([open question 2](#open-questions)), and the time-slicing guarantee depends on [open question 4](#open-questions).

**Across all rows:**

- **BestEffort containers** on the same GPU, including memory-only ones, must not reduce any container below its guarantee.
- **Graceful reclaim.** When a burst must be given back, SMs are drained and the in-flight operation completes first. MPS provides this in the driver release that compute fractions require (r620, not yet published). The latency cost is documented by gpu-fractioning.
- **Advertise honestly.** The compute condition is `True` only when every guarantee above holds on the node.
- **Honour what KAI admits.** KAI places a set of requests on a GPU only if they sum to at most the capacity. Under `sm-sharing` that is whole chunks of the published count, so gpu-fractioning can always create the partitions. Under `time-slicing`, rounding up can push the sum over the device; how that is avoided is gpu-fractioning's choice and is [open question 1](#open-questions). Until it is solved, the overflowing container fails at creation rather than running unguaranteed.
- **Report back.** fractiond writes `.gpu-compute.applied` on the pod (`time-slicing`), which needs `patch` on pods for its node's pods. This is new: the memory path reports nothing.

**Owner.** gpu-fractioning ([#157](https://github.com/kai-scheduler/gpu-fractioning/issues/157), [#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163)). Named owner: **TBD**.

## Spec changes after creation

Resizing a running fractional pod, for memory or compute, is a [non-goal](#goals--non-goals). Compute keys are therefore immutable from pod creation, and admission rejects any change to them.

- **Why from creation, not from binding.** A pending pod can already be in a scheduler snapshot. A change admitted at that point would not be accounted for, and the pod would be bound with a request different from the one placed.

- **Why compute keys.** MPS rejects `namespace set` while a client is attached, so a running container's share cannot change; [gpu-fractioning#147](https://github.com/kai-scheduler/gpu-fractioning/pull/147) restarts the container instead. Immutability keeps the scheduler accounting a bound pod from the same request fractiond enforced.
- **Memory keys today** are not immutable. The scheduler re-parses annotations every session, while fractiond reads them once at container creation. Shrinking a running pod's memory annotation therefore frees ledger capacity that the runtime still gives the pod. This existing gap needs a separate fix (immutable memory keys, or accounting bound pods from the BindRequest grant) and is not part of this design.

If resizing is added later, KAI admits and re-accounts the change, and gpu-fractioning applies it, restarting the container where MPS requires it.

## Observability

| What | Where |
|---|---|
| Compute requested and accounted | The request annotation on the pod |
| Share enforced on MPS, after rounding (`time-slicing`) | `.gpu-compute.applied` annotation on the pod |
| Why a pod is pending | Compute-specific fit reasons in events and PodGroup conditions |
| Which nodes are capable | The compute node condition |
| Chunks per GPU | Published by gpu-fractioning on the node (TBD) |
| Compute allocated per GPU | `gpu_compute_allocated_portion` gauge, exposed by gpu-fractioning |
| Device-level SM utilisation | gpu-fractioning metricsd (`gpu_fractioning_gpu_sm_utilization_percent`) |

**Documented limitation:** per-container compute usage is not observable under `sm-sharing`; MPS provides no per-client counters. Users see what was requested and how busy the *device* is, not what each container consumed.

## Fragmentation and fairness

Any memory:compute ratio is valid: a workload may request 1% of the memory and all the chunks but one, or the reverse. The application owner is responsible for using what was requested. The consequences are accepted for the Alpha and documented:

- **Stranded capacity.** A GPU can run out of compute while memory is free, or the reverse.
- **Quota escape.** Quota counts memory only, so a queue can take compute well beyond its memory-based share.

Admins who need a policy can enforce one today with native Kubernetes admission policy; no KAI code is involved. For example, capping any compute request at 4 chunks (or `0.5` under `time-slicing`, which is already below the cap):

```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicy
metadata:
  name: cap-gpu-compute-request
spec:
  failurePolicy: Fail
  matchConstraints:
    resourceRules:
      - apiGroups: [""]
        apiVersions: ["v1"]
        operations: ["CREATE"]
        resources: ["pods"]
  validations:
    - expression: >-
        !has(object.metadata.annotations) ||
        object.metadata.annotations.all(k,
          !(k.endsWith('.gpu-compute.request') || k.endsWith('.gpu-compute.limit')) ||
          double(object.metadata.annotations[k]) <= 4.0)
      message: "GPU compute requests and limits above 4 chunks are not allowed in this namespace"
```

A `ValidatingAdmissionPolicyBinding` scopes it to the namespaces the admin chooses.

The structural fix is P1: a `gpu-compute` queue resource, along the lines of the `gpu-compute` AccountedResource in [`accounted-resource-api.md`](../accounted-resource-api.md).

## Backward compatibility and version skew

- **Memory-only pods** keep the same placement and quota, and the same runtime behaviour on a GPU without compute pods. They remain the default. A memory-only pod may share a GPU with compute pods of the same mode: it defaults to `time-slicing`, charges 0 compute and has no request of its own, so it never blocks a compute pod. What it receives next to them is open: in `sm-sharing` its `1/n` share is undefined beside Guaranteed partitions ([open question 9](#open-questions)).
- **Nodes without compute support** (CUDA 13.4, driver below r620, older gpu-fractioning, MIG) only offer memory fractions, as today.
- **Unsupported nodes.** `NvFractions` requires `Ready=True`, as today. The semantics of `Ready` are unchanged.
- **New KAI, old gpu-fractioning:** no compute condition, so compute pods stay pending with an explicit reason. Fail safe: a compute request is never accepted and then left unenforced.
- **Old KAI, new gpu-fractioning:** admission already rejects unknown `nvidia.com/container.` suffixes, so compute keys fail at submission.
- **Downgrade.** Compute pods are supported from v0.20 onwards. Downgrading below v0.20 with compute pods running is unsupported: an older scheduler's `ExtractNvFractionsData` fails on the unknown suffixes, and `updatePodAdditionalFields` then drops the pod's GPU requirement.
- **Partial upgrade.** The scheduler is upgraded before admission. There is no KAI switch (see [Rollout and gating](#rollout-and-gating)), so admission accepts compute keys as soon as it runs the new release.
- **node-scale-adjuster** is unchanged. Scale-up stays GPU-count based; a new node becomes eligible once its compute condition is `True`.

## Rollout and gating

There is no KAI switch, as with fractions today. Alpha is marked in the docs only.

- **Opt-in** is the existing GPU sharing mode. Compute keys take effect only when the scheduler runs in `NvFractions` mode; in any other mode admission rejects them (see [Validation](#validation)).
- **Where** compute pods run is gated by the node's compute condition (see [Capability discovery](#capability-discovery)).
- **Upgrade order:** scheduler before admission (see [Backward compatibility](#backward-compatibility-and-version-skew)).

## Alternatives considered

| Alternative | Why not |
|---|---|
| Two policies, `min-guaranteed` and `fixed` (earlier draft) | A new vocabulary for what Kubernetes already expresses with `request` / `limit` and QoS classes. The MPS partition API (`chunks`, `max-chunks`, `shareable`) maps onto request/limit directly. |
| `dynamic` / `static` naming | Names the mechanism, not the promise. |
| A `limit` under `time-slicing` | MPS offers no cap on time-slice utilization, so a limit cannot be enforced. Accepting and ignoring it would hide intent. |
| One percentage unit for both modes (earlier draft) | `sm-sharing` would need rounding to chunks and a chunk count anyway, and the same percentage would apply differently on GPUs with different chunk counts. Chunks are what MPS partitions in. A layer above KAI can translate percentages to chunks. |
| SM count as the unit | Exposes hardware structure through a unit that means nothing under `time-slicing`; chunks are MPS's own unit. |
| Rounding to nearest (`time-slicing`) | Can break the promise by half a step. |
| Rounding `time-slicing` down | A small request can become zero steps, which violates the user's intent. |
| Chunk count on the pod instead of a share (`time-slicing`) | Hardware-specific; a share reads the same on any GPU model. |
| KAI rounds a percentage to chunks from a published count and writes a `.gpu-compute.granted` share (earlier draft) | Put hardware granularity and a binder-owned key in the scheduler for `sm-sharing`, and broke on nodes with mixed GPU models. Superseded: `sm-sharing` is now requested in chunks directly, so there is nothing to round. |
| Charging quota `max(memory, compute)` | Changes quota semantics for an Alpha; compute quota is planned as its own resource. |
| Charging `limit` in the ledger | Burst is opportunistic and reclaimable; charging it would strand capacity and make Burstable equal to Guaranteed. |
| Enforcing a memory:compute ratio in KAI | Out of scope; admins can do it with native policy. |
| Charging memory-only pods compute equal to their memory share | Changes how many memory-only pods fit next to compute pods, which breaks "unchanged". |
| Segregating memory-only and compute pods on separate GPUs | Worst fragmentation. |
| Rejecting memory-only pods under `sm-sharing` | Breaks existing `sm-sharing` users. Memory-only pods stay valid as BestEffort. |
| A KAI Alpha switch (feature gate or Config/Helm field), default off | `NvFractions` mode and the compute condition already gate the feature. KAI defines no feature gates of its own today, and a second switch would have to be kept aligned with gpu-fractioning. |
| KAI compares CUDA/driver version labels against thresholds | Puts gpu-fractioning's support matrix in the scheduler; every threshold change would need a KAI release. |
| One "supported" threshold at CUDA 13.5 | Drops memory fractions on every node not yet upgraded for compute. |
| Compute capability node labels, one per mode or per row | One compute condition already implies every mode. |
| A single tiered `Ready` condition (`none` / `memory` / `full` as the reason) | Ambiguous as capabilities grow, and each new capability extends one enum. Separate conditions let each capability evolve on its own. |
| Per-node CRD for capability | New CRD, informer and RBAC for a few scalars per node. |
| DRA ResourceSlice attributes for capability | Pulls in DRA, which is out of scope. |
| Synchronous query to gpu-fractioning | The scheduler session cannot do network I/O. |
| Validating co-location at admission | Not a property of a single submission. |
| Pod-level shorthand keys | The mode is per-container only; can be added later. |
| A compute amount above one device (`1.5`, or more chunks than a GPU has) | Splits an amount across GPUs unevenly, which breaks the per-GPU ledger and raises how `applied` is reported. `gpu-fraction-num-devices` covers the need with equal amounts. |
| Defaulting a missing memory fraction to a whole GPU | Ambiguous, and hogs the device. Can be added later without invalidating workloads. |
| Defaulting `request` to `limit` when only `limit` is set (Kubernetes behaviour) | Hides an unset floor; the user is asked to state the request. Can be relaxed later without invalidating workloads. |

## Open questions

1. **Time-slicing rounding overflow (gpu-fractioning).** KAI admits shares summing to at most `1`, but rounding up can need more steps than the GPU has. gpu-fractioning has to choose how to close this, for example: a granularity fine enough that the overflow cannot happen in practice; letting the last request on a GPU absorb the remainder; or a cluster-wide step, validated at admission, that requests must be multiples of. Until then the overflowing container fails at creation with a clear error. `sm-sharing` is not affected: chunks are integers accounted against the published count.
2. **MPS mapping of Burstable and `shareable`.** MPS lends SMs only from shareable partitions with no clients attached, and bursting needs `max-chunks`. A container cannot borrow idle SMs from a partition that still has a client. Confirm with the MPS team that this gives what Burstable promises, why a Burstable container requires `shareable=true`, and the guarantee a borrowing partition keeps. The `shareable` flag and `max-chunks` have no release stated in the public docs; the compute condition assumes r620.
3. **MIG.** Confirm that MIG-enabled GPUs are invisible to fractions and that `mpsd` never advertises them.
4. **Time-slicing semantics.** The `time-slicing` request is a share of the time window, but MPS documents its timeslice percentage as controlling length, not guaranteeing utilization. Decide whether the API promises a floor or a weight, which lower-level API fixes the period, and whether it should be documented to users. The statement that no cap is possible under `time-slicing` comes from the design meeting and is not in the public MPS documentation; confirm it with the MPS team.
5. **Named owner** for the gpu-fractioning work.
6. **`applied` on a multi-device container.** It is one value per container. If the steps differ across the devices (mixed GPU models), gpu-fractioning has to define it, for example as the minimum.
7. **Chunk count on the node.** gpu-fractioning publishes the chunk count per GPU (MPS reports it) and KAI reads it as the `sm-sharing` capacity. Where and how to annotate the node is undecided (to be agreed between the gpu-fractioning owner and the KAI design owner), as is behaviour on a node with GPUs of different chunk counts.
8. **Key prefix.** `gpu-compute.*`, matching the existing `.gpu-compute.mode`, or `compute.*`. The latter would sit apart from `mode` unless `mode` is renamed too, which breaks existing users. To be debated.
9. **Memory-only pods next to compute pods in `sm-sharing`.** A memory-only pod today gets `1/n` of the GPU (n = pods requesting a fraction), which is undefined beside Guaranteed partitions. Separating the two kinds on a GPU would block gradual adoption. The direction is that memory-only pods get the leftover chunks, split among them. That needs gpu-fractioning to resize them as compute pods arrive and leave, which MPS does not support live. Feasibility and alternatives are to be discussed.
10. **Bound on a request-only Burstable.** The design maps `request` alone to an unbounded burst (`max-chunks=unlimited`). Confirm that is the wanted default.
11. **Rounding policy.** Whether time-slicing rounding should be configurable, as raised in the meeting.

## Implementation breakdown

Each item becomes a sub-issue of #2191 and is independently mergeable, in order:

0. **Preparatory release:** scheduler-side parsing ignores unknown `nvidia.com/container.` suffixes (admission stays strict). Ships at least one release before compute keys are accepted.
1. **api module:** annotation constants, mode-dependent parsing (chunks and shares), request / limit / shareable validation rules; tag and `go.mod` bump.
2. **Admission:** wire the new rules, immutable keys, rejection in `gpusharing` mode.
3. **Scheduler:** capability filter, chunk-count input, compute ledger, fit errors.
4. **gpu-fractioning:** CUDA version discovery and the new compute condition (`Ready` is unchanged), chunk count per GPU on the node, reading the request keys, mapping them to MPS partitions (`sm-sharing`) and weighted time-slicing (`time-slicing`), rounding and `.gpu-compute.applied` for `time-slicing` (separate repository).
5. **Docs:** a "Compute fractions" section in `docs/gpu-sharing/nv-fraction`. It is marked Alpha and states the known limitation: resizing is not supported.
6. **E2E:** see the test plan.

## Test plan

- **Unit (api module):** parsing of chunks and fixed-point shares (`0.29` is exactly `290` units), every admission rule, and every QoS combination (Guaranteed, both Burstable forms, limit-only, request above limit, `shareable=false` on Burstable, `shareable` alone, limit under `time-slicing`).
- **Unit (scheduler):** ledger add/remove/release/rollback in chunks and in shares; fit with mixed Guaranteed, Burstable and memory-only pods summing to exactly the capacity; the capability filter and a missing chunk count.
- **Scheduler action tests** with fake nodes carrying each condition combination and a chunk count (`pkg/scheduler/test_utils/nodes_fake`).
- **Admission:** compute keys immutable after creation, `.gpu-compute.applied` accepted and exempt, `1.0` and above rejected under `time-slicing`, `shareable` ignored under `time-slicing`.
- **gpu-fractioning:** the support matrix: each CUDA × driver combination for each of the two conditions; the mapping of each row to an MPS partition or timeslice.
- **E2E:** the three node states are simulated (`Ready=False`; `Ready=True` without the compute condition; both `True`) with a chunk count on the node. The conditions are stamped on simulated nodes (as `stampNvFractionsNodes` in `test/e2e/scale/kwok_fraction_scenarios.go` stamps the condition today), covering placement, rejection and pending reasons. Enforcement itself is covered by gpu-fractioning's own tests on real GPUs.

## Appendix: required from gpu-fractioning

What gpu-fractioning has to deliver for every compute API in KAI to work. Details are in [Capability discovery](#capability-discovery) and the [gpu-fractioning contract](#gpu-fractioning-contract); tracking is in [gpu-fractioning#163](https://github.com/kai-scheduler/gpu-fractioning/issues/163).

### Deliverables

| # | Deliverable | Component | KAI depends on it for |
|---|---|---|---|
| 1 | **CUDA version discovery.** `mpsd` reads the CUDA driver version (it is read nowhere today) and publishes it as `gpu-fractioning.kai.scheduler/cuda-driver-version`. | `mpsd` | Row 2: the compute condition cannot be evaluated without it. |
| 2 | **Compute condition** (working name `gpu-fractioning.nvidia.com/ComputeReady`): `True` only at CUDA ≥ 13.5, driver ≥ r620, no MIG, and only when every guarantee in row 4 holds. Otherwise `False` with a reason. | operator | The scheduler node filter. A missing condition means not capable. |
| 3 | **Chunk count per GPU on the node**, published once. GPUs within a node are homogeneous. Location and format: [open question 7](#open-questions). | `mpsd` | The `sm-sharing` ledger capacity. No chunk count, no `sm-sharing` compute pods on the node. |
| 4 | **Enforce the keys** at container creation, from `.gpu-compute.mode`, `.request`, `.limit` and `.shareable`: `sm-sharing` as an MPS SM partition, `time-slicing` as one MPS server per container with a timeslice share. Mapping in the [guarantees table](#kai--gpu-fractioning-api). | `fractiond` | Every request / limit / QoS combination KAI admits. |
| 5 | **Fail closed.** A request that cannot be honoured fails the container's creation; it never runs with a weaker guarantee. | `fractiond` | The ledger assumes an admitted pod either gets its request or does not run. |
| 6 | **Round `time-slicing` shares up** to the MPS step and write `.gpu-compute.applied` on the pod (3 decimals). Needs `patch` on pods for the node's pods. `sm-sharing` writes nothing. | `fractiond`, chart RBAC | User visibility only. KAI ignores `applied`, and admission accepts it. |
| 7 | **Gauge `gpu_compute_allocated_portion`**, one series per shared GPU. Name and labels are gpu-fractioning's to define. | `metricsd` | Observability only. KAI exposes none. |

### Behaviours to guarantee

- **Request is a floor.** Each container always has access to its chunks (`sm-sharing`) or its time-slice share (`time-slicing`), whatever else runs on the GPU, including BestEffort and memory-only containers.
- **Burst is reclaimable without the workload's cooperation.** A Burstable container may use idle SMs up to `limit` (or without bound for `request` alone). When the scheduler places a new request on that GPU, SMs are drained gracefully and returned. KAI never allocates burst, so this is the only thing that keeps the ledger honest.
- **Guaranteed does not burst.** `request == limit` means no more than the chunks requested.
- **`shareable`** is passed to the partition under `sm-sharing`, and ignored under `time-slicing`.
- **No compute key** means BestEffort, as today.

### What KAI guarantees in return

- Admission rejects invalid forms, so fractiond only sees combinations from the [valid combinations](#valid-combinations) table.
- Compute keys are immutable from pod creation (except `.applied`), so scheduler and runtime read the same value for the pod's lifetime.
- Placement keeps the sum of requests on a GPU at most its capacity: whole chunks of the published count under `sm-sharing`, a total of `1` under `time-slicing`.
- A compute pod is placed only on a node with `Ready=True` and the compute condition `True`.
- KAI writes nothing new on the pod: the binder still writes only `.gpu-memory.request` and `.gpus.devices`.

### Blocking questions

Decisions that gate the deliverables above:

| Question | Blocks |
|---|---|
| [2](#open-questions), [10](#open-questions): MPS burst and `shareable` semantics, default bound for `request` alone | Row 4 (`sm-sharing`) |
| [4](#open-questions): `time-slicing` floor or weight, and the no-cap claim | Row 4 (`time-slicing`) |
| [1](#open-questions): rounding overflow under `time-slicing` | Row 6 |
| [7](#open-questions): chunk-count location | Row 3, and the KAI scheduler change that reads it |
| [9](#open-questions): memory-only pods beside compute pods | The "request is a floor" behaviour for memory-only neighbours |
| [5](#open-questions): named owner | All |

### Release ordering

KAI's compute path is inert until gpu-fractioning publishes the compute condition, because a missing condition means not capable. gpu-fractioning can therefore ship rows 1-3 ahead of KAI; the KAI release that accepts compute keys needs rows 1-4 available on at least one node pool to be usable end to end.
