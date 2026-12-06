<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Uncapped solver independent review

Independent review of `codex/solver-performance-uncapped` in
`/private/tmp/kai-solver-contract`, against parent `531f362c`, on 2026-12-06.
The reviewer authored only the capacity regression tests and this report; no
production implementation was changed by the reviewer.

## Independently derived acceptance criteria

The accepted decisions require valid, policy-accepted admission or same-node
resize, original gang requirements, caller-owned successful statements and clean
unsuccessful rollback when undo succeeds. Quality compares actual final effects:
distinct disrupted jobs, actual pod evictions, relocations, then descending frozen
job ranks. Initial ranks must come from the common pre-search whole-job order;
elastic residual batches cannot introduce new ranks or alter that reference.

This follow-up must remove the new global simulation-count ceiling without
replacing it with a different limit or increasing time budgets. The bounded
improvement portfolio, four-trial quality lookahead, cooperative deadlines and
bounded replay machinery are separate retained mechanisms. Failed bounded search
still means Unknown, not mathematical infeasibility.

The comparison must preserve all 205 original successful attempts, their five
specific strict gains and the two new strict witnesses. Counts alone would not
detect one lost gain being replaced by a different gain. Repeated original
benchmarks must resolve the reported ManySingleGPUJobsFullCycle100 runtime and
UnschedulableDistributedJob10 allocated-byte regressions without substituting
less exploration or weaker successful workload assertions for efficiency.

## Source findings

No blocking defect was identified in the reviewed changes.

- The `max(64, 8 * selectedTasks)` ceiling, count guards and terminal reason are
  removed. Exploration/replay counters remain observations. The original
  deadlines and minimum job allowance are unchanged. Distinct candidates after
  attempt 64 can reach retained simulation.
- Queue cloning copies the existing heap layout and capacity, recreates node
  comparators against the destination queue, reconnects cloned parent/child nodes,
  and copies mutable victim-history slices. Jobs, session and queue information
  intentionally remain shared. Search receives an independent first queue while
  the initial whole-job rank queue stays untouched. Later generator requests use
  the original factory, and deferred restoration preserves solver reuse.
- First-success fingerprint work is deferred. An unsuccessful simulation restores
  its task state before the first key is recorded; later failed-plan lookup still
  happens before simulation. Retained simulation does not structurally mutate the
  scenario's membership or representative partitions. This preserves the existing
  heuristic memoization assumption; it does not prove equivalence under arbitrary
  stateful or order-sensitive plugins.
- Lazy base construction enumerates the same recorded task maps as the original
  scenario constructor and creates the same recorded representatives if needed.
  Skipping unused representative construction does not remove fallback coverage.

The final unit-path optimization also passed source review. Before scanning every
cluster node, a first-rank singleton can qualify using its victim node's idle and
releasing GPU/CPU amounts plus that batch's accepted resources. Retained filters
and simulation still decide success. Qualifying locally implies qualification by
the previous optimistic global sum, which includes that node and clips negative
node capacity. An insufficient local bound does not reject search: it proceeds
to the ordinary full frontier and fallback.

The removed global-deficit precondition can avoid an empty-victim candidate when
there is no scalar deficit. Retained `byPodSolver.solve` immediately rejects such
an empty-victim plan; the singleton is the same minimum nonempty raw plan that
the frontier would try. This is an ordering argument for candidate generation,
not proof of optimal final effects.

If the unit simulation fails, retained synchronous rollback/discard completes
before the next generator request. That request initializes the global sums once
through `buildPool` and `initializeCapacity`, then resumes the preserved queue.
The base scenario and batch representative retain task pointers and unchanged
partitions; they do not retain simulated placement copies. No poisoned scalar
snapshot was identified. The `scalarReady` guard prevents a second global sum.
This conclusion assumes retained rollback succeeds, as required elsewhere.

## Capacity pruning argument and boundary tests

The new fallback rejection is restricted to ordinary whole-GPU plans. Let `I` be
the sum of clipped idle/releasing GPU capacity over **all cluster nodes**, `R` the
accepted GPU quota of recorded victims, `V` that of the selected potential
victims, and `D` the complete pending demand for this generator. It rejects only
when `I + R + V - D < -1e-9`.

Every GPU usable after these selected evictions contributes to that optimistic
bound. Including inaccessible nodes, fragmented shared capacity, already credited
release or overlapping victims can overestimate useful capacity; overestimation
does not create a false rejection. Ordinary whole-GPU demand and accepted quota
are integral. The check neither establishes device feasibility nor reasons from
only the bounded improvement pool. It applies separately to each emitted fallback
plan, so later larger prefixes remain reachable. It adds no attempt limit.

Pending GPU-memory, fractional, MIG or DRA requirements bypass the check. Existing
device groups, resource claims and extended claims also bypass it. Both requested
and accepted victim requirements are checked, for recorded and potential victims.
Those paths retain their original specialized simulation.

The reviewer added and executed `victim_capacity_test.go` with:

```sh
GOCACHE=/private/tmp/kai-contract-go-cache go test \
  ./pkg/scheduler/actions/common/solvers \
  -run '^TestFallbackGPUCapacity' -count=1 -v
```

All three top-level tests and all 29 specialized-mode subcases passed. They cover
an idle node omitted from `FeasibleNodes`; a four-task gang requiring recorded,
releasing and potential credits together; rejection with one insufficient
potential victim; and fractional, memory, MIG, DRA and claim/device exemptions in
the pending, recorded and potential locations. The complete test log is
`/private/tmp/kai-uncapped-capacity-independent-tests.log`.

An initial fixture mistakenly retained the helper's default one-task gang minimum;
it was corrected to require all four pending tasks before the passing run. No
production correction was needed for these tests.

## Final paired-quality audit

The reviewer independently compared `solver-uncapped-results.json` against the
committed `solver-algorithms-results.json` from parent `531f362c`, keyed by package
and full test/attempt identity. Both contain exactly the same 237 unique attempts.
All baseline outcomes and scores, and all candidate raw success flags, live
statement flags and scores, match exactly for each attempt. The 207 baseline
successes remain successful: 205 original cases and both new witnesses. The same
five original strict gains and the same two witness gains remain, with exactly
200 successful ties. Neither a changed attempt set nor a replacement strict gain
is hiding a lost gain. The only candidate reason changes are the two former
`attempt_limit_exhausted` Unknowns, now `generators_exhausted` Unknowns.

An independent parser reconstructed all 237 score rows and all 474
baseline/candidate outcome and scenario-counter rows directly from
`/private/tmp/kai-uncapped-tests.jsonl`; every row matches the final artifact. The
raw log's SHA-256 matches the artifact, its terminal records show 26 packages
passed and no failures, and all 12 recorded implementation hashes match the
reviewed working tree. The three frozen baseline files, budget implementation,
default plugin factories and final-effect scorer remain unchanged from parent.
No residual global attempt-limit identifier or `max(64, ...)` count guard remains
under `pkg/scheduler`.

## Final performance audit

The reviewer independently recomputed all median triples and the strict greater
than 10% runtime/allocated-byte decisions from the 84 samples in
`solver-uncapped-benchmarks.json`. All six workloads contain seven samples per
side with three benchmark iterations each; all twelve decisions match the
artifact's Go `ComparePerformance` results and are false. The command retains the
original six workloads, serial package execution and default budgets. All twelve
implementation hashes match both the functional artifact and the reviewed tree.
The independent adversarial review additionally audits the fourteen raw logs and
their checksums; this reviewer did not rerun the benchmarks.

| Original workload | Nodes | Runtime change | Allocated-byte change |
|---|---:|---:|---:|
| LargeJobs | 100 | -22.20% | -53.44% |
| LargeJobs | 10 | -4.86% | -42.31% |
| ManySingleGPUJobsFullCycle | 100 | +0.64% | +1.66% |
| ManySingleGPUJobsFullCycle | 10 | +3.30% | -1.11% |
| UnschedulableDistributedJob | 100 | +4.71% | +5.78% |
| UnschedulableDistributedJob | 10 | +1.91% | +5.27% |

The two prior triggers are resolved in these measurements: Many100 runtime is
now +0.64%, and Failure10 bytes are now +5.27%. Minor regressions remain, including
both failure workloads' runtime and bytes. The result is not an absolute or
universal performance win, and repeated samples do not establish statistical
confidence or predict every production workload.

Failure100 now executes 195 simulations versus baseline 286, and Failure10
executes 15 versus 16, consistently across all seven samples. The removed cap's
former speedup is not carried forward. The current reduction skips ordinary
whole-GPU plans that fail the reviewed optimistic necessary-capacity condition;
it is not an attempt ceiling, deadline override or loss of reachable later
prefixes. Specialized modes retain simulation. The artifact explicitly records
no global simulation-count cap and the unchanged separate improvement/lookahead/
replay bounds. Two-round exploratory samples remain diagnostic only.

The accepted contract remains bounded and heuristic. The review does not prove
global optimality, completeness for unseen cases, arbitrary plugin equivalence,
undo success or external commit atomicity.
