# Kueue MultiKueue + KAI POC: context and proposal

This file hands off the design discussion for a MultiKueue + KAI integration POC to an agent working in this KAI worktree.
It states what was decided, why, and what is still open.
Facts about Kueue were checked against the Kueue source (main, December 2026); facts about KAI were checked against this worktree.

## Goal

Build a coherent multi-cluster scheduling system with Kueue MultiKueue and KAI that minimizes preemptions and bad placements.
The POC demonstrates integration "option 3": every worker cluster dry-runs each job against KAI, and the manager cluster picks the worker using those verdicts.
It is measured against MultiKueue's default dispatch on the same jobs and clusters.

Related documents (Claude Docs, owner's account):

- Demo proposal (the source for this file): https://claude.ai/artifact/BNVS97kppnmcBuxojpxzaf
- Team primer on MultiKueue admission, with an animation: https://claude.ai/artifact/RDDfZ6aEwM1EpjDT9h5jgN
- Earlier POC doc (superseded): https://claude.ai/artifact/Uaic86j43hkdN8GhuB5hmY

## How Kueue and MultiKueue work (what the design relies on)

### Kueue

- Kueue admits `Workload` objects, one per job, by quota in a `ClusterQueue`. It never binds pods; the scheduler (KAI) does.
- A job is suspended until its Workload is admitted. Admitted means quota reserved and every admission check `Ready`.
- Admission check states: `Pending` (wait, quota stays reserved, no timeout), `Ready`, `Retry` (release quota, requeue, optional `requeueAfterSeconds`), `Rejected` (deactivate). A check can also set `podSetUpdates` (labels, annotations, node selectors, tolerations added to the pods at start).
- Kueue preemption is quota-only. It removes candidates from an in-memory snapshot until the quota fits (`pkg/scheduler/preemption/preemption.go`, `workloadFits` = quota fit, plus topology fit only under TAS). It never checks that the preemptor's pods fit on nodes. Victims may be evicted and the preemptor still not be placeable.
- `ClusterQueue.spec.preemption.withinClusterQueue` defaults to `Never`.
- The Workload's pod sets are a prediction of the pods. Admission webhooks and controllers that change pods at creation are invisible to anything that reads only the Workload. This is an accepted limitation of the POC.

### MultiKueue

- A manager cluster runs Kueue with a MultiKueue admission check on its ClusterQueue. Workers run normal Kueue. The manager reaches each worker with a kubeconfig secret (`MultiKueueCluster`).
- Dispatch copies only the `Workload` to the nominated workers (`cloneForCreate`, `pkg/controller/admissionchecks/multikueue/workload.go`). The copy carries labels and annotations from creation time (`CloneObjectMetaForCreation`); later syncs compare and update the spec only.
- The winner is the first copy to reach `Admitted` on its worker (`bestMatchByCondition`, earliest transition time). The manager does not choose.
- `reconcileAdmittingRemote` first deletes every other copy, then creates the Job on the winner (`SyncJob`), labelled with the admitted copy's name. The manager Workload's `status.clusterName` is then set and is immutable.
- So a losing worker never has a Job or pods, and KAI never sees the losing copies. What can still happen on a losing worker before the decision: Kueue quota preemption, and side effects of that worker's own admission checks.
- The manager's own Job stays suspended and mirrors the remote Job's status.

### Dispatchers (`multiKueue.dispatcherName` in the manager's Kueue config)

- `AllAtOnce` (default): every worker gets a copy.
- `Incremental`: 3 workers (configurable step size) per 5-minute round, alphabetical or config order (`MultiKueueIncrementalDispatcherRespectConfigOrder`).
- External: a custom controller writes `status.nominatedClusterNames` on the manager Workload. Removing a worker from the list deletes its copy; the list can be widened again while pending; it is frozen once `clusterName` is set. The controller must patch with the `kueue-admission` field manager (or use the `WorkloadRequestUseMergePatch` gate). No public production example of an external dispatcher was found.

### Other relevant mechanics

- Orchestrated preemption (`MultiKueueOrchestratedPreemption`, beta and default-on since Kueue 0.20): copies arrive with a preemption gate closed; a worker that would need to preempt reports `BlockedOnPreemptionGates`; the manager opens one gate at a time, oldest first, 5 minutes each (constant `singleClusterPreemptionTimeout`).
- Give-back: with `waitForPodsReady` and `unscheduledTimeout` (alpha in 0.20, gate `WaitForPodsReadyUnscheduledTimeout`), a worker evicts an admitted job whose pods stay unscheduled. The manager sets its check to `Retry`, deletes the remote objects and re-dispatches. There is no memory of the failed worker, no backoff on the manager, and no limit: the worker-side backoff and `requeuingBackoffLimitCount` live on the deleted copy.
- Upstream threads worth watching: composable dispatcher KEP (kubernetes-sigs/kueue#10766, PR #10784; filter/score plugins over clusters) and #17701 (one worker at a time for scale-ups; a maintainer suggested a generalized `AdmissionCheckGate`).

## Decisions so far

- The worker controller and admission check are named `kai-kueue`; the manager controller is `kai-kueue-dispatcher`.
- Environment: kind clusters `manager`, `w1`, `w2`, `w3`; each worker has 4 nodes × 8 GPUs via fake-gpu-operator (96 GPUs).
- Kueue quota is pass-through (for example 1000 GPUs, no Kueue preemption) on the manager and the workers, so every eviction comes from KAI.
- One KAI queue `team-a` per worker (32 GPUs deserved). PriorityClasses `low` 100, `medium` 500, `high` 1000.
- Jobs are `batch/v1` Jobs with `schedulerName: kai-scheduler` and label `kai.scheduler/queue: team-a`.
- Fan-out design (not "nominate one worker"): every worker gets a copy, each worker's `kai-kueue` writes a verdict on it, and the dispatcher selects one.
- Dry-run engine: a shadow KAI scheduler (`kai-shadow`), not a heuristic and not an in-process session replay.

## POC design

### Flow

1. The user submits a Job to the manager. Kueue suspends it and reserves pass-through quota. The MultiKueue check is `Pending`.
2. `kai-kueue-dispatcher` nominates every worker not in cool-down for the job. MultiKueue creates a copy on each.
3. On each worker, `kai-kueue` (admission check on the worker ClusterQueue) creates a `PlacementRequest` for the copy, reads the `kai-shadow` result, writes it on the copy as an annotation, and keeps the check `Pending`.
4. The dispatcher reads the verdicts from the copies (through the MultiKueue kubeconfigs, a demo shortcut) and decides.
5. It narrows `nominatedClusterNames` to the chosen worker (MultiKueue deletes the other copies), then patches `kai-kueue.dev/selected: free-only | allow-eviction` on the chosen copy.
6. `kai-kueue` on that worker reads the latest result and sets the check `Ready` if the verdict is within what `selected` allows. The copy is admitted, MultiKueue creates the Job there, and KAI binds the pods or evicts the predicted victims.
7. If the verdict got worse, the check stays `Pending`; the dispatcher removes `selected` and widens the nomination again.

### Verdict annotation on the worker's copy

```yaml
metadata:
  annotations:
    kai-kueue.dev/verdict: |
      verdict: FitsWithEviction        # FitsFree | FitsWithEviction | NoFit
      placedBy: preempt                # allocate | consolidation | reclaim | preempt
      placement:
      - {podSet: main, node: w1-worker3, count: 1}
      victims:
      - {namespace: team-a, job: sweep-12, priority: 100, gpus: 8, runningFor: 4m10s}
      reason: ""                       # for NoFit
      sessionAt: "2026-12-07T10:15:02Z"
    kai-kueue.dev/selected: allow-eviction   # set by the dispatcher on the chosen copy only
status:
  admissionChecks:
  - name: kai-kueue
    state: Pending
    message: "FitsWithEviction: 1 victim, 8 GPUs"
```

A consolidation move counts as a victim with `moved: true`, at lower cost.

### Dispatch policy

1. Jobs are handled by priority, then creation time, one at a time. A pass runs on job arrival, verdict change, job finish, and every 15 seconds.
2. Prefer `FitsFree`; among those, pack tightest (fewest free GPUs left on the nodes used).
3. Gentle wait: if none fits free, wait up to `gentleWait` (default 60s, 20s in scenarios) re-reading verdicts. Lower-priority jobs may be placed meanwhile only if they fit free.
4. Then pick the cheapest `FitsWithEviction`: cost = Σ victims GPUs × priority weight (low 1, medium 4, high 16) × (1 + minutes run / 10); moved pods count 0.25. Ties: fewer victims, then cluster name.
5. All `NoFit`: hold. Copies stay `Pending` everywhere, with no Job anywhere.
6. Give-back: on `unscheduledTimeout`, the dispatcher records the worker in a `kai-kueue.dev/cooldown` annotation on the manager Workload (10 minutes) and deactivates the job after 3 give-backs.

### Scenarios (each run with baseline `AllAtOnce` and with the dispatcher)

1. Fragmented cluster: w1 has 16 free GPUs but no full node; a 2 × 8 gang goes to w3, which has 2 full free nodes.
2. Free beats eviction: w1 full of `low` jobs, w2/w3 half free; a `high` 8-GPU job lands on w2/w3 with zero evictions.
3. Cheapest victims: all full; costs w1 8.8, w2 35, w3 32; evict one young `low` job on w1.
4. Wrong shape prediction: a mutating policy on w2 adds an impossible node selector; one give-back, then cool-down moves the job to w1.
5. Hold and backfill: a 32-GPU `low` gang fits nowhere and is held while small jobs backfill; it lands on w2 when w2 drains.

Measurement: evictions, GPU-minutes lost to eviction (headline), give-backs, time to running, GPU utilization, verdict accuracy (predicted vs actual placement and victims), verdict latency (target under 3s). Plus a randomized trace: 120 jobs over 30 minutes, 3 seeds per mode.

## The shadow scheduler (`kai-shadow`): the KAI-side work

### Idea

Run a second KAI scheduler on each worker that runs the same sessions, with the same plugins and configuration, but records its decisions instead of acting on them.
It schedules virtual jobs built from `PlacementRequest` objects next to the real pending jobs, and writes results only to `PlacementRequest` status.

| Part of KAI | Real scheduler | `kai-shadow` |
| --- | --- | --- |
| Bind | `Cache.Bind` creates a `BindRequest`; the binder binds the pod. | Records the node per pod. |
| Evict | `Cache.Evict` evicts victims (also from `Statement` commits). | Records victims and the action that chose them. |
| Pipelined | `Cache.TaskPipelined` updates pod status. | Records the pipelined placement. |
| Status / events | Status updater writes PodGroup conditions and events. | Writes nothing to real objects. Never sets `PodScheduled=False`, so cluster autoscaler never reacts. |
| Everything else | | Unchanged: informer snapshot, including in-flight `BindRequest`s, actions, plugins, shard config. |

### Input: `PlacementRequest`

```yaml
apiVersion: kai-kueue.dev/v1alpha1
kind: PlacementRequest
metadata:
  name: job-train-a-7f3c        # same as the Workload copy
  namespace: team-a
  ownerReferences: [{kind: Workload, name: job-train-a-7f3c}]   # GC with the copy
spec:
  queue: team-a
  priorityClassName: high
  podSets:
  - {name: main, count: 2, minCount: 2, requests: {nvidia.com/gpu: "8"}, nodeSelector: {}, tolerations: []}
status:
  verdict: FitsWithEviction
  placedBy: preempt
  placement: [...]
  victims: [...]
  sessionAt: "2026-12-07T10:15:02Z"
```

### Session result to verdict

Allocate runs before consolidation, reclaim and preempt, so the action that placed the virtual job gives the verdict:

| Outcome | Verdict |
| --- | --- |
| Allocated by allocate | `FitsFree` |
| Pipelined behind evictions or consolidation moves | `FitsWithEviction` with the recorded victims |
| Not placed | `NoFit` with KAI's fit errors as reason |

### Behaviors (decided)

- Real pending jobs compete in the shadow session; results are recorded only for virtual jobs. A verdict accounts for real jobs ahead in KAI's order.
- Joint plan: all `PlacementRequest`s on a worker are placed in one session in KAI's job order, so each verdict assumes the jobs ahead of it are admitted. (Isolated "this job alone" verdicts would need one session per request. Still an open question.)
- Freshness is free: nothing is committed, so every session restarts from real state, about once a second. The same evictions repeat each session, which is harmless.
- Stale means full: if `sessionAt` is older than 10 seconds, `kai-kueue` reports `NoFit` with reason `stale`.
- Deployment: own scheduler name, leader-election lease and metrics. Ideally the KAI operator deploys it from the same `SchedulingShard` as the real scheduler, so config cannot drift.

### Pointers in this repo (starting points, verify before relying on them)

- `pkg/scheduler/cache/interface.go`: the `Cache` interface. All cluster writes from sessions go through `Bind`, `Evict`, `TaskPipelined`, `RecordJobStatusEvent` and `RecordPodGroupEvictionEvent`, and `Snapshot()` builds the session's `ClusterInfo`. A decorator that delegates reads, records writes, and appends virtual PodGroups in `Snapshot()` may be the whole shadow, with no fork of the scheduler.
- `pkg/scheduler/cache/cache.go`: there is already a `NoActions` mode (`SchedulerCacheParams.NoActions`, from `SchedulerConfiguration.NoActions()` when no actions are configured). It disables the event sink, swaps in `status_updater.NewNoop()` and skips stale `BindRequest` cleanup. The shadow needs the same write suppression while still running actions.
- `pkg/scheduler/cache/status_updater/noop.go` and `pkg/scheduler/cache/evictor/interface.go`: existing seams for no-op status and eviction.
- `pkg/scheduler/framework/session.go` (`Bind` around line 148, `Evict` around 168, `closeSession` records job status events) and `pkg/scheduler/framework/statement.go` (evictions at commit, `TaskPipelined`).
- `cmd/snapshot-tool/main.go` and `pkg/scheduler/plugins/snapshot`: replay a session offline from a snapshot; shows how to build a cache and run actions outside the live scheduler.
- `pkg/scheduler/actions`: allocate, consolidation, reclaim, preempt, stalegangeviction.
- `docs/developer/designs/`: `queue-admission-gating`, `external-podgroups` and `preemption-delay` may be relevant.
- KAI Reservation API design: KAI PR #2416 (draft). It is not used in this POC, but could later hold capacity between verdict and pod creation.

### Open questions for the KAI side

- Can the cache decorator approach work end to end, or do actions reach the cluster through other paths (for example, direct client calls in plugins)?
- How do pipelined placements and their victims surface, so the recorder can map them to a verdict?
- What does a virtual PodGroup need to be scheduled like a real one: queue, priority, minMember, subgroups, unique pod UIDs, NodeInfo bookkeeping?
- Should `stalegangeviction` run in the shadow, and how should consolidation moves be reported?
- Joint or isolated verdicts.
- Can the operator deploy the shadow per `SchedulingShard`?

## Work plan

1. Environment: kind clusters, fake-gpu-operator, KAI, Kueue, priority classes.
2. Baseline and metrics: scenarios and trace with `AllAtOnce`; metrics collector; a terminal GPU board (4 × 8 grid per worker, colored by priority).
3. Shadow scheduler in KAI: recording binder and evictor, silent status updater, `PlacementRequest` CRD and conversion in the cache; validate that it places a test job where the real scheduler then does.
4. Verdicts: `kai-kueue` creates a `PlacementRequest` per copy and writes the verdict annotation; it never sets `Ready` yet.
5. Dispatcher and selection: external dispatcher, fan-out, narrowing, `selected`, re-check and `Ready`. Scenarios 1, 2, 3 and 5.
6. Give-back and cool-down. Scenario 4.
7. Trace runs and write-up.

Steps 3 and 4–6 can run in parallel: until `kai-shadow` lands, `kai-kueue` reads verdicts for the scenarios from a fixture file.

## Known limitations

- Shape prediction from the Workload (cost bounded by one `unscheduledTimeout` per miss and worker). A later experiment: placeholder pods with `schedulerName: kai-shadow`, which pass through admission webhooks, at the cost of `ResourceQuota` and other controllers reacting.
- Drift between the last session and pod creation; only a reservation would close it.
- Pass-through manager quota: the dispatcher is the real queue; Kueue fair sharing on the manager does not apply.
- A copy on every worker for every pending job.
- The dispatcher writes an annotation on worker copies, which MultiKueue owns. Needs a test that MultiKueue leaves it alone. Long term, a manager-opened admission gate in Kueue would remove this.
- One KAI queue, so no cross-queue reclaim outside the dispatcher's control. No migration of running jobs.
