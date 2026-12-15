# Proactive GPU defragmentation

**Proposal for [#1500](https://github.com/kai-scheduler/KAI-Scheduler/issues/1500)** · Part of [scheduled consolidation (#1311)](https://github.com/kai-scheduler/KAI-Scheduler/issues/1311)

## Decision requested

Should KAI identify opportunities to free whole GPU nodes before a workload
is waiting, using the existing `consolidation` action? We propose a read-only
report that operators can enable per scheduling shard. It would show how
often useful placements exist, which workloads would have to move and
which policies prevent a move. Enabling reports would never authorize disruption.

This PR proposes a design only. The first implementation would add the
reporting pass. Execution, richer cost policies and topology objectives
each need a separate review.

## Who benefits?

Consider two nodes with two identical GPUs each. A one-GPU workload runs
on each node. A new two-GPU Pod cannot use the two free devices together.

| Placement | Node 1 | Node 2 | Free GPUs | Nodes with all GPUs free |
| --- | --- | --- | ---: | ---: |
| Current | A, free | B, free | 2 | 0 |
| Projected if A moves | free, free | B, A | 2 | 1 |

An operator can use the report to decide whether reclaiming a whole node
justifies restarting A. The total number of free GPUs stays constant.

| Use case | Desired outcome | Evidence needed |
| --- | --- | --- |
| An inference fleet scales down unevenly | Consolidate replicas while keeping the service available | Controller support, replacement readiness and an availability budget |
| A team expects a full-node training job | Prepare a node of the requested GPU model | All GPUs free on one node plus enough CPU and memory for the job |
| A distributed job needs two nodes in one rack | Increase the number of racks that can host that job | Complete topology data and a feasible group placement |

Phase 1 answers only the GPU-capacity part of the second case. A node
with every allocatable GPU free of allocations and reservations can still
host CPU workloads. Such a node may lack host memory for a training job or
be ineligible for scale-down. A report makes no reservation for future jobs.

## Policy and rollout

| Phase | Operator decision | KAI behavior |
| --- | --- | --- |
| 1. Observe | Enable reports on a scheduling shard | Estimate direct moves and emit one summary per attempted scan |
| 2. Execute under explicit policy | Select supported controllers, queues, maintenance windows and disruption limits | Recompute a plan, validate every step and stop safely on change |
| 3. Compare costs | Choose a target workload shape and acceptable restart costs | Rank feasible plans by useful capacity and disruption |
| 4. Include topology | Specify a topology level and required group size | Compare placements across complete domains, such as racks |

Operators enable reporting per shard. Phase 1 uses the same PodGroup
preemptibility and disruption checks as reactive consolidation. An effective
[`kai.scheduler/safe-to-disrupt: "false"`](https://github.com/kai-scheduler/KAI-Scheduler/blob/9bf18ac152813ecf35ff95621680c69955a1f12c/docs/safe-to-disrupt/README.md)
always wins. A fixed GPU resident prevents evacuating its node and still
consumes capacity when that node is a destination.

### Workload contracts

| Workload | Evidence required before execution |
| --- | --- |
| Stateless Deployment or serving replica | Controller can maintain the minimum ready count, traffic can drain, and any surge fits quota and capacity |
| StatefulSet | Preserve identity and storage semantics, fence the old instance when required, and verify recovery |
| Batch Job | Owner permits restart, duplicate work is safe and lost progress is bounded |
| Distributed training | Coordinate the PodGroup, account for every affected Pod and verify checkpoint and topology requirements |

These are future admission requirements. A controller kind alone gives no
guarantee of safe relocation. Phase 1 uses one narrow, reproducible workload
profile to test the resource model. It makes no claim about a controller's
ability to move a live workload.

## How to compare plans

Apply hard constraints first. No amount of free capacity overrides a veto,
a disruption limit or a placement rule. The advisory pass explicitly marks
checks it cannot evaluate. Only a fully validated plan could enter execution.

For a specified target, measure **gain** as the count of qualifying units
after the plan minus the count before it. Keep the target fixed when comparing
plans. Reject zero or negative gain. Count distinct PodGroups and Pods
separately so a single large gang cannot appear as cheap as a single Pod.

- **Phase 1** counts nodes with all GPUs free within each model and capacity
  class. A direct plan must add exactly one such node and preserve all existing
  ones. Rank by fewest affected PodGroups, then fewest Pods, then stable node
  and Pod identifiers. Report the model and capacity so operators can judge
  the result. This ordering gives no preference to a larger GPU model.
- **Phase 3** could count nodes that fit a requested shape, including CPU
  and memory. Reject plans over the operator's restart budget. If the budget
  requires an estimate and none is available, exclude the plan. Prefer larger
  gain, then fewer groups, fewer Pods and less estimated lost work, in that
  order. Use measured restart history or owner-provided bounds with provenance.
- **Phase 4** could count racks with at least two matching free nodes.
  For example, changing free-node counts from `(1, 1)` to `(2, 0)` gains one
  qualifying rack while the total stays at two. Check required topology and
  count losses in other racks. Skip this objective if domain membership is
  incomplete. This objective would need a separate search allowing trade-offs
  that Phase 1 deliberately excludes.

### Worked example for Phase 3

Suppose the target is one eight-GPU node of a specific model with adequate
host resources. The operator allows at most 60 aggregate seconds of estimated
lost work per plan. Each illustrative plan frees all GPUs on one node.

| Plan | Resulting free GPUs on one node | Groups | Pods | Lost work | Target gain | Decision |
| --- | ---: | ---: | ---: | ---: | ---: | --- |
| A | 2 on a two-GPU node | 1 | 1 | 1,800 s | 0 | Wrong shape and over budget |
| B | 8 on an eight-GPU node | 2 | 2 | 10 s | 1 | Selected |
| C | 8 on an eight-GPU node | 3 | 3 | 5 s | 1 | More groups disrupted |

B affects fewer groups than C. With a five-second budget only C qualifies.
Estimated lost work sums per-Pod losses. Service unavailability has its own
hard limit and cannot be inferred from that sum.

## Phase 1 design

### Integration and triggers

[Current consolidation](https://github.com/kai-scheduler/KAI-Scheduler/blob/9bf18ac152813ecf35ff95621680c69955a1f12c/pkg/scheduler/actions/consolidation/consolidation.go)
tries to place a pending PodGroup by reallocating victims. The proposed
pass starts from a partially occupied node after that work finishes. Reusing
the action gives reactive work priority and shares its session and deadline.
A separate action would allow independent ordering and budgets. An external
planner would have to reconstruct running and in-flight placements.

The following `SchedulingShard` fragment illustrates a **proposed** flag.
Both the operator and scheduler must recognize it before the example works.

```yaml
spec:
  args:
    # Defaults to "-1s" (disabled). Use "0s" to check every eligible cycle.
    proactive-consolidation-interval: "10s"
```

Any negative interval disables proactive reporting. The default is `-1s`.
Set `0s` to attempt a scan on every eligible scheduling cycle, which is
useful for testing. A positive interval sets the minimum time between
attempts per shard. With `10s` as shown above, the first eligible cycle
can scan immediately. Subsequent attempts must be at least ten seconds apart.

Record the attempt before scanning, even on a miss. An idle scheduler can
report late. A restart or leadership change can reset this timestamp.

A periodic check also catches CPU or placement changes without a GPU allocation
change. A later event trigger could coalesce such changes and use the same
rate limit. For scheduled execution, a cron schedule with an explicit time
zone could open a maintenance window. Recheck the window before each disruption,
skip missed windows and prevent overlapping runs. Phase 1 has no timer or cron
dependency.

### Workload eligibility and exclusions

Phase 1 requires no additional Pod annotation. On the copied PodGroup
state, require both `IsPreemptibleJob()` and `IsSafeToDisrupt()` to pass.
The latter defaults to true when `safe-to-disrupt` is absent. Non-preemptible
and semi-preemptible groups remain fixed.

For example, the following StatefulSet fragment describes a test workload
that needs no Kubernetes API credentials.

```yaml
spec:
  replicas: 1
  template:
    spec:
      automountServiceAccountToken: false
```

The example disables automatic [service account token projection](https://kubernetes.io/docs/reference/access-authn-authz/service-accounts-admin/#bound-service-account-token-volume-mechanism)
because this first model excludes all admitted volumes. Leave credentials
enabled for workloads that require them. Report those exclusions separately
so reviewers can assess support for projected credentials.

- Require a running StatefulSet Pod as the sole member of an actively
  allocated PodGroup. All movers share one leaf queue and shard. Fixed
  residents can belong to other queues.
- Report the controller's desired replica count and restart safety as
  unevaluated. A single observed Pod in a PodGroup cannot establish either.
- Use scalar whole GPUs of the same model and allocatable count. For the
  first trial, require an operator-maintained `nvidia.com/gpu.product` node
  label that identifies a single model on the node. Compare values exactly.
  Exclude missing, conflicting or mixed model information, DRA, MIG and
  fractional devices. Exclude nodes with taints, unknown GPU accounting,
  unhealthy state or disabled scheduling.
- Treat movers with volumes, host ports, unsupported resource requests,
  gang dependencies, required NUMA or topology placement as fixed. Charge
  every resident's resources even when it cannot move.

### Snapshot consistency

The [default order](https://github.com/kai-scheduler/KAI-Scheduler/blob/9bf18ac152813ecf35ff95621680c69955a1f12c/pkg/scheduler/conf_util/scheduler_conf_util.go)
runs `allocate` before `consolidation`. A newly assigned Pod can be
[`Binding` in the current session](https://github.com/kai-scheduler/KAI-Scheduler/blob/9bf18ac152813ecf35ff95621680c69955a1f12c/pkg/scheduler/framework/session.go)
while the [BindRequest becomes visible in the next snapshot](https://github.com/kai-scheduler/KAI-Scheduler/blob/9bf18ac152813ecf35ff95621680c69955a1f12c/pkg/scheduler/cache/cache.go).
Check both views.

1. Do not start if consolidation is disabled, its reactive pass tried a
   commit (even a failed one), returned early or exhausted its budget.
2. When due, copy shard-local node and resident state from the current
   session, including reservations and earlier actions. Use no fresh cache
   snapshot or API calls. Skip incomplete state, unconfirmed placements or
   releases, and unresolved BindRequests. Match the Pod UID in a successful
   request's owner reference and the selected node to an observed running
   Pod. Handle terminal failures separately and skip if their allocation
   state is uncertain. An empty request map alone is insufficient.
3. For the first implementation, skip the entire scan if any resident has
   required inter-Pod affinity, required anti-affinity or hard topology spread.
   A third node can constrain the proposed placement. Measure skipped scans
   by reason. If this prevents useful coverage, evaluate dependency tracking
   before widening the scope.

### Bounded search

Group eligible nodes by GPU model and capacity. Ignore groups without enough
combined free GPUs to free one node. Sort all partially occupied sources by
mover count and then node name. Reject sources with fixed GPU allocations or
reservations. The first feasible source minimizes mover count under these
limits because every GPU Pod on that source moves exactly once.

For each source, try direct destinations on already occupied nodes in the
same group. Visit Pods and destinations in stable order. Check node selectors,
required node affinity, GPU count, CPU, memory and Pod slots, including
admitted overhead. Charge the destination before releasing the source on
the copy. Backtrack on a failed branch. Return the first complete plan with
gain one. No helper moves, partial evacuations or double-counted slots.

Proposed starting bounds need replay measurements.

| Limit | Behavior |
| --- | --- |
| `--max-consolidation-preemptees` | Zero disables consolidation. In addition to reactive victim filtering, we propose capping movers at the smaller of four and a positive setting. With `-1` the planner still caps movers at four. |
| 128 nodes or 4,096 Pods | Skip an oversized snapshot in full. |
| 10,000 source, Pod and destination visits | Stop on exhaustion and discard partial work. |
| 25 ms or remaining action time, whichever is smaller | Include snapshot construction and check cancellation during copying and branching. |

### Report and side effects

Emit one structured log summary per attempt. The following example shows a
resource-fit estimate. Existing victim filters and scenario validators can
depend on a pending preemptor or a complete scenario. Keep them on the reactive
path and identify missing checks in the report.

```json
{
  "mode": "plan_only",
  "status": "candidate",
  "validation": "resource_model",
  "gpuModel": "example-model",
  "gpusPerNode": 2,
  "source": "node-1",
  "moves": [
    {"pod": "batch/a-0", "podUID": "uid-a", "podGroup": "batch/a", "from": "node-1", "to": "node-2"}
  ],
  "affectedPodGroups": 1,
  "affectedPods": 1,
  "expectedEmptyNodeGain": 1,
  "unevaluated": [
    "ConsolidationVictimFilter", "ConsolidationScenarioValidator",
    "disruptionBudget", "replacementAdmission", "controllerReadiness",
    "desiredReplicaCount", "restartSafety"
  ],
  "visits": 3,
  "elapsedMs": 2,
  "excluded": {"fixed_workload": 1}
}
```

Use `skipped` with a reason for unsupported snapshots, `budget_exhausted`
for interrupted scans and `no_plan_within_limits` for completed misses.
None proves global infeasibility. Discard the search state. Never commit a
statement, evict, bind, reserve, modify a claim or mutate shared placement
state, including lazy caches. Later actions in the same cycle may immediately
invalidate a report.

## Execution contract for a later proposal

Phase 2 should decide whether relocation also requires explicit approval
from the workload owner. Execution requires separate operator authorization.
An executor must recompute from fresh state. A log entry is never executable
input. Verify controller identity, replica count, restart safety, queue limits,
minimum runtime, disruption policy, placement plugins and intermediate
capacity. Reject unknown checks. Coordinate
with [PDB handling (#2872)](https://github.com/kai-scheduler/KAI-Scheduler/issues/2872)
and [replacement readiness (#1352)](https://github.com/kai-scheduler/KAI-Scheduler/issues/1352).

For a controller that permits overlap, reserve capacity under the applicable
quota, create the replacement through its supported lifecycle, wait for
readiness and drain traffic before requesting removal through the eviction
API. On a timeout or rejected eviction, retain the original and reconcile
any extra replica and reservation. If removal has started, reconcile actual
controller state before retrying. Use a durable operation identity to prevent
duplicate moves after a restart. Serialize moves, stop on drift and recompute
after each completion. Keep identity-sensitive workloads excluded until a
separate recovery protocol exists.

## What the prototype established

On two dual-GPU RTX A6000 nodes, a downstream scheduler reported the same
one-move candidate twice about ten seconds apart before a two-GPU request.
Pod UIDs, placements and restart counts stayed unchanged.

In a separate experiment a harness evaluated plans every ten seconds.
The source used device-plugin GPUs. The destination used DRA and had a fixed
resident. In the execution arm, the harness created a standalone replacement
Pod on the destination, checked CUDA and scaled the source StatefulSet from
one replica to zero. A two-GPU probe targeted the source about 35 seconds
after each fragmented placement was established.

| Outcome | Report only | External harness applied a plan |
| --- | ---: | ---: |
| Both source GPUs free before arrival | 0/4 | 4/4 |
| Probe Running 15 seconds after submission | 0/4 | 4/4 |

Both arms delayed reactive preemption for 15 minutes. These observations
show feasibility for a controlled, one-direction placement. The DRA destination
extends beyond Phase 1. The experiment did not test scalar-to-scalar behavior,
preservation of StatefulSet identity, service continuity or improvement over
default KAI. The prototype also explored helper moves outside Phase 1.

### Scalar GPU replay of the placement in [#1311](https://github.com/kai-scheduler/KAI-Scheduler/issues/1311#issuecomment-4155150284)

We ran KAI's scheduler actions with test sessions and a mock cache on
[an earlier upstream revision](https://github.com/kai-scheduler/KAI-Scheduler/commit/d5bc503a146317e51037d89775d77172c6d12f71).
We compared unmodified KAI with the same revision plus a downstream
prototype, with reporting disabled and enabled. Each case used 20 fresh
sessions per arm before arrival and another 20 with an eight-GPU Pod.
No artificial preemption delay was set.

Two eight-GPU nodes each hosted a four-GPU Pod. B was a fixed serving
Pod. We varied A's policy while keeping the arriving Pod at training
priority. The controller types and priorities are fixture choices.
The prototype used a per-Pod opt-in annotation to limit reporting to
workloads marked restartable. The table records that earlier behavior.

| A's policy | Report before arrival when enabled | On arrival in all three arms |
| --- | --- | --- |
| Protected serving Pod | No candidate | Pending |
| Preemptible StatefulSet Pod with opt-in | Move A to B's node | One eviction request, both A and the new Pod pipelined |
| Same Pod without opt-in | No candidate | Same reactive decision |
| Opted in but pinned to its node | No candidate | Pending |

Reporting identified the same move in 20/20 eligible idle sessions and
left four GPUs free on each node. Reactive consolidation selected the same
move with and without the annotation. Repeat this comparison under the
revised Phase 1 policy to verify that both cases yield the same candidate.

In a separate replay initialized **as if** the move had completed, KAI
requested a bind in 20/20 cases, matching the already-packed control.
These are scheduler decisions. The test did not run Pods, measure startup
latency or establish service continuity.

The packed control also exposed a gap. After an earlier action requested
a bind, this prototype still emitted a no-candidate report. The proposed
snapshot consistency check must skip that scan.

## Validation before enabling reports

| Test | Expected result |
| --- | --- |
| Interval omitted or negative | Disable proactive reporting and preserve existing scheduling decisions. |
| Interval `0s` on consecutive eligible cycles | Attempt a scan on each cycle. |
| Positive interval | Scan on the first eligible cycle and wait at least the configured interval between attempts. |
| Consolidation disabled, reactive commit attempted or budget exhausted | Skip the scan even with `0s`. |
| Two half-full scalar nodes, one eligible mover, no pending job | One candidate with gain one. Replay returns the same move given sufficient budget. |
| Earlier `allocate` leaves a Pod `Binding` with no BindRequest in the snapshot | Skip. A successful request with a different Pod UID also fails the check. |
| Otherwise eligible preemptible PodGroup with `safe-to-disrupt` unset or true | Report the same candidate in both cases without a per-Pod opt-in. |
| Effective `safe-to-disrupt: "false"`, non-preemptible group or semi-preemptible group | Keep the workload fixed and report the exclusion reason. |
| Injected token volume or fixed GPU resident on the source | Exclude the mover or source and identify why. The credential-free example remains eligible if other checks pass. |
| A fixed CPU-only Pod remains on the source | Preserve that Pod and count the node as GPU-empty after the projected move. |
| Equal GPU counts with a missing or ambiguous model label | Exclude the affected node even if resource counts match. |
| Mismatched GPU class, insufficient CPU, two movers sharing one final slot or use of an empty destination | Reject the branch without returning a partial plan. |
| Hard anti-affinity on a third node, oversized input, deadline or visit exhaustion | Distinguish skipped scans from interrupted searches. Preserve the session and its caches. |
| Replay representative idle and busy snapshots with reporting on and off | Compare cycle p50/p99, memory allocations, candidate rate and skip reasons. Verify zero additional API writes and identical scheduling decisions for frozen inputs. |

Repeat the replay on the target revision and a live scalar-GPU cluster.
Publish the fixtures, manifests and exclusion counts with the implementation.
Before proposing execution, compare against unmodified reactive KAI on
matched arrivals and measure time to readiness, disruption duration, lost
work and failures.

## Questions for reviewers

1. Should the reporting pass share the consolidation budget or have its own action?
2. Is gaining one GPU-empty node useful without a requested workload shape?
3. Which first workload profile best represents your cluster? Would excluding
   injected service account volumes or DRA destinations prevent a useful trial?
