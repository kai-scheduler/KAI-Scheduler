<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Comparing solver results

`pkg/scheduler/actions/common/solvers/contractcheck/comparison.go` is a developer
comparison harness. It does not change production scheduling. `RunPaired` accepts
baseline and candidate runner functions and a required retained validator. Each
runner receives its own deep copy of the same detached initial projection and
must return a detached final outcome. A runner must build mutable scheduler state
from that input (or, as in the live fixtures, verify that its complete fixture
rebuild has an identical projection). Mutating the input projection is an error.
The API is independent of either solver implementation; replace the candidate
runner to test a later rewrite.

`Freeze` copies the case and derives job ranks from the retained-policy victim
order, drained before either search. Identity is job UID. The first appearance's
zero-based list index is retained, including gaps from repeated elastic batches.
Rank maps stay private; the public case accessor returns another deep copy.
Callers must preserve all state relevant to their fixture, including configuration,
budgets, resource inventories and policy inputs, in the projection or its opaque
payload. Task identities, job membership, placement identities and ownership are
validated before scores can be compared.

Successful results require live statement ownership and observed retained-policy
acceptance. Admission requires the entire exact selected batch and increased
active-used count; resize instead requires room for growth on the same existing
node. Unselected tasks of the pending job must remain unchanged. Failure means
unknown: it must carry no statement, eviction or final state change, and it never
proves infeasibility. A successful baseline requires candidate success and a score
no worse than that baseline. Two unknown results carry no completeness claim.

## Score

Scores compare these fields in this order, with smaller values better:

1. Distinct disrupted victim job UIDs, including reservation-only changes.
2. Distinct real pod eviction effects retained after cancellation.
3. Distinct victim tasks restored to a different node, device set or NUMA set.
4. Disrupted jobs' frozen ranks sorted descending, compared lexicographically.

Thus ranks `[1,8]` produce comparison sequence `[8,1]` and lose to `[3,5]`, whose
sequence is `[5,3]`. No summed-rank objective or additional placement tie break is
used. Repeated probes and diagnostic victim names never enter the score. A
reservation move counts as disruption and relocation without a pod eviction.
Removing a task without a destination counts eviction/disruption, not relocation.
A same-node device or NUMA change is a relocation. Fully cancelled speculative
evictions that preserve original placement and state contribute nothing. Explicit
eviction of a running pod retained as a same-location reservation counts eviction
and disruption without relocation; an unchanged running pod cannot be called an
actual eviction. Duplicate eviction IDs and duplicate/empty device identities
are rejected. Running victim relocation requires an actual eviction effect.

The scalar `Check` oracle remains independent of search, scheduler resource types
and predicates. It checks only explicitly represented scalar feasibility and flat
gangs. The required validator passed to `RunPaired` must also cover retained policy,
original subgroup hierarchy, atomic batches, and specialized constraints as
appropriate. A boolean field alone is not evidence of policy correctness.

## Actual scheduler capture coverage

`contractcheck_live_test.go` lives beside JobSolver in external package
`solvers_test`. It uses the existing `test_utils.BuildSession` fixture builder,
real default NodeLocalGreedy and MultiNodeGang registrations, actual JobSolver,
retained reclaim scenario validator, statements and discard. The solver function
is injected at the SolveWithResult boundary. These are baseline-versus-current
self-comparisons that verify capture/comparison plumbing; they do not demonstrate
a replacement implementation or global quality optimality.

The six bounded fixture cases are:

| Test | Actual path | Expected classification |
| --- | --- | --- |
| idle single | One pending task, one idle GPU, no victim jobs | Baseline unknown |
| single reclaim | One pending task, one running victim, one GPU | Successful admission |
| gang reclaim | Two pending gang tasks, two one-GPU nodes and two victims | Successful admission, including partial probes |
| validator rejection | Same two-node gang, forced retained validator rejection | Unknown, clean rollback |
| insufficient capacity | Two-task gang, one one-GPU node | Unknown, clean rollback |
| deferred resize | Running one-CPU pod targets three CPUs; two-CPU victim on a four-CPU node | Successful resize without task-count progress |

The first five run in `TestContractComparisonLiveJobSolver`; resize runs in
`TestContractComparisonLiveDeferredResize`. Every run independently rebuilds the
fixture and checks common initial task, node, resource-accounting and scheduler
configuration/budget projection equality. The opaque payload includes configuration,
node objects and allocatable/idle/used/releasing resource vectors; fixture queues
and job policies are produced by the same bounded immutable fixture definition.
The retained validator is wrapped to capture a detached snapshot at each accepted
callback. Acceptance is usable only if that exact task/status/node/config/accounting
snapshot matches the returned result; an accepted partial probe cannot authorize a
changed final state. A deliberate accepted-probe-then-status-mutation candidate is
rejected even though its placement remains scalar-feasible. Scalar feasibility is
independently checked after capture. The current JobSolver is trusted to pass the
actual simulated scenario to that callback. A future implementation that might
pass stale or fabricated ScenarioInfo needs an adapter that independently rebuilds
the policy scenario from final effects; a matching snapshot alone cannot prove
that the supplied ScenarioInfo describes those effects. Task and node
accounting projections must equal the initial projection after discard or rejection.
TaskState preserves the complete numeric raw PodStatus, so a failed Pending-to-Gated
transition cannot disappear from the projection. Real allocated pod classification
includes Allocated, Binding, Bound and Running; Pipelined is a reservation. Explicit
capture regression cases check each status and real-pod termination followed by a
same-placement reservation, which still counts as eviction and disruption.
These tests project Releasing victims as absent for *eventual* capacity after
termination; they do not assert pipelined pods can immediately run beside victims.

The admission fixtures are homogeneous whole-GPU tasks and flat gangs. They do not
exercise restoration chains, device-level sharing, MIG, DRA, NUMA, topology,
affinity, storage, or hierarchy. Device/NUMA and reservation moves are covered by
explicit comparison-unit certificates, not claimed as live solver coverage. The
retained specialized integration tests remain necessary. No common hook was added
to all existing action/scenario tests. In particular, an action's final committed
state cannot stand in for a returned live statement ownership check.

Two baseline interface facts are preserved, not fixed: direct Reclaim JobSolver
with no victim jobs returns unknown even with idle GPU capacity; resize returns a
live statement and `SearchResultSolved` while its ordinary admission-progress
boolean is false. The resize caller already uses the returned statement. The
resize adapter explicitly asserts that raw discrepancy and normalizes success by
statement ownership, solved search result and retained same-node growth feasibility.
Using the raw admission boolean would incorrectly lose valid resize coverage.

## Replay and checks

`EncodeBaseline` emits versioned JSON containing the common case, baseline effects
and a caller-supplied source/revision/workload description. `CompareBaseline` reruns
structural and retained validation before comparing an injected candidate. Persist
the returned bytes with normal file tooling; no production cluster state is written.
Artifacts are certificates, not trusted policy assertions: a validator is required
on both creation and replay. The API does not serialize a live framework session.

Comparison unit tests include positive and deliberately worse candidates for all
four score levels, reversed comparisons, `[1,8]` versus `[3,5]`, same-job multiple
pod effects, reservation/node/device/NUMA moves, undone eviction, missing eviction,
invalid identity, duplicate effects, frozen-rank and input mutation, failed-result
ownership/state leakage, selected-batch integrity, admission/resize distinction,
unknown baseline, independent validator rejection and JSON replay. Capture mutations
also reject bypassed validation after an accepted probe and raw-status-only rollback
leaks; Allocated/Binding/Bound/Running versus Pipelined classification has separate
bounded capture tests. These are projection tests, not added live portfolio scenarios.

Run:

```sh
go test ./pkg/scheduler/actions/common/solvers/contractcheck
go test ./pkg/scheduler/actions/common/solvers -run 'TestContract' -count=1
```

These checks establish the stated bounded projections. They do not establish Go
refinement from the TLA+ model, heuristic completeness, retained component proofs,
external commit atomicity, or production scheduling history.

## Separate performance review

`ComparePerformance` takes repeated samples with identical caller-attested
workload, configuration, budget and host identities. It returns median runtime,
allocated bytes and allocation counts, and flags a provisional review when either
runtime or allocated bytes increases by strictly more than 10%. Exact 10% does
not trigger. Zero-byte baselines with newly positive allocation are flagged.
The helper does not merge performance into the disruption score or waive baseline
coverage. Stability, calibrated sample duration and investigation of a trigger
remain human/benchmark-harness responsibilities. See the repeated baseline data
and final checks in [tlc-validation.md](tlc-validation.md).
