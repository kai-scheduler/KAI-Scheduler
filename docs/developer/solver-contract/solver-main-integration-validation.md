<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Current-main integration and make test repairs, 2026-12-06

The solver branch at `3574634c` was tested by PR #2902 against main `f02caaa0`.
That main includes `61f158ea`, moving stale-victim completion into JobSolver and
restricting node-derived scenarios to relevant atomic batches, plus new tests.
Those changes and tests were absent from the earlier standalone solver checkout.
The earlier targeted 26-package results remain evidence for that original tree,
not for the newer CI merge. This follow-up merges current main into the branch
and repairs the two reproduced integration regressions.

## Reproduced failures

The completed Validate & Test job failed in:

- `TestJobSolverAddsVictimsLeftStaleForPreemptAndReclaimOnly`, reclaim/preempt:
  the same completed whole-job eviction was simulated twice because stale closure
  appended another representative partition to the core-only plan.
- `TestReclaimElasticVictimEvictsOnlyNodeLocalPods`, both sizes: reclaim succeeded,
  but disrupted 5 or 11 victim pods instead of two on its selected node.

Exact failures were reproduced locally before fixes:
`/private/tmp/kai-solver-ci-reproduce.log`. The upstream tests and all existing
fixture expectations remain unchanged in this follow-up.

## Repairs

Surplus batches from the retained eviction collector are independently selectable;
only its final core keeps all prior removals as prerequisites. Node-local seeds
must share a node before prerequisite closure, preventing a whole-job seed from
combining unrelated surplus nodes. Core closure can still include off-node
prerequisites required to preserve the gang.

When stale completion adds leftover tasks, the completed potential portion of
that job becomes one atomic representative. Existing recorded representatives
and unexpanded jobs retain their partitions. Equivalent whole-job descriptions
therefore share a search fingerprint without dropping atomic partitions from the
fingerprint globally. A negative pre-completion GPU bound no longer rejects
partially selected victim jobs during reclaim/preemption: later completion may
add missing victim capacity. Fully selected jobs retain the fast negative bound.
Quality lookahead applies the same stale completion before
simulation as ordinary search; winning certificates retain those partitions.

## Checks

`make test` passed on the final source (exit 0): **234 Helm tests and 192 Go
package test results**, including Docker/Linux coverage and envtest. Log:
`/private/tmp/kai-solver-make-test-final.log`. The earlier diagnostic full run
exposed one overly restrictive assertion in the rewrite-added
`TestBundleSearchPreservesElasticPeelingPrerequisites`: it required every surplus
choice to be a literal queue prefix. That test now checks original survivor gang
validity plus mandatory full dependency closure whenever final-core tasks are
selected, for both generators at sizes three and five. Its full-eviction
reachability assertion remains. The independent reviewer approved that correction;
upstream tests, fixture inputs and all scheduling golden results remain unchanged.

The [independent review](solver-main-integration-review.md) added four adversarial
checks: recorded/unrelated atomic partition preservation and idempotence;
exhaustive dependency-closed hierarchical surplus subsets; stale completion in
quality lookahead; and fallback capacity before stale completion. Each fails with
its corresponding unfixed code under isolated Go overlays and passes with these
repairs. Existing specialized/ordinary capacity tests also pass.

The complete paired corpus passes again: **167 fixture invocations, 237 attempts
(223 admission / 14 resize), 207 successes, 30 Unknowns, seven strict gains and
200 equal successful scores**. Every prior successful candidate score at
`3574634c` is retained or improved; all prior successes remain successful. The
baseline outcomes and scores also match the earlier artifact exactly. All
Unknowns exhaust their generators. The three packages were rerun in full with
JSON output: `/private/tmp/kai-solver-main-quality.jsonl`. See the
[per-attempt results and 14 source hashes](solver-main-integration-results.json).
No fixture was dropped to obtain these counts.

## Benchmarks

Seven alternating baseline/candidate rounds, serial packages, original defaults,
`-benchtime=3x -benchmem -count=1`, same Apple M3 Pro host, with no competing test
or lint processes. Full baseline worktree remains `80415270`. Candidate HEAD
was `3574634c` plus the pending merge of `f02caaa0` and these fixes; all 14
implementation hashes match the quality artifact and final source.

| Workload | Baseline median ms/op | Candidate median ms/op | Runtime change | Allocated-byte change |
|---|---:|---:|---:|---:|
| LargeJobs_100Node | 218.866 | 156.554 | -28.47% | -53.41% |
| LargeJobs_10Node | 117.097 | 111.789 | -4.53% | -41.72% |
| ManySingleGPUJobsFullCycle_100Node | 895.011 | 902.769 | +0.87% | +1.65% |
| ManySingleGPUJobsFullCycle_10Node | 123.706 | 125.285 | +1.28% | -1.11% |
| UnschedulableDistributedJob_100Node | 3121.912 | 3386.202 | +8.47% | +6.77% |
| UnschedulableDistributedJob_10Node | 128.171 | 130.190 | +1.58% | +5.31% |

[All 84 samples, 14 raw-log checksums and checker verdicts](solver-main-integration-benchmarks.json).
The agreed `contractcheck.ComparePerformance` reports no runtime or byte
regression above the provisional 10% review threshold. Small runtime differences
are not claimed statistically significant. This is not a universal performance
improvement. Original time budgets remain unchanged and no global simulation-count
cap exists. Failure100 still runs 195 versus 286 baseline simulations; Failure10
runs 15 versus 16.

## Repository validation

`make validate` passed (exit 0): generation, licensing, mock generation,
formatting, vet, Docker golangci-lint v2.11.3 and `git diff --exit-code`.
No generated output changed. Log: `/private/tmp/kai-solver-main-validate.log`.
Local document links, `git diff --check`, and all 14 final source hashes pass.
No production source changed between final full tests, paired capture, repeated
benchmark samples and repository validation. Earlier TLA+ model evidence is
unchanged and is not a proof of these Go repairs. No new cluster e2e run was
performed locally for this follow-up.


Earlier [uncapped results](solver-uncapped-validation.md) describe the historical
`3574634c` tree. This follow-up has different source hashes; those earlier timings
are not fresh measurements of these repairs.
