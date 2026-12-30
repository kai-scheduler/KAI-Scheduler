# sources: where each queue number comes from

Every number in the audit has one source. Name the source next to the number in the report. If a
source cannot be read, say so and leave the number out; never estimate it.

## 1. Queue CRD (always available, `kubectl` only)

Cluster-scoped, so it needs `get queues` at cluster level.

```bash
kubectl get queues -o json
```

Per queue, read:

| Field | Meaning |
|---|---|
| `.metadata.name` | queue id |
| `.spec.parentQueue` | parent; unset = top level. Build the tree from this. |
| `.status.childQueues` | children (a queue with none is a leaf; only leaves take jobs) |
| `.spec.priority` | surplus ordering |
| `.spec.resources.gpu.quota` | deserved |
| `.spec.resources.gpu.limit` | hard cap |
| `.spec.resources.gpu.overQuotaWeight` | surplus weight within a priority level |
| `.status.allocated["nvidia.com/gpu"]` | running now, **already includes child queues** |
| `.status.requested["nvidia.com/gpu"]` | running + pending, **already includes child queues** |
| `.status.allocatedNonPreemptible["nvidia.com/gpu"]` | non-preemptible part of allocated |

Rules:

- Values are Kubernetes quantities (int or string). GPU is in fractions (0.7 = 70% of a GPU), so
  parse them as quantities, not integers.
- A missing `.status.allocated` means nothing allocated (0), not unknown. `.status` itself can be
  `null` on a queue with no jobs (seen live); the `jq` below handles that with `//`.
- `limit`: `-1` = unlimited. `0` **or unset = 0 = nothing allocatable**. A missing field is not
  "no limit".
- `quota`: `-1` = unlimited. `0` or unset = no guaranteed GPUs.
- **Status key is the resource name, `nvidia.com/gpu`, not `gpu`** (seen live). `spec.resources`
  uses `gpu`; `status` does not. Reading `.status.allocated.gpu` silently returns nothing, which
  looks like "0 allocated" for every queue. Check the key is present before trusting a zero.
- Status is filled by the queue-controller and **lags** job changes (about a minute seen live).
  Metrics (`queue_allocated_gpus`) were current when status was still 0. If status and metrics
  disagree, prefer metrics and say so.
- Do not re-sum children into a parent's `allocated` / `requested`; the status already did.
  `quota` and `limit` are not rolled up by the status, so sum those yourself (any `-1` term makes
  the sum unlimited).

```bash
kubectl get queues -o json | jq -r '.items[] | [
  .metadata.name,
  (.spec.parentQueue // "-"),
  (.spec.resources.gpu.quota // "unset"),
  (.spec.resources.gpu.limit // "unset"),
  (.spec.resources.gpu.overQuotaWeight // "unset"),
  (.status.allocated["nvidia.com/gpu"] // "0"),
  (.status.requested["nvidia.com/gpu"] // "0")
] | @tsv'
```

This alone gives quota, limit, allocated and requested for the whole hierarchy. It is enough for
the starved / borrowing / at-limit / misconfigured-limit findings, but not for fair share or
historical usage.

## 1b. PodGroups (optional, for the hierarchy checks)

A PodGroup is KAI's unit of scheduling (one pod or a gang). `.spec.queue` is the only record of
which queue a job belongs to. Use it to find jobs attached to a non-leaf queue (never scheduled,
no verdict) or to a queue that does not exist.

```bash
kubectl get podgroups -A -o json | jq -r '.items[] | [.metadata.namespace, .metadata.name, .spec.queue] | @tsv'
```

Compare each queue name against the Queue list from section 1: has children (via
`.status.childQueues`, or any queue naming it as `parentQueue`) = non-leaf; absent = unknown.
Needs cluster-wide `get podgroups`. If denied, skip the check and say so. Do not use queue
`.status.requested` for this: a parent's value mixes its own jobs with its children's.

## 1c. Pods and nodes (optional, to confirm a pair)

```bash
kubectl get pods -A -o json > pods.json      # cluster-wide; large on a big cluster
kubectl get nodes -o json > nodes.json
```

Used only to answer: does the borrower run GPUs on a node the starved queue's pending pod may use?
A pod's queue is its PodGroup's `.spec.queue` (via the `pod-group-name` annotation), else its
`kai.scheduler/queue` label. From the pods: phase, `spec.nodeName`, GPU requests, `nodeSelector`,
required node affinity, tolerations. From the nodes: labels, taints, `spec.unschedulable`,
`status.allocatable`. Pass both (`--pods`/`--nodes`) or neither. Needs cluster-wide `get pods`
and `get nodes`; say so if it cannot run, and leave pairs unconfirmed.

## 2. Metrics (optional, richer)

The queue metrics come from **two different components**. Do not scrape one endpoint and expect
all of them.

| Metric | Served by |
|---|---|
| `queue_deserved_gpus` (= `spec...gpu.quota`, `-1` = unlimited) | queue-controller |
| `queue_allocated_gpus` | queue-controller |
| `queue_requested_gpus` (`requested - allocated` = pending demand) | queue-controller |
| `queue_limit_gpus` (`-1` = no limit) | queue-controller |
| `queue_fair_share_gpu` (per scheduling cycle) | scheduler |
| `queue_gpu_usage` | scheduler |

Caveats:

- `queue_gpu_usage` is **historical usage from the usage DB**, in whatever units that DB uses (device
  count or cost units). It is not current allocation. For "right now", use `queue_allocated_gpus`
  or `.status.allocated`. It is empty when no usage DB is configured.
- `queue_deserved_gpus` is the quota, not the fair share.
- Labels: `queue_name`, `queue_metadata_name`, `queue_display_name`. Join on `queue_metadata_name`.
- Full list and labels: `docs/metrics/METRICS.md`.

Finding the endpoints: names and ports are install-specific (the metrics port is configurable in
the operator config), so discover them instead of assuming:

```bash
kubectl get svc -A | grep -i kai          # queue-controller and scheduler services
```

Observed on a Run:ai-packaged install (namespace `runai`): services `queue-controller` (port 8080)
and `runai-scheduler-default` (8080, headless, so port-forward to the pod). Both serve plain HTTP
`/metrics` on 8080. A stock KAI install names them from the operator code: the queue-controller
Service is `queue-controller`, and the scheduler Service is `<schedulerName>-<shard>` (for the
defaults, `kai-scheduler-default`; the Run:ai install above uses `runai-scheduler`, hence
`runai-scheduler-default`). The operator sets the
queue-controller address from `--metrics-listen-address` and the scheduler from `--listen-address`
(`pkg/operator/operands/...`).

**The metric name prefix is install-specific.** That install exposes `runai_queue_allocated_gpus`,
not `queue_allocated_gpus`. Match on the suffix (`grep -E "queue_(deserved|allocated|...)"`), do
not hardcode the prefix.

Labels also differ by component. The queue-controller series carry extra labels
(`department`, `nodepool`, `project`, ...). On the scheduler series `queue_name` is the
**display name**, not the Queue's `metadata.name`. Always join on `queue_metadata_name`.

When a queue has `quota: -1`, `*_deserved_gpus` shows `-1`: filter it out before doing arithmetic.

```bash
kubectl -n <ns> port-forward svc/<queue-controller-svc> 18081:8080 &   # then: curl -s localhost:18081/metrics
kubectl -n <ns> port-forward pod/<scheduler-pod> 18082:8080 &          # stop both when done
```

If the cluster runs Prometheus, prefer querying it:

```promql
queue_allocated_gpus{queue_metadata_name="<q>"}
queue_fair_share_gpu{queue_metadata_name="<q>"}
avg_over_time(queue_gpu_usage{queue_metadata_name="<q>"}[24h])   # only if a usage DB is configured;
                                                                  # device counts or cost units: check
```

Filter out `-1` from `queue_deserved_gpus` and `queue_limit_gpus` before doing any arithmetic.

## 3. Scheduler log (fair-share fallback)

When no metrics endpoint is reachable, fair share is in the scheduler log at default verbosity
(`-v=3`): `Resource division result for queue <name>` prints deserved / requested / maxAllowed /
allocated / historicalUsage / fairShare per resource, recomputed every cycle. The same `sessionID`
means the same cycle; take the latest. See
`.agents/skills/kai-pending/references/fair-share.md` for how to read it.

Find the scheduler deployment with `kubectl -n <kai namespace> get deploy` (names are
install-specific). `kubectl logs` keeps only recent lines.

## 4. Reclaim evidence

There is no per-queue reclaim metric (checked the scheduler's registered metrics). What exists
(`docs/metrics/METRICS.md`): `total_preemption_attempts`, `pod_group_evicted_pods_total`,
`pod_group_eviction_events_total` (labelled by podgroup/nodepool/action, **not** by queue). Reclaim
pressure for a queue is therefore derived from the gaps between allocated, deserved and fair share,
not read from a metric. Evictions leave `Evict` events on the victim PodGroup that name the
beneficiary.

## 5. RBAC and what to say when blocked

| Needed for | Permission |
|---|---|
| Queue spec/status | cluster-scoped `get`/`list` on `queues` |
| Metrics | network access to the metrics services, or Prometheus |
| Scheduler log | read pods/logs in the scheduler namespace |
| Non-leaf / unknown-queue check | cluster-wide `get`/`list` on `podgroups` (optional) |

Lacking one: report which source is unreadable and which findings are therefore missing
("fair share unavailable: no metrics endpoint and no log access"). Do not fill the gap with a guess.

## 6. Source per finding

| Finding | Needs | Works with kubectl only? |
|---|---|---|
| Borrowing (`allocated > quota`) | quota, allocated | yes |
| Starved (unmet demand below entitlement) | requested, allocated, quota | yes (uses quota; fair share refines it) |
| At limit / misconfigured limit | limit, allocated, requested | yes |
| Unbounded queue (`-1`) | quota, limit | yes |
| Idle-quota candidate | quota, allocated, usage over a window | partly: instant `allocated/quota` only; real utilisation needs `queue_gpu_usage` |
| Fair-share gap | fair share | no: metrics or scheduler log |
| Confirmed pair | PodGroup verdict, pods, nodes | no: needs cluster-wide `get pods` and `get nodes` |
