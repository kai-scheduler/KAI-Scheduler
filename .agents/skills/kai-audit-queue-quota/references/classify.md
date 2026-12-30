# classify: turn queue numbers into findings

Inputs come from [sources.md](sources.md). All figures are GPUs, one snapshot (state its timestamp).

## 0. Prepare

Per queue `q`: `quota`, `limit`, `alloc`, `req`, `parent`, `isLeaf`; optional `fair`, `usage`.

1. Parse quantities. Missing `status.allocated` / `status.requested` = 0.
2. `-1` is a marker, not a number. Mark `quota == -1` as **unbounded**, `limit == -1` as **uncapped**.
   Never subtract, divide or sum a `-1`.
3. Missing `limit` = 0 (nothing allocatable). Missing `quota` = 0.
4. Parent `alloc` / `req` are already rolled up by the status: use them, do not re-sum children.
   For parent `quota` / `limit`, sum the children yourself (any `-1` makes the sum `-1`).

Exclude **orphans** (`parentQueue` names a queue that does not exist) from every finding below
except the hierarchy checks in section 7; their numbers are not meaningful until the parent exists.

Classify **leaf queues** for the pairing. Check **every** queue (parents too) for hierarchy
checks in section 7.

## 1. Borrowing

`quota` finite and `alloc > quota`.

`borrowDelta = alloc - quota`

Check how much of `alloc` is **non-preemptible** (`status.allocatedNonPreemptible`): non-preemptible
GPUs cannot be reclaimed, so reclaimable borrowing is only the preemptible part. Report both.

This is over-quota use of capacity nobody else needed, or that others could not take. Say "borrowing",
not "violating": borrowing is normal. It becomes a fairness issue only when paired with a starved
queue (section 3).

## 2. Starved

A queue is starved when it has demand it cannot get while sitting below what it is owed.

- **Below quota** (kubectl only): `req > alloc` and `alloc < quota` (finite quota).
  `starveDelta = min(quota, req) - alloc`
- **Below fair share** (needs `fair`): `req > alloc` and `alloc < fair`.
  `starveDelta = min(fair, req) - alloc`. Report this as a second, weaker tier, since fair share
  fluctuates every cycle.

Do not call a queue starved when:

- `req <= alloc` (no unmet demand: idle, not starved);
- `limit` blocks it (section 4);
- `quota == -1` (unbounded, section 5).

`req > limit` with `alloc` still below `limit` is not "at limit": the queue can still grow, so it is
not flagged in section 4 and can still be starved here.

Why `min(quota, req)`: a queue that asked for 4 of its 16 GPUs and has 4 is satisfied.

## 3. Pair starved with borrowing

Reclaim moves GPUs within the hierarchy, so pair by closeness.

1. Candidates: starved leaves (with `starveDelta > 0`) and borrowing leaves (`borrowDelta > 0`).
   A queue can be both (borrowing over quota yet below fair share). Never pair a queue with itself:
   it cannot reclaim from itself, so skip it when choosing its borrower.
2. Order starved queues by `starveDelta` descending.
3. For each starved queue, look for borrowers under the nearest common ancestor first: siblings,
   then cousins, then anything under the root. Take the borrower with the largest remaining
   `borrowDelta`.
4. `pairDelta = min(starveDelta_remaining, borrowDelta_remaining)`. Subtract from both. Repeat until
   one side is exhausted.
5. Leftovers: starved with no borrower = capacity is simply short or held by non-reclaimable
   work (non-preemptible, in-quota). Borrower with no starved partner = harmless borrowing.
   Report both lists.

Print the shared ancestor. Pairs that only meet at the root are weaker evidence than siblings.

### Confirm each pair before calling it a fairness problem

A pair is only a **candidate**. The numbers line up whenever one queue has unmet demand and another
is over quota, even if the two are unrelated. Seen live: a queue asked for a 9-GPU pod on 8-GPU
nodes, sat Pending, and was "paired" with an unrelated borrower.

For each starved queue, read the scheduling verdict of its largest pending PodGroup (find it by
`.spec.queue`; the verdict is in `.status.schedulingConditions[].reasons[]`, see `kai-pending`).

- `NonPreemptibleOverQuota`, `OverLimit`, `QueueDoesNotExist` -> typed queue rules, not capacity
  held by a borrower. Report as "blocked by its own queue settings", not paired.
- `PodSchedulingErrors` with a per-node `capacity` below the request -> the workload cannot fit any
  node. Not paired.
- `PodSchedulingErrors` that only says `didn't match Pod's node affinity/selector` -> the pod's own
  placement rule excludes the nodes, even if GPUs are free. Not paired. Seen live on stock KAI: a
  1-GPU pod sat Pending with one GPU free, and the pair named an unrelated borrower.
- `PodSchedulingErrors` that says both affinity/selector and `didn't have enough resources: GPUs`
  (mixed) -> GPUs are short only on the nodes the pod may use, or not at all there. Keep as an
  **unconfirmed candidate** and say the affinity rule is part of the cause.
- `PodSchedulingErrors` with only a GPU shortage -> GPUs are short, but the verdict does not say who
  holds them. Keep as an **unconfirmed candidate**.
- No pending PodGroup, or verdict unreadable -> keep as **unconfirmed candidate** and say why.

**Confirm a borrower only with evidence that it holds GPUs the pending workload could use**: the
borrower's pods run on nodes that the pending pod's `nodeSelector`/affinity allows and that the pod
would fit on once those GPUs are freed. A PodGroup verdict alone never shows this, so without
pod placement the script reports every capacity pair as unconfirmed.

With `--pods` and `--nodes` (or `--placement`) the script checks it: it takes the starved queue's
largest pending GPU pod, finds the nodes that pod could use (right `nodeSelector` and required node
affinity, no taint it does not tolerate, not cordoned, enough GPUs), and confirms the pair only if
the borrower has running GPU pods on one of them. Otherwise it stays unconfirmed and says why: the
borrower's GPUs are elsewhere, no pending pod was found, or a placement rule could not be
evaluated (`matchFields`, `Gt`/`Lt` operators; it does not guess). A pair across different roots is
never confirmed. Preemptibility and `reclaimMinRuntime` are not checked, so "confirmed" means the
borrower holds usable GPUs, not that reclaim will succeed.

A PodGroup can carry several reasons at once (e.g. `NonPreemptibleOverQuota` plus a node-fit
`PodSchedulingErrors`). A typed queue-settings reason wins: the queue rule stops the job before
capacity matters, so it is "blocked", not paired. List every reason seen.

Pairs that share no ancestor are weaker still: reclaim moves GPUs within a hierarchy, so say that
the two queues only meet at the root or not at all.

A pair that does not clear is not always a fairness bug: a queue's `reclaimMinRuntime` /
`preemptMinRuntime` (Queue spec) protects running jobs from reclaim for that long, so a borrower can
keep GPUs while a queue sits starved. Check the borrower queue's spec before blaming the scheduler.

Persistence is a hint too: if the starved demand and the borrowing both stay unchanged across
several minutes, something other than the borrower is blocking it. Re-check before reporting.

Caveat: `priority` and `overQuotaWeight` decide how *surplus* is shared; they do not create quota.
A queue with a low weight can be below its expectation without any rule being broken. Say so
instead of declaring a violation.

## 4. Limits

- **At limit**: `limit` finite, `limit > 0`, `alloc >= limit` and `req > alloc`. Blocked by its
  cap, not by fairness. Do **not** pair it as starved. Suggest raising `limit` or waiting.
- **Misconfigured limit**: `limit` unset or `0` and `req > 0`. Nothing can be allocated, jobs pend
  with `OverLimit`. Report as misconfiguration, not starvation. Suggest `limit: -1` or a real cap.

## 5. Unbounded queues (`quota == -1`)

Entitled to everything. List separately with `alloc` and `req`. Never starved, never borrowing,
never a pair member. Warn that it can crowd out finite-quota siblings.

Reclaim (read from `pkg/scheduler/plugins/proportion/reclaimable/`): the two default strategies,
`MaintainFairShareStrategy` and `GuaranteeDeservedQuotaStrategy`, compare quantities with `-1`
treated as larger than any finite number. An unlimited-quota queue is therefore never over its
allocatable share or its deserved quota, so these strategies do not reclaim from it. The one
exception is `queuePriorityInQuotaReclaim` (off by default): a strictly higher-priority reclaimer
that stays within its own quota can reclaim even from an in-quota queue. So say "not reclaimable
by fair share or quota reclaim", not "immune". This is from reading the code, not a live test.

## 6. Idle quota

Quota held but unused, so the admin can recover it by lowering `quota`.

A leaf is an idle-quota candidate when all hold (defaults, overridable by the user):

- `quota >= 1` GPU;
- `req <= alloc` (no pending demand);
- utilisation `< 10%`, where utilisation is `usage / quota` over a window **only if the usage series
  is known to be in GPU device counts**, else instantaneous `alloc / quota` (label it
  "instantaneous").

`queue_gpu_usage` is in whatever units the configured usage DB uses: device counts **or cost
units** (`docs/metrics/METRICS.md`). Dividing cost units by a GPU quota gives a meaningless
number, so check the units first. If they are unknown or cost units, report the historical figure
as **unavailable**, do not divide, and label every allocation-based figure "instantaneous".

`idleGPUs = quota - alloc` (or `quota - averageUsage` with a GPU-count window). Rank by `idleGPUs`.

Important: unused quota is already lent to other queues as over-quota, which is why it shows up
as someone else's borrowing. So "reclaim" here usually means *lower the idle queue's quota* so the
borrower's use becomes guaranteed, or accept the borrowing. Say which. Instantaneous numbers can
catch a queue between jobs, so recommend confirming over a longer window before cutting quota.

## 7. Hierarchy checks (walk every queue)

- **Non-leaf with jobs**: jobs attached to a non-leaf queue are skipped by the scheduler
  (`actions/utils/input_jobs.go:66`, `job_order_by_queue.go:102`) and get no verdict. Find with
  PodGroups whose `.spec.queue` names a queue that has children (see sources.md section 1b).
  Optional check: needs cluster-wide `get podgroups`; say so if it cannot run.
- **Unknown queue**: a PodGroup whose `.spec.queue` names no existing queue is never scheduled
  (PodGroup CRD description). Same listing finds these.
- **Over-committed parent**: sum of children `quota` > parent `quota` (parent finite). Report that
  child quotas exceed the parent's, with both numbers. This is a supported setup: KAI admits an
  oversubscribing child and only warns, so do not infer a bypassed or disabled webhook.
- **Parent limit below children**: a child's `limit` larger than the parent's can never be reached.
- **Orphans**: `parentQueue` names a queue that does not exist.

## 8. Worked example

| Queue | Parent | quota | limit | alloc | req |
|---|---|---|---|---|---|
| team-a | root | 16 | -1 | 4 | 16 |
| batch | root | 4 | -1 | 22 | 30 |
| archive | root | 9 | -1 | 0.3 | 0.3 |

- team-a: starved, `starveDelta = min(16,16) - 4 = 12`.
- batch: borrowing, `borrowDelta = 22 - 4 = 18`.
- pair: team-a <- batch, shared ancestor `root`, `pairDelta = min(12, 18) = 12`. batch has 6
  left over.
- archive: idle candidate, `idleGPUs = 9 - 0.3 = 8.7`, utilisation ~3%.

Matches the issue's example: "team-a starved (allocated 4 / deserved 16) while batch borrows
18 over-quota. archive holds 9 GPUs at ~3% usage."

## 9. Things to state in every report

- Snapshot time and the source of each number.
- Whether fair share was available. If not, starvation is "below quota" only.
- Idle-quota figures are instantaneous unless a usage window in GPU device counts was used. Say
  when history was available but its units were unknown.
- Findings are observations. Nothing is applied; the admin changes Queue specs.
