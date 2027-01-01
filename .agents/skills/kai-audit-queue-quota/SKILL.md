---
name: kai-audit-queue-quota
description: Use when a KAI-Scheduler admin asks who is over-quota, borrowing or starved across the whole queue hierarchy, where fairness is being bent, or where idle quota can be recovered. Walks every Queue, pairs starved queues with borrowing ones using GPU counts, and flags idle quota, limit misconfiguration and unbounded queues. Read-only.
license: MIT
compatibility: Requires kubectl with cluster-scoped read on queues, and python3 for the helper script. Metrics endpoint or scheduler log access optional.
metadata:
  author: KAI Scheduler maintainers
  version: "1.0"
---

# KAI: audit queue quota across the hierarchy

Admin fairness audit: across **all** queues, who is borrowing, who is starved, and which quota
sits idle. Everything is in whole-cluster GPU counts. This skill only reads; it never edits a
Queue. It recommends, the admin applies.

When a step points to a `references/` file, read it and follow it before running anything else -
the procedure lives there, not here.

## When NOT to use

- One queue's own standing or "why does my peer get more" -> `kai-explain-queue-fairshare`.
- One workload stuck Pending -> `kai-pending`.
- A live snapshot of queued/pending jobs -> not covered here.

## 1. Read the queues

Fetch the whole hierarchy with cluster-scoped `kubectl get queues -o json` and the GPU fields
listed in [sources](references/sources.md) section 1. Note the time.

Stop and say so if you cannot list queues (RBAC) - nothing else here works without it.

Traps, all detailed in sources/classify:

- `-1` is "unlimited", not a number. Never subtract or sum it.
- An **unset** `limit` is `0`: nothing is allocatable. It is not "no limit".
- Parent `status.allocated` / `requested` already include their children; do not add children again.
- Values are Kubernetes quantities and GPU can be fractional.

## 2. Add optional sources

- Fair share and historical usage are **not** on the Queue. They come from scheduler metrics or the
  scheduler log -> [sources](references/sources.md) sections 2-3.
- Queue metrics are split across the queue-controller and the scheduler; `queue_gpu_usage` is
  historical usage, not current allocation, and may be in cost units rather than GPUs. Pass it to
  the script only when you know it is in device counts (`--usage-in-gpus`).
- PodGroups (optional) find jobs sitting on a non-leaf or missing queue -> sources section 1b.
- Pods and nodes (optional) let a pair be **confirmed**: they show where the borrower's pods run
  and which nodes the pending pod may use -> sources section 1c. Without them every pair stays
  unconfirmed.

When to read them: skip fair share for a plain "who is over/under quota" answer (quota-based
findings are enough). Read it when the admin asks why a queue gets less than expected, or when a
pair does not clear, since fair share is what the scheduler actually divides.

If a source is unreadable, record that and continue. Never fill a gap with an estimate.

## 3. Classify

Run the helper, which implements classify.md exactly and does the arithmetic and pair
confirmation for you (read-only, uses `kubectl`). Run it **from this skill's directory** (the one
containing this file), or give `scripts/audit.py` by absolute path:

```bash
python3 scripts/audit.py                       # live cluster
python3 scripts/audit.py --usage usage.json --usage-in-gpus --fair fair.json   # {"<queue>": GPUs}
python3 scripts/audit.py --queues q.json --podgroups pg.json   # from saved `kubectl get ... -o json`
python3 scripts/audit.py --pods pods.json --nodes nodes.json    # confirm pairs from pod placement
python3 scripts/audit.py --placement                            # same, reading pods and nodes live
```

Prefer it over computing by hand. Its text output starts with a per-queue table (quota, limit,
allocated, requested), then the findings; add `--json` for the same data as JSON. You still read
[classify](references/classify.md) to explain the findings.

Follow [classify](references/classify.md): prepare the numbers, then find

1. borrowing queues (`allocated > quota`);
2. starved queues (unmet demand below quota, and below fair share if available);
3. starved <-> borrowing pairs under the nearest shared ancestor, with GPU deltas - then
   **check each pair** against the starved queue's pending PodGroup verdict. A starved queue
   blocked by its own settings, node fit or node affinity is not a fairness problem (classify, section 3);
4. queues blocked by `limit`, and queues with a misconfigured (unset/0) limit - **not** starved;
5. unbounded queues (`quota: -1`) - listed separately, never paired;
6. idle-quota candidates (quota held, no demand, low use);
7. hierarchy problems (non-leaf with jobs, unknown queue, over-committed parent, orphans).

## 4. Report

Use this order:

1. **Verdict**, one line.
2. **Starved <-> borrowing pairs**: starved queue, borrowing queue, shared ancestor, GPU delta.
3. **Idle-quota candidates**: queue, quota, allocated, utilisation, GPUs idle.
4. **Other findings**: at-limit, misconfigured limit, unbounded queues, hierarchy problems.
5. **Sources and gaps**: what each number came from, snapshot time, what could not be read.
6. **Suggested actions**: guidance only.

Say "borrowing", not "violation": borrowing is normal and only matters when a queue is starved.
`priority` and `overQuotaWeight` shape the split of surplus, so a low share from a low weight is
not a broken rule. Idle-quota figures are instantaneous unless a usage window in GPU counts was available; say
which. Unused quota is already lent out, so "reclaim" usually means lowering the idle queue's
quota or accepting the borrowing.

## RBAC

Needs cluster-scoped `get`/`list` on `queues`. Optional: `podgroups` cluster-wide, network access to
the metrics services, and read on the scheduler's logs. Lack one -> name the missing finding and
say why; don't guess.
