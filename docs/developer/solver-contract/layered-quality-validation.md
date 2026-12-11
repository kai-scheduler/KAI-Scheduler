<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Direct victim priority and downstream quality validation

This correction implements the user-confirmed ordering in contract version 0.4.
Direct effects are ranked before all downstream costs, using separate frozen
atomic eviction batches. Descending unique batch indices protect later victims:
`{1,2}` beats `{0,3}`, even if fewer jobs would be disrupted by the latter.
Elastic surplus and the same job's core have distinct batch positions, following
retained hierarchy and comparator order rather than a new global elasticity rule.

A direct victim is an actually affected task whose original node is a selected
reclaimer task's final node. Resize uses the original selected node. Existing,
unselected target placements do not create root edges. This is the confirmed
node association, not exact resource provenance. Every remaining affected task
is charged to the secondary score, including off-root gang companions and
collateral effects. A job with direct and secondary members contributes once to
the secondary job count when a secondary member is affected.

The secondary tuple remains disrupted jobs, actual pod evictions, relocated
victim tasks/reservations and descending frozen job ranks. Same-node GPU/claim/
NUMA changes remain relocations. Cancelled operations contribute nothing.

## Implementation and coverage

Default bundle exploration now protects later batch positions before raw cost.
Successful alternatives are compared against actual pre/post state. A direct-only
incumbent with zero secondary cost still receives refinement; a custom or later
single-victim plan cannot bypass priority scoring. The existing first-unit queue
peek shortcut remains available. Batch capture checks cooperative job deadlines.
Repeated elastic residual cloning can still require quadratic work for a very
large elastic job; checks occur between batches, not inside retained helpers.

The independent checker reconstructs effects and direct membership from frozen
input and observed output, not supplied ScenarioInfo. It rejects missing direct
batch ranks. Production conservatively assigns an unknown rank the maximum
integer; retained eligibility and complete queue capture remain necessary.
Baseline artifact version 2 preserves batch metadata and rejects legacy version 1.
All `baseline_*` implementations remain unchanged.

The full three-package capture passed 238 paired attempts: **208 successes,
30 Unknowns, 207 equal successful scores and one strict secondary improvement**
against the frozen original implementation. There are 168 fixture invocations,
224 admission attempts, 14 resize attempts and 29 no-target skips. Unknown is not
an infeasibility certificate. Original action and multi-round integration
assertions ran alongside these comparisons. The raw log, exact per-attempt scores,
source hashes and fixture totals are recorded in
[layered-quality-results.json](layered-quality-results.json).

An independent historical overlay ran old solver `6df95321` through the corrected
checker without changing solver/policy code or relaxing validation gates. The
236 shared attempts give **five primary improvements, 201 equal successful
scores and the same 30 Unknowns**, with no missing attempt, baseline mismatch,
lost success or same-primary secondary regression. Five old catalog choices were
priority violations: two elastic cases chose `[2,0]` instead of `[1,0]`; two basic
GPU cases and one fractional case chose `[2]` instead of `[1,0]`.

Those apparent flat-score gains are intentionally not preserved. Four existing
test files regain upstream main's expectations. Two elastic e2e predicates now
require one original surviving pod per victim job, preserving UID/node and the
requesting pod's Scheduled check. The two-generator regression also requires the
earlier pair rather than the later one-job gang.

The genuine downstream gain is preserved in both old and corrected solvers:
retained quota policy requires direct victim A to be restored elsewhere. The
original baseline then evicts B+C; both rewrites use D instead. Direct ranks stay
`[3]`, while secondary disrupted jobs and evicted pods each improve **2 to 1**.
No fabricated validator or weakened result gate establishes this gain.

## Formal and independent checks

The reviewed TLC suite passes **77/77** checks: 25 positive, 29 exact-invariant
mutations and 23 nonvacuity witnesses. Six TLC runner classifier tests pass.
An independent review caught an impossible cross-job atomic batch in a fixture;
it was corrected, a same-batch/same-job invariant added, and all 77 rerun with
matching hashes. See [TLC evidence](tlc-validation.md) and
[tlc-results.json](tlc-results.json). These are bounded model checks, not a Go
refinement proof.

Independent Go tests cover direct-only refinement, selected root identities,
chains/shared dependencies, collateral, split jobs, resize, same-node GPU/NUMA,
reservations and cancellation. The checker, adapter, solvers, helper and all
reclaim/preempt action and integration packages pass targeted verification.
Both updated e2e packages compile; live results are tracked in PR checks.

Full `make test` passed, including Helm chart checks and Docker-backed Linux ARM64
Go tests. `make validate` passed generation, license checks, mock generation,
formatting, vet, lint (zero issues) and the final clean-worktree diff check.
The corrected generator test also verifies that earlier batches are explored
first while later gangs remain available as atomic alternatives.

## Performance check

Six existing workloads ran in six alternating baseline/candidate rounds, one
iteration each, with GOMAXPROCS=4 after compilation prewarming. Main is frozen at
`f02caaa0`. This is local Darwin ARM64/Apple M3 Pro evidence, not native Linux.
No unrelated tests, builds, lint or TLC ran during timing. Source hashes are
post-run identification of the tested working tree, not independent proof of
its measurement-time contents. See
[layered-quality-benchmarks.json](layered-quality-benchmarks.json).

| Workload | Main ms/op | Candidate ms/op | Runtime | Bytes |
| --- | ---: | ---: | ---: | ---: |
| Unschedulable 10 nodes | 126.130 | 125.448 | -0.54% | +5.21% |
| Unschedulable 100 nodes | 3295.809 | 3442.757 | +4.46% | +5.63% |
| Large jobs 10 nodes | 113.115 | 110.099 | -2.67% | -39.08% |
| Large jobs 100 nodes | 224.580 | 163.426 | -27.23% | -52.53% |
| Single GPU 10 nodes | 119.784 | 119.961 | +0.15% | -3.11% |
| Single GPU 100 nodes | 915.319 | 907.466 | -0.86% | -1.32% |

An independent auditor verified all 72 rows, 12 raw-log hashes, alternating order,
iteration counts and medians. No tested runtime or byte increase exceeds the
provisional 10% review threshold. Six one-iteration samples are provisional;
unschedulable-100 baseline runtime spans 11.95% from minimum to maximum.
Historical flat-objective reports remain historical and do not certify this policy.
