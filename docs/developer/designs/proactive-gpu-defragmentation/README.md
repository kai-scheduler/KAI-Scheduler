# Proactive GPU defragmentation

**Proposal for [#1500](https://github.com/kai-scheduler/KAI-Scheduler/issues/1500)** · Part of [scheduled consolidation (#1311)](https://github.com/kai-scheduler/KAI-Scheduler/issues/1311)

## Decision requested

Should KAI report GPU fragmentation before a workload is waiting, even
when no running workload can move? We propose a read-only scan in the
existing `consolidation` action, enabled per scheduling shard. Each report
answers two questions.

1. Does a group of matching nodes have enough free GPUs in total to fill
   one node, yet no single node with all its GPUs free?
2. Could direct moves free all GPUs on one more node under the checks below?

Enabling reports never authorizes disruption.

This PR proposes a design only. The first implementation would add the
reporting pass. Execution, richer cost policies and topology objectives
each need a separate review.

## Who benefits?

In [#1311](https://github.com/kai-scheduler/KAI-Scheduler/issues/1311#issuecomment-4155150284),
an inference fleet scales down unevenly. Suppose replicas A and B each
occupy four GPUs on different eight-GPU nodes of the same model. Eight
GPUs are free in total, but a new replica needs all eight on one node.

| Example after scale-in | Free GPUs by node | Full-node capacity split? | Relocation result |
| --- | --- | --- | --- |
| Both replicas protected | 4 + 4 | Yes | Neither replica can move under the policy |
| A eligible, B protected | 4 + 4 | Yes | A can join B if the destination checks pass |
| Both replicas on one node | 8 + 0 | No | One node already has all GPUs free |
| A third Pod uses one GPU alongside A | 3 + 4 | No | Fewer than eight GPUs free in total |

The first two rows have identical GPU usage. Changing the protection policy
changes the relocation result alone. The policies are illustrative.

| Use case | Desired outcome | Evidence needed |
| --- | --- | --- |
| An inference fleet scales down unevenly | Consolidate replicas while keeping the service available | Controller support, replacement readiness and an availability budget |
| A team expects a full-node training job | Prepare a node of the requested GPU model | All GPUs free on one node plus enough CPU and memory for the job |
| A distributed job needs two nodes in one rack | Increase the number of racks that can host that job | Complete topology data and a feasible group placement |

Phase 1 covers GPU capacity for the first two cases. A GPU-empty node has
no GPU allocations or reservations. It can still host CPU workloads, lack
memory for a training job or be ineligible for scale-down. A report makes
no reservation for future jobs.

## Policy and rollout

| Phase | Operator decision | KAI behavior |
| --- | --- | --- |
| 1. Observe | Enable reports on a scheduling shard | Measure free GPUs by node class, then search for direct moves |
| 2. Execute under explicit policy | Select supported controllers, queues, maintenance windows and disruption limits | Recompute a plan, validate every step and stop safely on change |
| 3. Compare costs | Choose a target workload shape and acceptable restart costs | Rank feasible plans by useful capacity and disruption |
| 4. Include topology | Specify a topology level and required group size | Compare placements across complete domains, such as racks |

Phase 1 applies the two PodGroup checks for preemptibility and disruption
only when selecting movers. An effective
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

These are future admission requirements. Phase 1 counts all residents on
the nodes in scope but estimates moves for a narrow workload profile.
Resource fit alone cannot establish whether a live workload can move safely.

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
pass measures free capacity after that work finishes, then looks for moves
on the same snapshot. Reusing the action gives reactive work priority and
shares its session and deadline. A separate action would allow independent
ordering and budgets. An external planner would have to reconstruct running
and in-flight placements.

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
3. Complete the capacity observation before selecting movers. Use the same
   immutable input for both results and a private copy for projected moves.

### Observing full-node fragmentation

Group nodes in the shard by the exact value of the operator-maintained
`nvidia.com/gpu.product` label and a positive allocatable count of scalar
whole GPUs. Exclude nodes with missing, conflicting or mixed GPU model
information, DRA, MIG, fractional devices, unknown GPU accounting, taints,
unhealthy state or disabled scheduling. Count node exclusions by reason.
Both observation and search cover only the remaining nodes. A split can
therefore be reported even if a tainted node in the same shard has all
its GPUs free. If every node is excluded, report both results as
`skipped` with the exclusion counts and omit the split flag.

For each group, count free GPUs on every node after allocations and
reservations. Include fully occupied and GPU-empty nodes. Charge every
resident regardless of controller, queue, volume or preemption policy.
This includes Deployment and ReplicaSet Pods, protected serving replicas
and Pods with volumes such as `emptyDir`.

Report total free GPUs, the maximum free on any one node and the number of
GPU-empty nodes. For a group with `C` allocatable GPUs per node, set
`fullNodeCapacitySplit` when `totalFreeGPUs >= C` and
`maxFreeGPUsPerNode < C`. This measures whether the group lacks a single
node with all GPUs free despite having enough in aggregate. It says nothing
about demand, host resources or whether a move would succeed.

### Relocation eligibility and exclusions

Apply these checks only when choosing movers. Phase 1 requires no additional
Pod annotation. On the copied PodGroup state, require both
`IsPreemptibleJob()` and `IsSafeToDisrupt()` to pass. The latter defaults
to true when `safe-to-disrupt` is absent. Non-preemptible and semi-preemptible
groups remain fixed.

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
- Treat movers with volumes, host ports, unsupported resource requests,
  gang dependencies, required NUMA or topology placement as fixed. Charge
  every resident's resources even when it cannot move.

### Bounded relocation search

If any resident has required inter-Pod affinity, required anti-affinity or
hard topology spread, skip relocation for the shard and keep the completed
observation. A third node can constrain a proposed move.

Search groups with at least one node's worth of free GPUs among partially
occupied nodes. A group with `8 + 4 + 4` free on eight-GPU nodes already
has one GPU-empty node, so the split flag is false. A move could still free
a second node. Sort partially occupied sources across groups by mover count
and then node name. Reject sources with fixed GPU allocations or reservations.
The first feasible source minimizes mover count under these limits because
every GPU Pod on that source moves exactly once.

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
| 10,000 source, Pod and destination visits | Stop the search and discard partial plans on exhaustion. |
| 25 ms or remaining action time, whichever is smaller | Share one deadline across snapshot construction, observation and search. Check cancellation throughout. |

### Report and side effects

Emit one structured log summary per attempt. Report every measured group
and at most one candidate across the shard. Identify its group by model and
capacity. The capacity counts always describe the original snapshot.
The search stops at the first complete plan. When it returns a candidate,
the report leaves relocation feasibility for every other group unspecified.

```json
{
  "mode": "plan_only",
  "capacity": {
    "status": "measured",
    "groups": [
      {
        "gpuModel": "example-model", "gpusPerNode": 8,
        "totalFreeGPUs": 8, "maxFreeGPUsPerNode": 4,
        "gpuEmptyNodes": 0, "fullNodeCapacitySplit": true
      }
    ],
    "excludedNodes": {}
  },
  "relocation": {
    "status": "candidate",
    "validation": "resource_model",
    "gpuModel": "example-model", "gpusPerNode": 8,
    "source": "node-1",
    "moves": [
      {"pod": "serve/a-0", "podUID": "uid-a", "podGroup": "serve/a", "from": "node-1", "to": "node-2"}
    ],
    "affectedPodGroups": 1,
    "affectedPods": 1,
    "expectedEmptyNodeGain": 1,
    "excluded": {"non_preemptible": 1},
    "unevaluated": [
      "ConsolidationVictimFilter", "ConsolidationScenarioValidator",
      "disruptionBudget", "replacementAdmission", "controllerReadiness",
      "desiredReplicaCount", "restartSafety"
    ]
  },
  "visits": 3,
  "elapsedMs": 2
}
```

If A is also non-preemptible, the same `capacity` object still applies.
Only the `relocation` result changes.

```json
{
  "status": "no_plan_within_limits",
  "excluded": {"non_preemptible": 2}
}
```

During mover selection, count each excluded GPU Pod once per applicable
reason, including policy, unsupported controller and volume type. Counts can
overlap. Existing victim filters and scenario validators can depend on a
pending preemptor or a complete scenario. Keep them on the reactive path
and identify missing checks as above.

- If the snapshot is inconsistent, oversized or has no supported nodes,
  mark both results `skipped` with a reason. If time runs out during copying
  or counting, mark capacity `budget_exhausted` and relocation `skipped`.
  Omit group measurements in either case. Missing observations are unknown.
- Once measured, retain capacity even if relocation is `skipped` with a
  reason or `budget_exhausted`. Discard partial plans. Use
  `no_plan_within_limits` only for a completed search without a candidate.
  None of these outcomes establishes global infeasibility.

Discard the search state. Never commit a statement, evict, bind, reserve,
modify a claim or mutate shared placement state, including lazy caches.
Later actions in the same cycle may immediately invalidate a report.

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
move with and without the annotation. The prototype did not report a
separate capacity observation. In a replay of the revised design, expect
the same split in all four idle cases and the same candidate with or
without the annotation when A is otherwise eligible.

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
| Two eight-GPU nodes with 4 + 4 free, both serving replicas protected, no pending job | Report eight free, maximum four, zero GPU-empty nodes and a split. Report both exclusions and no plan. |
| Same placement with A eligible and able to join B | Preserve the capacity result. Report one deterministic candidate with gain one. |
| Same 4 + 4 with a Deployment or a model cache on `emptyDir` as the only potential mover | Preserve the split. Count the controller or volume exclusion and return no plan. |
| 3 + 4, 8 + 0 and 8 + 4 + 4 free on eight-GPU nodes | No split in any case. Only the last can gain another GPU-empty node. |
| Four GPUs free in each of two different eight-GPU model groups or shards | Never combine them to report a split. |
| Two matching nodes with 4 + 4 free and a third, tainted node with all eight GPUs free | Count one node excluded by taint. Report a split for the two observed nodes. |
| All nodes in the shard have taints | Mark both results `skipped`, count the excluded nodes and omit all split flags. |
| Two GPU model groups each have a feasible move | Report capacity for both and one candidate for its group. Leave the other group's relocation feasibility unspecified. |
| Earlier `allocate` leaves a Pod `Binding` with no BindRequest in the snapshot | Skip. A successful request with a different Pod UID also fails the check. |
| Otherwise eligible preemptible PodGroup with `safe-to-disrupt` unset or true | Report the same candidate in both cases without a per-Pod opt-in. |
| Effective `safe-to-disrupt: "false"`, non-preemptible group or semi-preemptible group | Keep the workload fixed and report the exclusion reason. |
| Injected token volume or fixed GPU resident on the source | Exclude the mover or source and identify why. The credential-free example remains eligible if other checks pass. |
| A fixed CPU-only Pod remains on the source | Preserve that Pod and count the node as GPU-empty after the projected move. |
| Equal GPU counts with a missing or ambiguous model label | Exclude the affected node even if resource counts match. |
| Mismatched GPU class, insufficient CPU, two movers sharing one final slot or use of an empty destination | Reject the branch without returning a partial plan. |
| Hard anti-affinity on a third node | Keep the measured groups and skip relocation with a reason. |
| Oversized or inconsistent snapshot, or timeout during counting | Publish no group counts or split flags. Identify the reason and skip relocation. |
| Deadline or visit limit reached during search | Retain the complete observation. Report `budget_exhausted` without partial moves. |
| Replay representative idle and busy snapshots with reporting on and off | Compare cycle p50/p99 and memory allocations. Record splits per measured group, candidates per completed search and skip reasons. Verify zero additional API writes and identical scheduling decisions for frozen inputs. |

Repeat the replay on the target revision and a live scalar-GPU cluster.
Publish the fixtures, manifests and exclusion counts with the implementation.
Before proposing execution, compare against unmodified reactive KAI on
matched arrivals and measure time to readiness, disruption duration, lost
work and failures.

## Questions for reviewers

1. Should the reporting pass share the consolidation budget or have its own action?
2. Does the split signal help operators when every replica is protected?
   Is gaining one GPU-empty node useful without a requested workload shape?
3. Which first workload profile best represents your cluster? Would excluding
   injected service account volumes or DRA destinations prevent a useful trial?
