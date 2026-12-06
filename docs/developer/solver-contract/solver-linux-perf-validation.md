<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Linux minimum-runtime performance investigation, 2026-12-06

Target: `BenchmarkReclaimManySingleGPUJobsFullCycleWithMinRuntime_500Node`.
Reported CI regression: original PR `3574634c` versus main `f02caaa0`, 22.50 to
34.77 seconds/op (+54.52%, six samples, p=0.002). Integrated pre-fix code is
`b5b33af2`; diagnostic checkpoint `41da86ae` changes no production Go source.
The preserved original `80415270` baseline implementations remain untouched.

## Separate measurement scopes

The target uses 500 nodes, 4,000 one-GPU running jobs and 4,000 pending jobs.
Minimum runtime is 30 seconds, while fake running jobs start one minute ago;
the policy does not make the benchmark wait. Session construction and all five
actions remain timed. This variant does not force GC between action phases.

Fresh-process timing uses prebuilt binaries, GOMAXPROCS=4, six alternating pairs,
one complete cycle per process and no profiling. CPU/memory profiles and GC traces
are separate processes. Native Linux AMD64 evidence comes from Actions run
`47682434832`; local Docker evidence is Linux ARM64 on an Apple M3 Pro, four pinned
CPUs (8-11), 6 GiB limit. Neither cohort alone recreates CI's full process history.

The original CI runs all package benchmarks with default duration and six counts
in one process. Original raw logs confirm earlier speedups cause more sessions:
LargeJobs100 runs seven iterations/count on PR versus five on main; LargeJobs500
runs two versus one. Each fake session starts informer and scoring-pool goroutines
without closing them in the original benchmark. Full-history diagnostics therefore
replay all 12 benchmarks and all 72 measurements in original order. Identical
post-run TestMain overlays collect memory and goroutine stacks only after timers
stop. Cleanup controls apply the same session-close/informer-stop edits to both
snapshots, preserving fixtures, action order, scheduling assertions and timed
controller Finish. Their added teardown mock calls have exact counts.

The lifecycle findings are real, but their responsibility for the historical
54.52% differential is a hypothesis pending the history replay. Profiled history
blocks are diagnostic and contain correlated within-process samples; they are
not interchangeable with independent unprofiled timing samples.

## Production optimization

JobSolver still constructs the eligible victim reference before simulation.
The default generator may inspect the first victim once without popping the
frozen heap or requesting a mutable copy. Only single-pending/single-victim,
non-elastic plans without recorded victims use this path; retained eviction
selection, capacity filters, placement simulation and validators remain active.
If rejected, ordinary search resumes from the original heap and suppresses the
already emitted plan. Complex/custom generators retain structural cloning.
Before consuming ranks, a custom plan that has not requested its mutable queue
causes that copy to be preserved first. The refinement node-map snapshot is also
created only when needed, before a scored simulation can add nodes.

## Functional validation

`make test` passed on the optimization: 234 Helm tests and 192 Go package results.
Log: `/private/tmp/kai-linux-perf-20261206/make-test.log`. Full paired capture
passes all 237 attempt identities: 207 successes, 30 Unknowns, seven strict gains
and 200 equal successful scores. Every earlier candidate success and score at
`b5b33af2` is retained; original baseline outcomes/scores are unchanged.
[Per-attempt evidence and source hashes](solver-linux-perf-results.json).

Independent adversarial tests cover tied/hierarchical peeks, partial queues,
failed-unit recovery, fallback/deduplication, callback lifetime, reuse and custom
rank capture before a mutable queue request. The actual unit success test requires
zero mutable queue requests. Overlay mutations and exact prepatch generator code
fail the intended assertions. Existing upstream expected outcomes are unchanged.

## Results and remaining checks

Native AMD64 unfixed fresh-process medians: main29.5049s, integrated PR30.2247s,
+2.4395% runtime, +2.4334% bytes. Whole-process GC diagnostics are similar: main76
cycles /1,395.91ms background mark CPU; PR77 /1,391.46ms. Each includes three
forced framework/profile collections. Both full-size audits prove all 4,000 jobs
released and replacements pipelined, with original victim nodes and GPU ledgers.

Local ARM64 initial fresh-process medians: main31.3435s, unfixed30.7087s (-2.03%),
bytes+2.45%. Optimized cohort: main32.2984s, optimized32.0614s (-0.73%), bytes
5,308,504,752 versus5,324,839,048 (-0.31%). These small timing differences are not
claimed statistically significant or proof about the historical run.

The normal full-history CI rerun on pre-optimization `41da86ae` also completed:
main18.1943s versus candidate18.1003s (-0.52%, p=1.000), bytes+2.46%. This run
uses the usual package history but is candidate-then-main rather than interleaved.
It does not reproduce the historical slowdown or establish its cause.

Separate local fixed profiles show the sampled `PriorityQueue.CopyItemsFrom`
allocation (129.03 MiB) in the unfixed profile disappears from the optimized
profile. Whole-process GC counts are 78 versus76 (three forced collections each),
background mark CPU1,061.92 versus1,059.92ms, assist11.076 versus9.115ms and peak
live heap94MiB in both. Instrumented elapsed times are not used as timing samples.

Native AMD64 fixed fresh-process medians (run `47686107262`, AMD EPYC7763):
main34.3475s, fixed34.2715s (-0.22%); bytes5,323,802,028 versus5,308,562,328
(-0.29%); allocations32,474,959 versus32,314,887 (-0.49%). Both untimed 500-node
outcome audits passed with all4,000 evictions/pipelines and expected GPU ledgers.
Separate whole-process profiles show75GCs and94MiB peaklive on both; background
mark CPU1,632.27 versus1,646.12ms. No substantial GC reduction is claimed.
The different AMD CPU models across native cohorts preclude treating their
absolute elapsed times as a direct before/after comparison.
[Timing samples, hashes and GC summaries](solver-linux-perf-measurements.json).

The first history replay completed main's full72rows, but the runner's parser
rejected GC-interleaved repeated measurements whose name Go omits after the first
row. Raw measurements and profiles were preserved; this is a diagnostic parser
failure, not a scheduler failure. Main's post-run snapshot contains3,999 goroutines
and48,884,368 allocated heap bytes after profile-triggered GC. Cleanup ablation
and final profile/hash audits remain pending. `make validate` passed, including
regeneration and lint.

## Independent reviews

- [Algorithm/rank and adversarial review](solver-linux-perf-independent-review.md).
- [Measurement/outcome and process-history review](solver-linux-perf-measurement-review.md).
