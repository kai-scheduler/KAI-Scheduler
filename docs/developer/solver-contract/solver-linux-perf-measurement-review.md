<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Linux performance measurement review

## Scope and source audit

This independent review concerns
`BenchmarkReclaimManySingleGPUJobsFullCycleWithMinRuntime_500Node`.
The reported CI comparison is Linux/amd64, GOMAXPROCS=4, original solver
`3574634c` versus main `f02caaa0`: six samples, medians 34.77 versus 22.50
seconds/op, +54.52% runtime, +2.43% allocated bytes and -0.23% allocation count.
Those are the supplied historical CI results, not fresh measurements by this
reviewer.

The benchmark source is identical between main `f02caaa0` and integrated solver
`b5b33af2`. Its fixture builder is also identical; the integration changes only
its separate ten-node correctness test. A fresh session rebuilds job/task/node
state for each iteration. Each timed iteration includes session construction and
all five actions in order: allocate, consolidation, reclaim, preempt and stale
gang eviction. Topology construction happens outside `b.Loop`.

The fixture has 500 nodes with eight GPUs each, 4,000 running single-GPU jobs in
a zero-deserved queue and 4,000 pending single-GPU jobs in a queue entitled to
4,000 GPUs. Running jobs receive a last-start timestamp one minute before session
construction; the queue minimum runtime is 30 seconds. This exercises minimum
runtime checks without crossing an intended protection boundary during the run.
The exact WithMinRuntime benchmark passes `measureLiveHeap=false`; the similarly
named 500-node benchmark without WithMinRuntime forces collections and must not
be substituted.

## Outcome and quality gates

The original full-cycle benchmark does not assert final placements or evictions.
Its `full_cycles/op=1` metric records action execution. Cache mocks use
`MaxTimes` for eviction and pipeline calls, so zero calls also satisfy them.
The separate ten-node topology test checks one releasing task for every running
job and one pipelined task for every pending job, but that alone does not prove
equal work at 500 nodes under action time budgets.

A valid performance conclusion therefore needs a separate outcome audit at the
full 500-node size for every compared implementation: 4,000 running jobs each
with one releasing task, 4,000 pending jobs each with one pipelined task, and
actual solver attempts. Any new assertions or instrumentation must be identical
across sides, with timing samples and instrumented diagnostic runs identified
separately. A faster run that pipelines fewer jobs is not evidence of equivalent
performance.

The broader paired fixture corpus provides a separate quality gate: final
successful outcomes and quality scores must remain at least as good as before
the performance fix. That gate does not substitute for the full-size outcome
audit, and the latter does not establish general scheduler quality.

## Measurement conditions

Use prebuilt binaries for one exact benchmark, with fixed iterations and identical
Go version, architecture, GOMAXPROCS, GC settings and container resource limits.
Interleave baseline/candidate runs and alternate their order by round. Keep builds,
tests, lint, CPU profiling and execution tracing outside the timing cohort.
Collect repeated independent samples, retain their logs and hashes, and compare
both runtime and allocation metrics. Record source and binary hashes for all
versions, including original main, original PR and final fix when applicable.

CPU profiles need absolute sampled CPU time alongside percentages. GC traces
need equal-work iteration counts and collection/heap/assist information; extra
tracing overhead must not be mixed with ordinary timing samples. A Linux/arm64
run on Apple hardware establishes evidence for that environment. It cannot by
itself verify that the original Linux/amd64 CI regression is repaired.

## Native AMD64 diagnostic workflow review

The diagnostic workflow checks out the candidate PR head and independently
builds the unchanged benchmark from main `f02caaa0633bc131e2fa603c17c6a028fc2b13cb`.
It verifies an x86_64 runner, selects Go 1.26.10 and GOMAXPROCS=4, and invokes six
alternating pairs of independent one-iteration processes. CPU and allocation
profiles and `gctrace=1` logs run in a separate step, followed by identical Go
overlay outcome audits. Timing invokes the one exact benchmark without profile
flags or GODEBUG. The runner records binary hashes, raw-log hashes, commands,
architecture, CPU affinity, memory settings and individual sample metrics.
The native-command construction retains all benchmark flags after removing the
Docker wrapper. No benchmark source or workload modification is part of this
workflow.

Workflow permissions are `contents: read`; it uses `pull_request`, no secrets or
write token, and uploads JSON, logs, revision text, CPU profiles and memory
profiles without uploading the test binaries. This source review found no
blocker to running the diagnostic workflow. It does not establish that a
workflow run has completed successfully.

## Preliminary ARM64 GC parser audit

The reviewer independently parsed the two preliminary ARM64 profile logs in
`/private/tmp/kai-linux-perf-20261206/before-profiles.json`. Every parsed cycle
and aggregate agrees with the stored artifact: main has 76 cycles and the
integrated pre-optimization candidate has 78, with no missing cycle IDs.
Main/candidate mark-assist CPU totals are 10.416/10.188 ms, background-mark CPU
1298.22/1203.89 ms, and peak post-mark live heap 94/94 MB. These individual
profiled runs do not reproduce the original AMD64 timing regression.

Those aggregates cover the whole process. Each log contains three collections
marked `(forced)`, including framework startup and the final memory-profile
collection after PASS. They are not measurements confined to the timed
benchmark interval. The benchmark's own WithMinRuntime helper still does not
request forced GC.

## Process history limitation and retained state

The CI Makefile runs all integration reclaim benchmarks in one package process
with `-bench=. -benchmem -count=6` and default benchmark duration. Go runs all six
counts of one benchmark before advancing to the next. Consequently the final
WithMinRuntime benchmark follows all six LargeJobs sizes and all five ordinary
ManySingleGPU full-cycle sizes. Fresh independent one-iteration processes do not
reproduce this history, and their result cannot rule out a history-dependent
regression.

There are concrete retained-state paths in the unchanged test infrastructure.
`CreateFakeSession` creates an ants scoring pool for every session. `NewPool`
starts purge and ticktock goroutines, while these benchmark helpers never release
the pool. `GetTestCacheMock` starts three resource informer loops using
`context.Background().Done()` (a nil stop channel), with no corresponding
shutdown in the benchmark. These objects can remain reachable across collections.
Go 1.26 invokes `runtime.GC()` before each benchmark measurement and runs cleanup
after it; this cannot collect live objects retained by those goroutines.
The infrastructure is identical in main and the integrated pre-optimization
candidate. Under default duration, a faster earlier workload can perform more
session-building iterations and leave a different process history. This is a
source-supported candidate mechanism, not a demonstrated explanation of the
reported 54.52% regression.

The focused follow-up should run both ordinary 500-node and WithMinRuntime
500-node benchmarks with count six in each process, interleaving complete
main/candidate blocks and reversing block order for the next pair. It must retain
sample ordinal and benchmark identity; twelve rows in one process are correlated
observations, not twelve independent process runs. This focused history still
omits the LargeJobs and smaller full-cycle prefix. A faithful CI reproduction
requires the full package benchmark selection with count six and default
duration, with no cleanup changes, profile flags or instrumentation added to the
timed cohort. Compare each workload's iteration counts as well as runtime and
allocation metrics. Separate diagnostic runs can capture goroutine/heap profiles
at the WithMinRuntime boundary to test the retained-state hypothesis.

## Faithful history diagnostic harness

`run_linux_min_runtime_history.py` executes each prebuilt binary as one complete
package process with `-test.bench=. -test.count=6`, without a duration override.
The default one-round run uses the supplied binary order; two rounds reverse
that order on the second round. It requires six samples of all twelve original
benchmarks, preserves individual iteration counts and ordinal position, and
reports a separate median for the final six target measurements in each block.
All samples within one block share process history. Optional `--profiles`
instruments the whole block with CPU/memory profiles and GC tracing; those
results must remain separate from an unprofiled timing cohort.

A temporary identical `TestMain` overlay can write final goroutine stacks and
`runtime.MemStats` after `m.Run` returns using `KAI_HISTORY_POSTRUN_PREFIX`.
The harness supplies that variable and hashes those files when present. This
snapshot adds no work inside benchmark timers, requests no additional collection,
and observes the end of the entire process block rather than the entry to the
final benchmark. No existing package TestMain was found during this review.
Only Python syntax and synthetic 72-row parsing were checked by the reviewer;
no benchmark or Go test process was launched.

## Native AMD64 fresh-process artifact audit

The reviewer independently audited the downloaded `native-before` artifacts.
All twelve timing rows and log SHA-256 values match their JSON records. Every
sample executes exactly one iteration and reports one full cycle. The six pairs
alternate main/candidate and candidate/main in the intended order. Recomputed
medians are main 29.504919665 seconds/op and candidate 30.2246791705 seconds/op,
**+2.4394559%** runtime and **+2.4333570%** allocated bytes. The environment is
native Linux/x86_64, Go 1.26.10, GOMAXPROCS=4, affinity CPUs 0–3, with default GC
settings. The candidate revision is diagnostic commit `41da86ae`; its
`pkg/scheduler` production code is identical to `b5b33af2`.

Both separate full-size outcome audits pass: exactly 4,000 releasing tasks,
4,000 pipelined tasks and 4,000 solver-start calls, with original victim nodes
preserved, eight releasing and eight pipelined tasks per node, and GPU ledgers
0 idle / 0 releasing / 16 used. The reviewer reproduced profile-log and profile
file hashes and every GC aggregate. Main/candidate GC totals are 76/77 cycles,
peak live heap 96/94 MB, background-mark CPU 1395.91/1391.46 ms and mark-assist
CPU 12.672/9.597 ms. These individual profile runs remain separate from the
unprofiled timing cohort.

This fresh-process comparison does not reproduce the reported 54.52% slowdown.
It compares integrated pre-optimization `b5b33af2` production code rather than
the original reported PR `3574634c` and omits the CI process history. It cannot
resolve that earlier report by itself or establish a diagnosis of noise.

## Cleanup ablation source review and causal limits

The cleanup overlay adds session close/clear and scoring-pool release outside
benchmark timers, and stops fake informers using reporter Cleanup at the end of
each benchmark invocation. Original `ctrl.Finish()` calls remain in their timed
positions. The only new mock expectations are exactly one
`RecordJobStatusEvent(any, any)` per job when actions are configured and exactly
one `WaitForWorkers(any)` call. Existing scheduling expectations, eviction
matchers, fixture inputs and action order remain unchanged. The overlay rejects
unexpected replacement counts. Its copied post-run TestMain matches the
reviewed temporary implementation and performs no timed work or additional GC.
No source-review blocker was found.

In these fake sessions, plugin builders call `OnSessionOpen` directly and do not
populate the session's ordered plugin list, so the normal CloseSession plugin
loop is empty; clearing the session still releases callbacks and event handlers.
This is a combined lifecycle ablation, not an isolated scoring-pool-only or
informer-only intervention, and does not cover every independently owned DRA
tracker.

A four-block order main-original / PR-original / PR-clean / main-clean balances
version order but confounds the cleanup treatment with later wall-clock time.
Its six target samples per block are correlated observations. It can reproduce
a full-history slowdown and measure retained roots under combined cleanup,
but cannot alone prove which leak caused the original CI gap or establish a
causal version-by-cleanup interaction. Repeating the full order in reverse would
help separate treatment from time/order effects. CPU/GC-profiled blocks remain
instrumented diagnostics, not replacements for ordinary unprofiled timing.

## Fresh evidence status

The faithful full-history original-PR comparison, cleanup ablation results and
post-optimization final measurements remain pending this review. No benchmarks
or Go tests were launched by this reviewer.
