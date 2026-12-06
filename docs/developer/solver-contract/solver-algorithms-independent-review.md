<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Independent solver algorithm review

Reviewed the working production changes on `codex/solver-algorithms` in
`/private/tmp/kai-solver-contract`, 2026-12-06. This reviewer read the accepted
decisions, orchestration, retained simulation, candidate representation, new
bundle generator, final-effect scoring and refinement, and supplied findings
during implementation. This reviewer changed no production code.

## Source review

These are actual search changes: full selected-batch simulation precedes the old
prefix hints; default generators try independently selected victim bundles before
their frozen prefix fallback; complex accepted results undergo bounded comparison
using their live final effects. This differs materially from the previous
candidate-stream-preserving refactor.

The best-first heap uses distinct victim jobs, selected pods and frozen local
victim ranks as ordering heuristics. Those values are not lower bounds on the
accepted final score: cancellation, reservation movement and restoration can
change every relevant count. The implementation does not use them as an
optimality certificate. Actual comparison uses detached pre-search placements,
distinct job UIDs, real-pod eviction effects, reservation/device/NUMA movement and
descending ranks. Target tasks are excluded from victim quality.

Atomic batch preservation alone is insufficient for elastic jobs. A later batch
is peeled from the residual job after earlier batches; selecting that residual
core alone can leave an invalid original gang. The reviewed generator now closes
seeds and expansions over earlier same-job batches before deduplication/scoring.
Its task-set deduplication also preserves representative batch partitions.

The final improvement pool is bounded to 16 queue pops, 24 frontier expansions
and 128 queued states. The old candidate stream remains available after these
bounds. These caps do not prove completeness: fallback can still lose time to
earlier improvement work under a finite cooperative budget. The existing paired
fixtures must establish the promised no-worse result for their actual budgets.

Refinement evaluates up to four alternatives after discarding the incumbent,
clones trial node maps, and keeps a detached candidate certificate with batch
partitions. It retains the original certificate if the improved winner cannot be
replayed. Every successful replay passes the retained validator and final-batch
acceptance again and must score no worse than that certificate's observed score.
Finalization can make up to two replays per retained certificate, outside the
exploration deadline; this is cooperative budgeting, not a hard wall-clock limit.
Finite replay retries cannot guarantee recovery of every previously observed
result if retained placement behavior is nondeterministic.

The early exit for a one-job, at-most-one-pod, zero-relocation incumbent is an
explicit heuristic, not a mathematical optimum claim. The search compares a
bounded continuation of the current generator, rather than optimizing all
registered generators or placements.

## Findings addressed during review

- Broadened the original refinement early exit so one-job incumbents with many
  pod evictions can still improve.
- Retained the original candidate as a replay fallback and checked replay score.
- Cloned independent trial node maps; successful speculative simulations add
  victim nodes to their supplied map independently of statement rollback.
- Preserved candidate batch partitions in deduplication and copied certificates.
- Added budget checks to the frozen-rank queue drain and preserved generator
  names and solved outcomes in refinement metrics.

## Independently executed checks

The following passed on the reviewed working tree in 15.3 seconds:

```sh
GOCACHE=/private/tmp/kai-contract-go-cache go test \
  ./pkg/scheduler/actions/common/solvers/... \
  ./pkg/scheduler/plugins/nodelocalgreedy/... \
  ./pkg/scheduler/plugins/multinodegang/... \
  -run 'TestQuality|TestBundleSearch|TestGeneratorRewrite|TestAlgorithmAdversarial|TestContract' \
  -count=1
```

Packages reporting `[no tests to run]` compiled without matching tests; this is
not a full-suite claim. The executed tests include independent comparator
agreement, final placement identities, elastic dependency closure, original gang
acceptance and fallback beyond the bounded pool.

## Validation limits

This source review found no additional blocking defect after the changes above.
It does not establish global optimality, complete search or Go refinement from
TLC. Rollback remains conditional on successful retained undo operations.

Generator tests that inspect emitted victim sets establish candidate generation,
not a final-effect quality win. A quality claim needs a real default-generator
solver/action fixture with accepted simulation and independent final-effect
capture. Runtime claims need repeated equivalent workloads, identical budgets,
per-workload success/quality and actual simulation counts, including refinement
and replay. Lower runtime from missing attempts is not an improvement.

The root agent owns the full paired-suite results, real quality-win evidence,
repeated benchmarks and `make validate` report. This reviewer has not independently
repeated those broader runs and does not infer their completion from source tests.

## Final optimization source audit

The final performance-driven changes were reviewed from source without starting
additional tests or benchmarks, while the root ran performance measurements.
The earlier independently executed command above predates these optimizations;
it must not be represented as an independent execution of the final tree.

The initial victim queue is retained before simulation, preserving its initial
eligibility. Rank draining and detached active-placement capture are deferred
until just before the first full-batch trial containing multiple victim tasks.
All earlier failed simulations and successful prefix probes have already been
discarded at this point. Conditional on retained undo succeeding, the observer
therefore sees the common pre-search placements. The queued policy comparators
still operate on restored live objects when the held queue is drained; this is
not an immutable copy of every scheduler policy input.

Unit plans can succeed without materializing the observer or running refinement.
The progressive unit fast path preserves the residual queue, pop count, elastic
prerequisite masks and emitted candidate identity. A later request resumes pool
construction rather than restarting or losing the unvisited alternatives. Scalar
capacity is checked before constructing a candidate, and the same retained
filters and simulation still decide validity. Raw unit cost is a heuristic,
not a proof that the final placement cannot improve.

The final failure fingerprint hashes the canonical pending set, combined
recorded/potential victim set, all victim representative partitions and the union
of starting nodes with victim nodes. The retained simulator combines both victim
sources and adds those nodes before placement, so the key can share failed-plan
hints across direct and prefix-recovery routes. Membership and partitions remain
canonical sets. This is stronger context separation than the frozen baseline,
but still heuristic failure memoization: order-sensitive retained behavior may
make two canonicalized attempts differ. Neither the implementation comment nor
this review claims those sets prove equivalent infeasibility.

The refinement deadline callback is read through the shared context by the
default generators and restored with `defer`. Replay retains the initial generator
name for metrics; successful lookahead attempts are labeled solved. Finalization
remains bounded recovery outside the exploration deadline.

The real `TestAlgorithmReducesActualDisruptedJobs` fixture was reviewed from
source. It runs each default factory separately with the retained reclaim policy
validator and simulator, asserts two baseline disrupted jobs versus one candidate
job, and invokes `CompareFixture` for independent final-effect validation. It is
a real simulation witness, unlike an emitted-candidate-only assertion. The root
reported that this fixture passed; this reviewer did not execute it separately.

No additional blocking source defect was found in this final audit. The smaller
bounds and lazy observer do not remove the need for the root's final paired-suite
coverage and quality checks or repeated comparable performance measurements.

## Final work-bound and hint-path source audit

The last source-only audit also reviewed the explicit per-job simulation bound:
`max(64, 8 * selectedTaskCount)` search simulations, shared across direct attempts,
relaxed prefix probes, generators and improvement trials. Actual simulator calls
increment the counter; failed-plan memo hits do not. Up to four finalization
replays have a separate counter and still increment simulation metrics. A live
accepted incumbent is returned without discard when the search allowance has
already run out. Attempt exhaustion returns `attempt_limit_exhausted` without a
statement, stops this job's remaining generator/probe search and does not itself
exhaust the enclosing action's time budget. Other jobs retain their own search
allowance. The existing minimum job time allowance remains in `BeginJob`.

This count bound is an explicit coverage trade: a case needing an additional
attempt may become Unknown while wall-clock budget remains. Passing known
successful fixtures does not eliminate that possibility for untested cases.
Failure-workload speedups caused by this cap must be reported as less search work,
not as equivalent-coverage efficiency or evidence of infeasibility. Preserve
per-workload solved/Unknown outcomes, quality and actual simulation counts beside
runtime measurements.

Relaxed hint probes now use the frozen prefix factories, while full-batch
candidates retain the new independent-bundle domain. Partial probes cannot
transfer statement ownership or establish final quality. Victim representative
trees are cloned lazily when a capacity-qualified bundle is materialized, and
reused thereafter; raw task batches and prerequisite closure remain available
before cloning. These changes preserve the stated bounded-search interpretation.

No additional blocking source defect was identified. Final executions and final
fixture totals remain owned by the root and other execution reviewer; this audit
did not run CPU-intensive tests alongside their measurements.
