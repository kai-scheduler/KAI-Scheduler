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

`Freeze` copies the case and uses the retained-policy eviction batch stream,
drained before either search. Every batch carries its JobUID and task UIDs;
residual jobs are peeled and requeued under retained ordering. Each batch's
zero-based stream index is distinct, including surplus/core of the same job.
Secondary job rank is its first batch occurrence. Rank maps stay private; the public case accessor returns another deep copy.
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

1. Unique direct victim batch ranks sorted descending, compared lexicographically.
2. Distinct secondary disrupted victim job UIDs, including reservation-only changes.
3. Distinct secondary real pod eviction effects retained after cancellation.
4. Distinct secondary relocated victim tasks or existing reservations.
5. Secondary disrupted jobs' frozen ranks sorted descending, compared lexicographically.

Direct order strictly wins before secondary disruption counts. Direct {1,2} wins
over {0,3}, because [2,1] is smaller than [3,0]; proper prefixes prefer the shorter
sequence. No summed ranks or extra deterministic placement tie break is used.

The root nodes are the FINAL destinations of selected admission tasks, or the
existing node for resize. An actually affected victim task is direct if its
original node is in that set. Its frozen batch contributes once to the direct
vector. Every other affected task is secondary: include off-root atomic companions,
shared descendants and disconnected collateral. A job can have both direct and
secondary tasks; count its secondary job identity once. Recursive explanations
join relocated victims' final reservation nodes to affected victims' original
nodes, preserving multiple parents. Direct membership takes precedence over a
longer path. This approved node association deliberately does not assert exact
GPU/NUMA/CPU resource causality.

Repeated probes and diagnostic victim names never enter the score. A reservation
move counts disruption/relocation without a real pod eviction. Cancellation of a
reservation counts disruption without termination or a destination relocation.
A real pod removed without a destination counts eviction/disruption, not relocation.
Same-node device, claim or NUMA changes are relocations. Fully cancelled speculative
evictions preserving original placement and state contribute nothing. Explicit
eviction of a running pod retained as a same-location reservation counts eviction
and disruption without relocation. Duplicate eviction IDs and duplicate/empty
device identities are rejected. Running relocation requires an actual eviction.

The scalar `Check` oracle remains independent of search, scheduler resource types
and predicates. It checks only explicitly represented scalar feasibility and flat
gangs. The required validator passed to `RunPaired` must also cover retained policy,
original subgroup hierarchy, atomic batches, and specialized constraints as
appropriate. A boolean field alone is not evidence of policy correctness.

## Reconstructed final policy scenario

`pkg/scheduler/test_utils/solver_comparison` provides the reusable scheduler
adapter. `BeginJob` runs before speculative mutation with a caller-authenticated
job or resize representative. It freezes the selected ready admission batch and
original allocated tasks, original full victim jobs, policy metadata, and the
pre-search victim eligibility/core sets. It never consumes candidate ScenarioInfo,
reported victim lists, diagnostic names, or callback acceptance as evidence.

After solve, `Scenario` derives affected victim UIDs from actual task status,
node, full fractional-group, claim and NUMA changes. Completely undone operations
produce no victims. Existing reservations that move remain victims. Each
reconstructed VictimInfo contains the frozen original full job descriptor and
the affected tasks' detached **final allocation**: status, node, accepted resource
vector/GPU quota, GPU groups, NUMA, claims, received type and virtual flag. Immutable
request metadata remains frozen. This distinction matters when a GPU-memory
victim is restored onto a different-capacity GPU: final accepted quota can differ
from its original quota. A regression exercises real destination NodeInfo.AddTask
accounting and checks the rebuilt descriptor against those final values.

`ValidateFinal` rejects initially ineligible victims and protected semi-preemptible
core tasks, then invokes the retained validators on this rebuilt scenario. It uses
the preattempt `OnJobSolutionStart` queue snapshot; resetting that baseline after
simulation would miscount quota. Reconstructed preemptor demand stays the exact
pre-search selected demand, even after the real job becomes allocated. Partial
selection cannot substitute an unready child for the trusted ready batch.

There is **no ScenarioInfo truthfulness assumption** in this gate. Tests use the
same real retained validator to accept omitted/invented victims or a wrong
preemptor descriptor and reject the actual independently reconstructed illegal
effects. Separate real minimum-runtime/non-preemptible/core cases verify that
scenario quota acceptance alone cannot authorize an initially forbidden victim.
Valid final results do not need to have invoked a candidate callback at all.

## Existing reclaim fixture coverage

`CompareFixture(t, topology, Options)` runs the baseline and injectable candidate
on independent builds of an existing fixture, with the same pre-search state,
frozen batch/task ranks, policy, selected batch and budget configuration. Every
returned statement is checked before commit and discarded afterward. Admission
checks original gang satisfaction and progress; resize separately checks actual
same-node growth feasibility. Eventual resource ledger sanity is checked too.
The original action assertions and multi-round integration tests remain intact.

The default baseline now uses `Baseline`: frozen pre-rewrite JobSolver and default
generator factories from checkpoint `80415270`. The candidate uses the rewritten
`Current` implementation. Baseline factories are temporarily installed only for
that side and restored afterward. `Options.Candidate` can inject another implementation.
See [layered quality validation](layered-quality-validation.md) for current results.
The earlier [algorithm validation](solver-algorithms-validation.md) and
[refactor validation](solver-rewrite-validation.md) use the superseded flat objective.
`Options.Prepare` reproduces prerequisite retained actions or fixture setup
independently on each side.

The catalog adapters cover 97 action fixtures (fair share, gangs, departments,
elastic jobs, nested subgroups, GPU memory, MIG, anti-affinity, NUMA and resize)
and 55 integration fixtures (basic, fractional, MIG and GPU-DRA). Integration
catalogs prepare with allocate/consolidation before the compared reclaim solve.
Bespoke existing regressions also invoke the helper: protected queue anchors,
terminating DRA claims, missing PVCs, duplicate scenarios, distributed topology,
cross-hierarchy queues, many single-GPU jobs, fractional compute-mode transition,
DRA overflow, and deferred resize with pending demand.

See [coverage and validation](reclaim-comparison-validation.md) and the
[machine-readable results](reclaim-comparison-results.json) for final counts and
exact fixture invocation names. A fixture without an eligible admission/resize at
that boundary is logged explicitly. An attempted search returning Unknown is not
counted as a skip or as mathematical infeasibility. Plumbing-only queue/budget
unit tests retain their ordinary assertions; they do not return scored solutions.

This is comparison of individual solver invocations at the recorded boundary,
not a claim that a postcommit action state owns a live statement or a differential
replay of every future scheduling round. The original multi-round tests still
exercise their complete action sequence. Cluster e2e tests are not instrumented
by this in-memory adapter.

## Direct priority and secondary disruption regressions

`TestAlgorithmProtectsLaterDirectVictimsBeforeDisruptionCounts` requires the
same earlier two direct jobs as the frozen baseline, rather than switching to a
later one-job gang solely to reduce the job counter. Both default generators are
checked separately.

`TestAlgorithmReducesDownstreamDisruptionWithSameDirectVictim` forces the root
onto node0 and preserves the entitled four-GPU direct victim through relocation.
The root queue's higher priority breaks the allocation tie; ordinary in-quota
priority reclaim stays disabled, so leaving the direct victim evicted is rejected
by retained policy. The baseline restores it on node1, evicting two two-GPU jobs.
The replacement restores it on node2, evicting one four-GPU job. Both have direct
batch ranks `[3]`; secondary jobs/pod evictions improve from 2/2 to 1/1. This is a
real retained simulation and quota comparison, without a substitute validator.
The original elastic e2e tests also require one original running pod from each
job to survive on its original node, preserving surplus-before-core behavior.

## Input isolation, scores and rollback observations

Fixtures with implicit randomly generated resident fractional GPU-group IDs freeze
those otherwise arbitrary IDs before paired builds. Explicit group sharing is
preserved. Private subgroup trees are cloned explicitly (JSON alone loses their
unexported children); mutable minimum/topology pointers are detached as well.
`Snapshot.Policy` serializes immutable queue/priority/preemptibility and recursive
hierarchy/membership metadata and must match even on successful results.

Observable placement identity includes full fractional allocations, DRA claims,
and full NUMA zone amounts/memory groups. A claim-only reservation move therefore
counts as disruption and relocation even when node/group/zone names stay the same.
Raw statuses, virtual state, requested resources, node accounting and active
allocation metadata are retained. Allocated/Binding/Bound/Running are real pods;
Pipelined is an existing reservation. Source and destination changes are scored
from final observed effects, not attempt history.

Rollback equality is a **scheduling-state projection**, not byte-for-byte equality
of every task field. The existing baseline leaves scratch fields after Discard:
accepted vectors/GPU caches on Pending tasks, and fractional-group/NUMA proposals
on Pending tasks whose NodeName is empty. The adapter normalizes only those caches,
logs raw differences separately, and keeps raw node/status/claims/virtual/request
fields strict. Accepted data for Pipelined, Running, Releasing and StuckInReleasing
is never normalized. Neither is group/NUMA data on Pending tasks with a node.

Source justification: NodeInfo.GetRequiredInitQuota reads original requests;
setAcceptedResources recomputes accepted data for active-used tasks on AddTask.
placeTaskOnNode recomputes NUMA, and AllocateFractionalGPUTaskToNode selects GPU
groups before actual placement. No production cleanup behavior was changed.
Regression tests distinguish these narrowly ignored Pending scratch differences
from active allocations, reservations, claims, statuses and node changes.
Zero entries left in sparse shared-GPU accounting maps are also canonicalized as
absence; nonzero resource values remain compared.

The retained simulation and specialized tests still establish physical fit,
internal atomic victim-batch execution and specialized allocator correctness.
Final effects alone cannot distinguish an unselected gang member from one whose
eviction was completely undone. This adapter does not claim a complete independent
operation-trace proof or a proof of Go refinement from TLA+.

## Replay and checks

`EncodeBaseline` emits versioned JSON containing the common case, baseline effects
and a caller-supplied source/revision/workload description. `CompareBaseline` reruns
structural and retained validation before comparing an injected candidate. Persist
the returned bytes with normal file tooling; no production cluster state is written.
Artifacts are certificates, not trusted policy assertions: a validator is required
on both creation and replay. The API does not serialize a live framework session.

Comparison unit tests include positive and deliberately worse candidates for all
five score levels, reversed comparisons, `[1,8]` versus `[3,5]`, same-job multiple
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
go test ./pkg/scheduler/test_utils/solver_comparison -count=1
go test ./pkg/scheduler/actions/common/solvers -run 'TestContract' -count=1
go test ./pkg/scheduler/actions/reclaim ./pkg/scheduler/actions/integration_tests/reclaim -count=1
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
