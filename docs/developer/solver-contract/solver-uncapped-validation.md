<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Uncapped solver performance follow-up, 2026-12-06

Subsequent [current-main integration repairs](solver-main-integration-validation.md)
address newer upstream regressions. Measurements below describe commit `3574634c`.

The previous algorithm rewrite is committed at `531f362c` on
`codex/solver-algorithms`. This follow-up is on the separate branch
`codex/solver-performance-uncapped`. The original production baseline remains
checkpoint `80415270`; its frozen implementation files are unchanged.
The [agreed contract](decisions.md) remains the acceptance criterion.
This record supersedes the algorithm record's current performance conclusions;
the [earlier measurements](solver-algorithms-validation.md) remain historical evidence.

## Changes

Removed the global `max(64, 8 × selected task count)` simulation limit and its
`attempt_limit_exhausted` outcome. Original action/job/generator time budgets
remain unchanged. The heuristic frontier (16 queue pops, 24 expansions, 128
entries), four-alternative quality lookahead and at most four finalization replays
remain bounded; these are separate from the removed global simulation limit.

JobSolver now computes a failure fingerprint only when a prior failure can be
reused, or after the first failed trial has rolled back. Its first successful
trial avoids the hash and associated allocations. The original eligible victim
queue is still captured before any simulation. An exact structural clone supplies
the first generator without rebuilding and reheapifying that queue. Mutable heap,
queue history and parent structures are independent; comparator closures bind to
the clone's history. Subsequent generator construction uses the original factory.

The improvement generator materializes recorded-victim representatives only when
it emits a candidate. A qualifying unit candidate uses local scalar capacity
first, postponing the all-node scan until alternative search needs it. Fallback
plans with insufficient optimistic cluster-wide GPU capacity are skipped only
for ordinary whole-GPU requests and victims. The bound credits every node,
including inaccessible nodes, plus releasing and recorded capacity. Fractional,
memory-based, MIG, DRA, GPU-group and claim-dependent modes bypass this check.
Retained policy filters and actual placement simulation remain authoritative.

## Functional and quality checks

The final full run passed **26 packages**:

```sh
go test ./pkg/scheduler/actions/... \
  ./pkg/scheduler/plugins/nodelocalgreedy/... \
  ./pkg/scheduler/plugins/multinodegang/... \
  ./pkg/scheduler/test_utils/solver_comparison \
  ./pkg/scheduler/scheduler_util -count=1 -json
```

The [paired results](solver-uncapped-results.json) contain 167 fixture invocations,
237 solver attempts (223 admission, 14 resize), 207 successes and 30 Unknowns on
both implementations. All 30 candidate Unknowns now exhaust their generators.
The candidate retains all seven strict gains over the preserved baseline and
200 equal successful scores. Exact per-attempt comparison with the committed
algorithm artifact also confirms every previous success and quality score is
preserved. No existing fixture input, golden result or baseline implementation
was changed in this follow-up. There are 29 no-target fixture skips and 404
existing Pending-scratch projection diagnostics, recorded separately.

Regression checks exercise 120 rejected simulations, a successful plan after
more than 90 validation calls, exploration across generators/probes beyond the
former cap, clean rollback and bounded replay rejection. Queue tests compare
source/clone pop sequences, hierarchical and elastic queues, partial/exhausted
queues, mutation isolation and clone-specific comparator history. Capacity tests
cover exact fit, inaccessible-node overestimates, releasing/recorded credits and
29 special-mode bypass subcases.

## Benchmarks

Seven rounds used the original six workloads, original time-budget settings,
alternating baseline/candidate order, serial packages, and
`-benchtime=3x -benchmem -count=1` on the same Apple M3 Pro host. No test or lint
processes competed with official sampling. Baseline is checkpoint `80415270`.
Candidate is parent `531f362c` plus the 12 hashed source files in this follow-up.

| Workload | Nodes | Baseline median ms/op | Candidate median ms/op | Runtime change | Allocated-byte change |
|---|---:|---:|---:|---:|---:|
| LargeJobs | 100 | 191.670 | 149.110 | -22.20% | -53.44% |
| LargeJobs | 10 | 116.212 | 110.563 | -4.86% | -42.31% |
| ManySingleGPUJobsFullCycle | 100 | 692.361 | 696.820 | +0.64% | +1.66% |
| ManySingleGPUJobsFullCycle | 10 | 120.000 | 123.961 | +3.30% | -1.11% |
| UnschedulableDistributedJob | 100 | 2546.750 | 2666.808 | +4.71% | +5.78% |
| UnschedulableDistributedJob | 10 | 124.368 | 126.740 | +1.91% | +5.27% |

The agreed `contractcheck.ComparePerformance` evaluated all repeated samples:
**no runtime or byte regression exceeds the provisional 10% review threshold**.
The two earlier flags are reduced from +10.77% to **+0.64%** runtime for
ManySingleGPUJobs100, and +11.50% to **+5.27%** allocated bytes for the 10-node
failure workload. These are comparisons with each run's contemporaneous preserved
baseline, not a claim that all absolute timings are comparable between runs.
Small timing differences are not claimed statistically significant. Several
workloads remain slightly slower or allocate more than the original baseline;
this is not a universal performance improvement.

The uncapped 100-node failure workload performs **195 versus 286** baseline
simulations (the capped predecessor performed 80); its median runtime is +4.71%
and bytes +5.78%. The 10-node failure workload performs 15 versus 16. Skips result
from conservative negative-capacity checks and duplicate suppression, not a global
attempt-count cutoff. Cooperative deadlines and heuristic frontier bounds still
limit coverage; there is no completeness guarantee.

The [raw samples, checksums, hashes and checker verdicts](solver-uncapped-benchmarks.json)
contain all 84 measurements and checksums for all 14 raw logs. All 12 production
source hashes match the full functional-test artifact and the final tree.
Reproduce with:

```sh
python3 docs/developer/solver-contract/run_rewrite_benchmarks.py \
  --baseline /private/tmp/kai-solver-rewrite-baseline \
  --candidate /private/tmp/kai-solver-contract \
  --logs /private/tmp/kai-uncapped-benchmarks-replay \
  --output /private/tmp/kai-uncapped-benchmarks-replay.json \
  --rounds 7 --benchtime 3x
```

## Independent reviews

Two reviewers worked without inherited conversation context:

- [Independent correctness and quality review](solver-uncapped-independent-review.md).
- [Adversarial correctness and benchmark audit](solver-uncapped-adversarial-review.md).

Their reports distinguish independent executions/audits from the full suite and
benchmark sampling performed by the implementation agent.

## Repository validation

`make validate` passed (exit 0), including manifest/license/mock generation,
formatting, vet, Docker golangci-lint v2.11.3 (**0 issues**) and
`git diff --exit-code`. No generated output changed. Log:
`/private/tmp/kai-uncapped-validate.log`. `git diff --check` and local document
link checks passed. All 12 implementation hashes match tests, benchmarks and
final source; production source did not change after those runs.

## Limits

No dedicated cluster e2e suite ran. The original multi-round integration tests
ran; paired solver comparisons inspect documented invocation boundaries.
No TLA+ model changed or TLC run was repeated. Earlier model-checking evidence
is not a proof of Go refinement. Search remains heuristic and time bounded;
failure does not prove infeasibility. External commit/recovery and exceptional
undo-failure behavior remain unchanged.
