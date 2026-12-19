<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Solver algorithm rewrite, 2026-12-06

Current follow-up: [uncapped performance validation](solver-uncapped-validation.md).
This record describes the committed capped algorithm and its historical measurements.

Branch: `codex/solver-algorithms`, based on refactor `7885c6f8`. The original
production solver and generators from checkpoint `80415270` remain frozen and
runnable. This record supersedes the earlier refactor's performance/quality
conclusions for the candidate; it does not change its historical evidence.
The [agreed contract](decisions.md) remains the acceptance criterion.

## Algorithm changes

The former generators accumulated queue prefixes until they found an acceptable
placement. The new generators index independent atomic eviction batches and
search combinations that can skip earlier jobs. Their priority frontier orders
proposals by distinct jobs, task count and original victim order. This is an
ordering heuristic: restoration/cancellation can make actual final effects
better or worse than a proposal's apparent cost.

NodeLocalGreedy restricts combinations to batches intersecting a common node;
selecting a batch includes all its members even if it spans nodes. MultiNodeGang
combines batches across nodes. Both preserve hierarchical/elastic atomic batch
representatives. A residual batch depends on every earlier peeled batch of its
job; selecting a core without those prerequisites would leave an invalid gang.

Improvement exploration uses at most **16 queue pops, 24 expanded states and 128
frontier entries**. Whole-job, node and global seeds make useful deeper combinations
reachable without exhaustive subset enumeration. Necessary scalar GPU/CPU checks
run before candidate materialization; retained filters and simulation decide fit.
Job representatives are cloned only for candidates that reach materialization.
A qualifying first unit batch can be emitted immediately, keeping the remaining
queue and dependencies for the next request if its simulation fails.

After the improvement domain is exhausted, frozen prefix generators supply
fallback candidates omitted by the bounded index. This preserves access to their
domain only while time and work limits permit; it is not a universal baseline
coverage guarantee.

JobSolver tries the full selected batch first, avoiding exponential/bisection
prefix simulations on straightforward successful jobs. If full search fails,
lightweight frozen prefix probes collect recovery hints and a full retry follows.
Relaxed probes do not run improvement search: their results cannot be public
solutions, so optimizing their quality would waste work.

For multi-victim plans, JobSolver observes detached initial placements and actual
final effects. It may inspect **four** alternatives, discarding each trial before
the next. It compares the agreed lexicographic score, copies the winning scenario
and batch partitions, then replays through policy and original admission/resize
validation. Every trial/replay gets an independent feasible-node map. Replay's
observed score must be no worse than its stored certificate; the original
incumbent is retained as a backup certificate. Up to four bounded finalization
replays are available if certificates cannot be reproduced.

Unit plans use a cheap first-valid path. Small one-job/one-eviction/no-relocation
incumbents may also stop without lookahead. These are explicit heuristic stopping
choices, not proofs of global optimality. Final-effect scoring includes reservation
moves and full device/claim/NUMA identity; declared victim strings are not evidence.
The initial eligible queue is held before any simulation; ranks/active placement
snapshots are materialized only if needed, after all earlier probes/trials have
successfully undone to the common starting scheduling state.

Failure memoization keys the effective simulation plan: pending/victim membership,
atomic partitions and the union of initial and selected-victim nodes. Recorded
versus potential labels describe how a plan was generated; the simulator combines
them before placement. The cache is a heuristic for avoiding repeated failures,
not an infeasibility proof or equivalence proof over arbitrary plugin behavior.
The original baseline's fingerprint remains unchanged.

## Explicit work bound and its coverage tradeoff

Each job search permits **max(64, 8 × selected task count)** actual exploration
simulations, shared by generators, full attempts, prefix probes and lookahead.
Duplicate/generated candidates do not count as simulations. Finalization permits
at most **four additional replays**, tracked separately. An incumbent found on
the last exploration attempt is returned live rather than discarded for more
search. The retained action/job/generator time budgets and minimum job time
allowance still apply; there is no hard wall-clock guarantee.

Hitting this bound returns **Unknown** with reason `attempt_limit_exhausted`,
no live statement and no retained speculative effects. It stops this job search;
the action can continue to other jobs. It does not prove infeasibility.

This is a deliberate general coverage tradeoff. A previously untested solution
requiring more attempts may be missed even while the caller's time budget remains.
Known baseline test successes are preserved as measured below. Failure-benchmark
speedups where the cap binds measure **less search work**, and must not be described
as equivalent-coverage search efficiency. Successful-workload measurements
separately establish efficiency at the original successful workload assertions.

## Functional and quality comparison

Command:

```sh
go test ./pkg/scheduler/actions/... \
  ./pkg/scheduler/plugins/nodelocalgreedy/... \
  ./pkg/scheduler/plugins/multinodegang/... \
  ./pkg/scheduler/test_utils/solver_comparison -count=1 -json
```

All **25 packages passed** on the final algorithm source. The original baseline
factory and orchestration run on one independently rebuilt input; the candidate
runs on another. Final scenarios are reconstructed independently of supplied
ScenarioInfo before policy validation. See [the machine-readable evidence](solver-algorithms-results.json).

| Paired scope | Attempts | Baseline successes | Candidate successes | Strictly better | Equal successful scores |
|---|---:|---:|---:|---:|---:|
| Existing reclaim fixture invocations | 235 | 205 | 205 | 5 | 200 |
| New real default-generator witnesses | 2 | 2 | 2 | 2 | 0 |
| Total | 237 | 207 | 207 | 7 | 200 |

There are 167 fixture invocations (165 existing plus two witnesses), 223 admission
attempts, 14 resize attempts and 29 no-target fixture-boundary skips. Baseline
Unknowns: 30 generator-exhausted. Candidate Unknowns: 28 generator-exhausted and
two work-limit-exhausted. No baseline success became Unknown or scored worse.

Existing strict improvements include two elastic cases reducing disrupted jobs
from two to one with the same two evictions, and three integration cases reducing
both disrupted jobs and evictions from two to one. Each new default-generator
witness reduces actual disrupted jobs from two to one with two evictions. These
are policy-accepted **simulated effects**, not just emitted candidate descriptors.

Two existing preemption fixtures also now evict two pods from one job instead of
one pod from each of two jobs. Their original action tests assert the new outcomes;
they are not counted as paired reclaim successes in the table above. In total,
[seven legacy expected outcomes](solver-algorithms-golden-changes.md) changed for
strict quality gains. Workload inputs, configuration, mocks and generic matchers
were not relaxed. Existing no-reclaim and gang/eligibility assertions remain.
The objective can prefer evicting one larger pod over two smaller pods; total
GPU quantity evicted is not an additional objective.

## Independent reviews and negative tests

Two fresh-context reviewers independently derived requirements and reviewed the
algorithm, rather than authoring it. Their focused executions and source-only
follow-ups are distinguished from the root full suite and benchmarks:

- [Independent algorithm review](solver-algorithms-independent-review.md).
- [Adversarial algorithm review](solver-algorithms-adversarial-review.md).

Adversarial review reproduced a P1 before repair: independently selecting an
elastic job's residual core left one surviving active pod below a minimum of two.
Dependency closure repairs it. The live regression filters surviving active
allocations and checks the original tree, because the ordinary gang predicate
also counts Releasing tasks and would miss that defect.

Other focused checks cover effect-score agreement with the independent checker,
GPU/NUMA/claim-only moves, batch prerequisites, fallback beyond the bounded pool,
progressive unit queue resume, 64 real rejected simulations with clean rollback,
live success exactly at attempt 64, a work cap shared across two generators and
multiple probes, and nonrepeatable validation causing bounded replay rejection
and clean failure. Original admission, resize, policy and rollback checks remain.

## Benchmarks

Seven alternating baseline/candidate rounds ran the six original workloads
serially on the same Apple M3 Pro host, `-benchtime=3x -benchmem -count=1`,
with package concurrency disabled (`-p 1`). No test or lint jobs competed with
sampling. Session construction and the original full action cycles are included.
Original successful large-job allocation/eviction assertions remain unchanged.

| Existing workload | Nodes | Baseline median ms/op | Candidate median ms/op | Runtime change | Allocated-byte change | Review trigger |
|---|---:|---:|---:|---:|---:|---|
| LargeJobs | 100 | 225.580 | 157.124 | -30.35% | -53.37% | none |
| LargeJobs | 10 | 115.501 | 110.519 | -4.31% | -41.42% | none |
| ManySingleGPUJobsFullCycle | 100 | 910.973 | 1009.047 | +10.77% | +5.67% | runtime |
| ManySingleGPUJobsFullCycle | 10 | 122.001 | 124.007 | +1.64% | +0.19% | none |
| UnschedulableDistributedJob | 100 | 3202.130 | 2413.573 | -24.63% | -27.10% | none |
| UnschedulableDistributedJob | 10 | 127.063 | 129.195 | +1.68% | +11.50% | bytes |

The agreed `contractcheck.ComparePerformance` evaluated the actual repeated
samples. **Two review flags remain:** ManySingleGPUJobsFullCycle100 runtime
(+10.77%) and UnschedulableDistributedJob10 allocated bytes (+11.50%). They are
not waived or presented as passing the 10% threshold. The threshold is a
provisional review trigger, not automatic acceptance or rejection.

The successful 100-node large-job workload is 30.35% faster and allocates 53.37%
fewer bytes; the 10-node large-job case allocates 41.42% fewer bytes. These retain
their original successful workload assertions. The 100-node failure case uses
**80 simulations instead of 286** because its work cap binds: its 24.63% runtime
reduction is reduced exploration, with the general coverage tradeoff above.
The 10-node failure case uses 17 versus 16 simulations and allocates more memory.

A separate diagnostic profile of ManySingleGPUJobs100 was collected after the
official sample run, on both versions, without changing source. Sampled allocation
was about 725MB candidate versus 702MB baseline across the profiled run, with
priority-queue Push about 126MB versus 82MB. This supports additional queue/index
work as a contributor, not a complete causal attribution. CPU profiles were
dominated by runtime thread-wakeup/signaling (about 65%/60%); they do not isolate
a scheduler-function cause for the wall-time regression. Profiling timings are
not substituted for the official repeated samples. These regressions remain
tradeoffs for review; this branch is not a universal performance improvement.

An independent reviewer checked all 14 raw-log checksums, all 84 samples, median
triples, all 9 implementation hashes and strict-threshold verdicts. See
[samples and verdicts](solver-algorithms-benchmarks.json) and the
[adversarial performance audit](solver-algorithms-adversarial-review.md). Reproduce:

```sh
python3 docs/developer/solver-contract/run_rewrite_benchmarks.py \
  --baseline /private/tmp/kai-solver-rewrite-baseline \
  --candidate /private/tmp/kai-solver-contract \
  --logs /private/tmp/kai-algorithms-benchmark-replay \
  --output /private/tmp/kai-algorithms-benchmark-replay.json \
  --rounds 7 --benchtime 3x
```

Baseline is checkpoint `80415270`; candidate is this algorithm branch. The artifact
records code hashes because candidate HEAD during sampling is the parent commit
plus working-tree changes. All nine measured implementation hashes also match
the final functional-test artifact. No production source changed after sampling.


## Repository validation

`make validate` passed on the final staged algorithm source (exit0), including
manifest/license/mock generation, formatting, vet, Docker golangci-lint v2.11.3
(**0 issues**) and `git diff --exit-code`. No generated output changed. Final log:
`/private/tmp/kai-algorithms-validate.log`. `git diff --check` and local document
link checks passed as well. All nine implementation hashes match both the full
functional results and benchmark artifacts; production code did not change
between the final tests, repeated measurements and repository validation.

## Limits

The paired comparisons inspect individual solver invocations at documented fixture
boundaries, not every later integration round. Original multi-round action tests
still run. No dedicated cluster e2e suite ran for this rewrite.

Retained placement, specialized device/NUMA/storage ledgers, policy implementations
and Statement external commit/recovery are unchanged. Speculative rollback remains
conditional on successful undo; exceptional undo failure is not a clean Unknown.
No external atomicity, general starvation freedom, global optimality or heuristic
completeness is claimed. The unchanged TLA+ model's earlier 35-case results are
bounded contract-model evidence, not proof that this Go implementation refines it.
