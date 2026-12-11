<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Solver rewrite validation, 2026-12-06

This records refactor `7885c6f8`. The later [algorithm rewrite](solver-algorithms-validation.md)
has new search strategies and separate quality/performance evidence.

The rewrite lives on `codex/solver-rewrite`, based on checkpoint `80415270`.
The accepted [decisions](decisions.md) and [specification](specification.md)
define its acceptance criteria. Frozen pre-rewrite implementations remain runnable
alongside the candidate. No API module, placement simulation, policy validator,
Statement operation, external commit or recovery implementation changed.

## Implemented behavior

JobSolver now separates generator traversal, speculative hint probes and final
acceptance. It preserves the existing generator ordering, repeated-failure cache,
exponential/bisected prefix hint schedule and cooperative action/job/generator
budgets. Each generator's deadline spans all of its probes. Minimum job allowance
still comes from the retained budget implementation.

Only the full selected batch can transfer statement ownership. Admission acceptance
checks every selected task's actual final allocation, the original gang hierarchy,
and increased active-used count. Resize instead checks the real task on its
original node with the retained growth-capacity predicate and returns success
without requiring task-count progress. This deliberately fixes the old raw
`false` plus live resize-statement combination. Existing resize callers already
consume the returned statement; their commit/recovery path is unchanged.

Acceptance is composed into the retained simulation validator, so rejection
uses the existing statement and feasible-node rollback paths before another
candidate is evaluated. Prefix statements are discarded and their live ownership
cleared; hints contain victim metadata only. Failed prefixes no longer suppress
an independent full-batch attempt, unless a terminal budget/no-generator result
requires stopping. Search is still bounded and heuristic, and returns the first
accepted full candidate. It does not claim global lexicographic optimization.

NodeLocalGreedy now streams one node candidate per request instead of eagerly
constructing all siblings. It retains node order, victim-set deduplication,
whole-job victim selection and recorded representatives. MultiNodeGang uses an
explicit first/next transition and permanent exhaustion; it retains the shared
bounded prefix emitter, atomic victim batches and eager construction at the same
budget-check boundary. The complex shared candidate filters/emitter and all
specialized simulation remain retained components.

## Preserved baseline

The following copies preserve checkpoint `80415270` behavior:

- `pkg/scheduler/actions/common/solvers/baseline_job_solver.go`:
  `NewBaselineJobsSolver`.
- `pkg/scheduler/plugins/nodelocalgreedy/baseline_generator.go`:
  `NewBaselineNodeLocalGreedyGenerator`.
- `pkg/scheduler/plugins/multinodegang/baseline_generator.go`:
  `NewBaselineMultiNodeGangGenerator`.

They are not registered as production defaults. The paired helper's `Baseline`
entry point installs frozen factories on its independently built session only,
then restores the original registrations. `Current` invokes the rewritten default.
A regression uses panic-trap candidate factories to demonstrate that baseline
search does not call them and that the candidate registrations are restored.

Both independent reviewers mechanically compared these copies with the checkpoint.
After reversing identifier renames, generator sources match exactly; JobSolver
also matches except removal of the duplicate shared queue type declaration/import.
Retained budget, portfolio, simulation and policy dependencies are shared explicitly.
The detached worktree `/private/tmp/kai-solver-rewrite-baseline` at `80415270`
additionally runs the original complete action benchmarks without rewrite code.

## Comparison harness and existing tests

Command:

```sh
go test ./pkg/scheduler/actions/... \
  ./pkg/scheduler/plugins/nodelocalgreedy/... \
  ./pkg/scheduler/plugins/multinodegang/... \
  ./pkg/scheduler/test_utils/solver_comparison -count=1 -json
```

All **25 packages passed**. This includes complete action suites and their original
multi-round assertions, both rewritten plugin suites, independent-effect checker
regressions and the frozen-baseline comparisons. See
[machine-readable outcomes and scores](solver-rewrite-results.json).

| Paired existing reclaim coverage | Result |
|---|---:|
| Fixture invocations | 165 |
| Admission attempts | 221 |
| Resize attempts | 14 |
| Baseline successful attempts | 205 |
| Candidate successful attempts | 205 |
| Successful attempts with equal quality scores | 205 |
| Baseline Unknown / candidate Unknown | 30 / 30 |
| No-target fixture-boundary skips | 29 |

Every existing successful baseline attempt remained valid, policy-accepted and
no worse; the observed score tuples were all equal. Every Unknown on both sides
reported `generators_exhausted`. Unknown still does not prove infeasibility.
The 400 raw Pending-scratch diagnostic observations follow the already documented
[effective rollback projection](comparison.md); they are not leaked active state.

Additional focused regressions establish:

- A generator that misses the one-task prefix but supplies a valid full batch:
  frozen baseline returns Unknown; candidate succeeds. This is a synthetic
  heuristic regression, not a newly solved production incident.
- A feasible relaxed representative cannot transfer a statement for an incomplete
  original gang. Rejection leaves no statement or retained allocation/eviction;
  the same stream can continue to a valid full candidate.
- Resize can return true and a live statement without increasing task count.
  The existing live deferred-resize comparison separately requires actual reclaim
  to make growth feasible.
- Thirty-two bounded generator-stream fixtures compare frozen and candidate
  victim identities and representatives across node counts, elastic/gang victims,
  and recorded/no-recorded victims. Lifecycle checks cover permanent exhaustion
  and the preserved eager/lazy construction boundaries.

Final-effect scenario reconstruction, initial eligibility/core protection,
reservation/device/NUMA/claim identity, admission/resize validity and scoring remain
independent of solver-supplied ScenarioInfo. The small live contract fixtures now
also run frozen baseline against candidate rather than candidate against itself.

## Benchmarks

The original existing action/full-cycle benchmarks ran on separate worktrees,
serially on the same Apple M3 Pro host with identical default configuration and
budgets. Seven paired rounds alternated baseline/candidate order; each sample
used `-benchtime=3x -benchmem -count=1`, with package execution serial (`-p 1`).
Session construction is included equally, matching the original benchmarks.

| Existing workload | Nodes | Baseline median ms/op | Candidate median ms/op | Runtime change | Allocated-byte change |
|---|---:|---:|---:|---:|---:|
| LargeJobs | 100 | 218.957 | 216.507 | -1.12% | +0.03% |
| LargeJobs | 10 | 117.518 | 115.448 | -1.76% | +0.51% |
| ManySingleGPUJobsFullCycle | 100 | 881.376 | 875.207 | -0.70% | +0.12% |
| ManySingleGPUJobsFullCycle | 10 | 124.021 | 123.528 | -0.40% | +0.72% |
| UnschedulableDistributedJob | 100 | 3060.127 | 3070.543 | +0.34% | -0.82% |
| UnschedulableDistributedJob | 10 | 128.175 | 129.084 | +0.71% | -3.42% |

The existing `contractcheck.ComparePerformance` evaluated these actual repeated
series: **none** triggers the agreed strictly-greater-than-10% runtime/byte review.
These small runtime differences are measurements, not claims of statistically
significant speedups. The samples do not establish production latency, every
cluster size or host stability. No score/coverage requirement was relaxed for
performance. Original large-job benchmarks retain their successful allocation
and eviction assertions; full-cycle benchmarks retain their complete action flow.

[Samples, medians, custom metrics, source hashes and review verdicts](solver-rewrite-benchmarks.json)
are committed. Raw log paths/checksums are included. Reproduce with:

```sh
python3 docs/developer/solver-contract/run_rewrite_benchmarks.py \
  --baseline /private/tmp/kai-solver-rewrite-baseline \
  --candidate /private/tmp/kai-solver-contract \
  --logs /private/tmp/kai-solver-rewrite-benchmark-replay \
  --output /private/tmp/kai-solver-rewrite-benchmark-replay.json
```

The baseline must stay at checkpoint `80415270`; the candidate must contain this
rewrite. Run without competing test/lint/benchmark jobs. The report records hashes
of all three candidate implementation files; these were unchanged throughout
functional validation and benchmark sampling. Afterward lint found an unused
logging type/method left by the rewrite; removing it and its unused import changed
no executable solver path. Affected solver/plugin/checker suites passed again.
Artifacts distinguish sampled source hashes from final source hashes for that
cleanup. An independent reviewer audited all 84 raw samples, all log hashes,
all median triples and the threshold verdicts; those checks agreed with this report.

## Repository validation

`make validate` passed on the final staged rewrite with exit code 0, including
manifest/license/mock generation, formatting, vet, Docker golangci-lint v2.11.3
(**0 issues**) and `git diff --exit-code`. No generated output changed.
Final log: `/private/tmp/kai-solver-rewrite-validate-final.log`.

The initial run found only the unused logging formatter discussed above. After
that cleanup the affected solver/plugin/checker suites passed again, then the
complete validation target passed. `git diff --check` and local documentation
link checks also passed. An independent source diff confirmed the cleanup changed
no search, simulation or budget behavior.

## Independent reviews

Two reviewers received fresh tasks without conversation history, independently
read the contract/source and ran focused tests. Neither authored the production
rewrite. Reports distinguish independently executed checks from root full runs:

- [Independent solver rewrite review](solver-rewrite-independent-review.md).
- [Adversarial solver rewrite review](solver-rewrite-adversarial-review.md).

Review corrected a potential feasible-node leak by moving final acceptance inside
retained validation, and preserved MultiNodeGang's original construction/budget
boundary. An unused alternative benchmark helper was removed after review found
weaker fixture isolation; performance uses the original benchmark implementations.
No blocking finding remains within the reports' stated scopes.

## Verification limits

The tests compare solver invocations at defined fixture boundaries; they do not
compare every later integration round. Original multi-round tests still run.
Cluster e2e tests were not run against a dedicated cluster for this rewrite.

Physical fit, every internal atomic operation trace and specialized device,
NUMA, claim and storage ledgers still depend on retained simulation and specialized
tests. Effective speculative rollback is conditional on successful undo:
`Statement.Discard` still ignores undo errors. No external atomicity, general
starvation freedom, heuristic completeness or global optimality is promised.
The TLA+ files are unchanged; their prior 35-case results remain bounded model
evidence, not a proof that this Go implementation refines the model.
