<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Linux reclaim performance investigation, 2026-12-06

Target: `BenchmarkReclaimManySingleGPUJobsFullCycleWithMinRuntime_500Node`.
The fixture has 500 nodes, 4,000 running jobs and 4,000 pending jobs. Its minimum
runtime is 30 seconds; running jobs start one minute ago, so the policy adds no
wait. Session construction and all five scheduling actions remain timed.

The production optimization removes the reproducible allocation regression:
allocated bytes change from about **2.43% above main to 0.29% below main**.
Completed timing comparisons support runtime parity; they do not demonstrate a
runtime speedup or establish the cause of the historical **54.52%** slowdown.
The original preserved baseline implementations remain unchanged.

## Timing evidence

| Cohort | Main seconds/op | Candidate seconds/op | Runtime difference |
| --- | ---: | ---: | ---: |
| Historical CI, original PR | 22.50 | 34.77 | +54.52% |
| Native AMD64, integrated PR before optimization | 29.505 | 30.225 | +2.44% |
| Native AMD64, optimized | 34.347 | 34.272 | -0.22% |
| Native AMD64, optimized repeat | 31.608 | 31.741 | +0.42% |
| Native AMD64, optimized with separate trace stream | 26.277 | 26.330 | +0.20% |
| Standard CI, optimized | 25.73 | 25.78 | No significant difference, p=0.937 |

Native diagnostic cohorts use six alternating pairs of prebuilt binaries, one
complete cycle per fresh process, GOMAXPROCS=4 and no profiling. Each cohort
compares its own main and candidate samples. CPU models and execution conditions
differ across cohorts; absolute elapsed times across rows are not a before/after
optimization measurement. Profiles run separately from timing samples.

The standard CI row uses the normal `make benchmark` workflow: default duration,
six counts and the complete package history, candidate first then main. Its
allocated bytes decrease 0.29%, and allocations decrease 0.49%. The same run
retains the rewrite's LargeJobs improvements (3.54% to 66.41% faster across six
sizes); the ordinary 100-node single-GPU case is 6.94% slower in this run, below
the agreed provisional 10% review threshold. It is not an interleaved process
comparison, and counts within a process share history.

- Historical comparison: original PR `3574634c`, main `f02caaa0`, run `47673602928`.
- Before optimization: integrated PR `b5b33af2`; diagnostic-only `41da86ae`
  changes no production Go source; native run `47682434832`.
- Production optimization: `4c597ea3`; native run `47686107262`.
- Production-identical repeat: `b503d3b5`; native run `47687710731`.
- Production-identical split-capture cohort: `4c8dbd43`; native run `47690684470`.
- Standard optimized CI: [run 47687710725](https://github.com/kai-scheduler/KAI-Scheduler/actions/runs/47687710725).
- [Timing samples, binary/log hashes and GC summaries](solver-linux-perf-measurements.json).

## What changed

JobSolver still obtains the eligible victim queue before speculation. The default
generator can inspect its first victim without consuming the queue or cloning
all entries. This applies only to a single pending task and a single-task victim,
without recorded victim hints or elastic residual batches. Existing eviction
selection, capacity filters, placement simulation and final validators still run.

A rejected candidate resumes ordinary search from the starting queue and avoids
emitting the same plan again. Complex or custom generators retain structural
queue copies. Before rank capture consumes the reference queue, an unrequested
mutable copy is preserved for custom generators. The refinement node-map copy is
also delayed until needed, before a scored simulation can add nodes. Callback
restoration and reuse are covered by adversarial tests. No simulation cap,
placement policy, quality objective, commit or rollback behavior was introduced.

## CPU and GC findings

Separate local Linux ARM64 profiles show approximately **129 MiB** attributed to
`PriorityQueue.CopyItemsFrom` in the unfixed cycle disappears after optimization.
Whole-process collections are 78 versus 76 in that diagnostic pair, with similar
background mark CPU and the same 94 MiB peak live heap. These instrumented elapsed
times are not timing samples.

Native optimized profiles have 75 GC cycles and 94 MiB peak live heap on both
sides. Background mark CPU is 1,632.27 versus 1,646.12 ms in the first cohort;
the repeat is also similar. This does not support a large GC improvement claim.
GC totals include startup/framework and final memory-profile collections.

The partial earlier history profiles also do not support an explanation based
primarily on blocked/descheduled time: target-wrapper sampled CPU broadly tracks
elapsed time. Shared victim-filtering, minimum-runtime and ordering paths account
for much of the difference. CPU samples do not count instructions or establish
whether frequency, cache behavior, work counts or other conditions caused it.
They cannot recover the historical CI host's missing telemetry.

## Full process history and cleanup controls

The original workflow executes all 12 reclaim benchmarks, six counts each, in
one process. Earlier rewrite speedups cause more loop iterations and therefore
more sessions before the final benchmark. Both versions' original benchmark
helpers leave scoring pools and informer factories running. This is a concrete
resource-lifetime defect in the shared harness; its responsibility for the
historical branch differential is not established.

The final native replay uses frozen main `f02caaa0` and original PR `3574634c`,
plus identical cleanup overlays for each. Cleanup closes sessions outside timers
and stops informers at benchmark-invocation cleanup. Original scheduling inputs,
actions, assertions and timed controller Finish remain intact. Teardown mock
calls have exact counts. DRA tracker cleanup is outside this experimental scope.
These overlays are controls, not production test-helper changes.

Identical TestMain overlays collect post-run memory and goroutine stacks after
all benchmark timers stop. Identical separate outcome tests check all 8,000 jobs,
4,000 evictions and pipelines, original victim nodes, per-node 8+8 task counts,
and final GPU ledgers. Benchmark MaxTimes alone is insufficient for that proof.

[Final native replay, run 47690684470](https://github.com/kai-scheduler/KAI-Scheduler/actions/runs/47690684470/job/146212226255)
passed all 288 benchmark measurements and all four separate outcome audits.

| Snapshot | Target median seconds/op | Post-run goroutines | Whole-history GC cycles |
| --- | ---: | ---: | ---: |
| Main | 30.704 | 4,118 | 1,048 |
| Original PR | 30.346 | 4,815 | 941 |
| Original PR with cleanup | 30.063 | 3 | 1,315 |
| Main with cleanup | 29.890 | 3 | 1,415 |

The original PR is 1.17% faster in the original-harness block and 0.58% slower
with cleanup. Cleanup changes target medians by -0.93% for PR and -2.65% for main.
These small, ordered diagnostic differences do not explain the historical 54.52%
gap. The controls establish removal of the retained roots, not responsibility
for that historical differential. Smaller retained heaps can increase GC count;
counts alone do not quantify GC cost. Post-run heaps are 47.00 / 50.05 / 25.98 /
26.48 MiB, respectively.

Every outcome audit proves 4,000 evictions, 4,000 pipelines, 4,000 solver starts,
original victim nodes, per-node 8+8 task counts and GPU ledgers 0/0/16. Audits run
as separate fresh processes; they do not instrument every timed iteration. The
benchmark fixtures and assertions remain otherwise unchanged. Raw stdout/stderr,
profiles, post-run stacks and their hashes are preserved in the Actions artifact;
[the aggregate evidence](solver-linux-perf-measurements.json) records all samples.

Profiled history blocks are instrumented diagnostics. The six samples within each
block are correlated, and the ordered cleanup cases are time-confounded. A full
set of controls does not by itself prove the cause of the old 54.52% result.

Two earlier collection attempts retained useful raw measurements/profiles but
stopped parsing before completing all four cases. One exposed Go's benchmark-name
formatting around GC lines; another exposed byte-level interleaving of stdout and
stderr. Both runners now write benchmark stdout and GC stderr to separate files,
recording hashes for each. Deterministic concurrent-writer controls reproduce the
old corruption and pass through the corrected runners. Earlier forensic recovery
is recorded separately in the measurement review rather than silently presented
as an ordinary complete run.

## Functional verification and independent review

`make test` passed: 234 Helm tests and 192 Go package results. Full paired capture
preserves all 237 attempt identities: **207 successes, 30 Unknowns, seven strict
quality gains and 200 tied successful scores**. Earlier candidate successes and
scores are retained; original baseline outcomes/scores are unchanged. All 16
quality-evidence source hashes still match the optimized source.

The full-size audits passed for main and both native optimized cohorts. New tests
cover tied/hierarchical peeks, partial queues, failed-unit recovery, deduplication,
callback lifetime, reuse and custom rank capture before a mutable queue request.
The unit-success test requires zero mutable queue requests. Mutation controls and
prepatch generator code fail their intended assertions.

CI exposed two old elastic e2e expectations: each required one eviction from each
of two jobs after a two-GPU request had already scheduled. Actual outcomes evict
both pods of one job and preserve the other, which is better under the agreed
fewer-disrupted-jobs objective. The assertions now require exactly that 0/2 or
2/0 outcome, with original surviving pod UIDs/nodes, Running/nonterminating pods
and the requesting pod scheduled. They reject 1/1, excess evictions, replacements
and relocations without hardcoding victim identity. Frozen victim-rank scoring
remains covered by the comparison harness. Compile-only checks for
both e2e packages pass. Live reruns are tracked in the PR checks.

`make validate` passed on the final staged source, workflow, e2e assertions and
evidence, including regeneration, lint and the final clean-diff check.
The expensive native replay workflow is now manual-only to avoid repeating the
completed investigation on every report or test update.

- [Per-attempt quality evidence and source hashes](solver-linux-perf-results.json).
- [Algorithm, rank and adversarial review](solver-linux-perf-independent-review.md).
- [Measurement, outcomes and process-history review](solver-linux-perf-measurement-review.md).
