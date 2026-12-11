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

## Standard full-history CI rerun before optimization

The reviewer fetched the complete logs for [standard performance job
146186370888](https://github.com/kai-scheduler/KAI-Scheduler/actions/runs/47682434733/job/146186370888).
The job checks out `41da86ae`, runs `make benchmark`, then checks out main
`f02caaa0` and runs the same target. It uses native Linux/amd64 with Go 1.26.10;
the target samples report GOMAXPROCS=4. This is the ordinary full package-history
workflow, with six counts and default duration, rather than the focused fresh
process diagnostic. Candidate production scheduler code is still the integrated
pre-optimization `b5b33af2` tree.

Recomputed target medians from all twelve raw benchmark rows are main
18.1942869475 seconds/op and candidate 18.1003492035 seconds/op, **-0.5163%**.
The workflow's benchstat report gives `p=1.000 n=6`, allocated bytes +2.46% and
allocation count -0.21%. This provides another pre-optimization run that does
not reproduce the original 54.52% slowdown, now with normal package history.
Its one candidate block followed by one main block is not an interleaved process
comparison. It does not establish the historical slowdown's cause, rule out
host/process effects, or reproduce the exact original `3574634c` candidate.
The lifecycle retention path remains a hypothesis requiring separate evidence;
these results do not show that a leak caused the original CI timing gap.

## Local ARM64 optimization timing audit

All twelve rows and raw-log hashes in `fixed-timings.json` were independently
checked, including six alternating pairs, one iteration and one full cycle per
sample. Main median is 32.298377640 seconds/op; fixed median is 32.061410369
seconds/op, **-0.73368%** runtime, **-0.30676%** allocated bytes and allocation
count 32,474,934 to 32,314,870. Conditions are Linux/arm64, Go 1.26.10, CPUs 8–11
and 6 GiB container memory. This establishes results only for that environment.
The small runtime difference is not claimed statistically significant. Separate
before/fixed cohorts have changing baseline times, so absolute cross-cohort
runtime changes must not be attributed to the optimization.

## Final optimized native AMD64 artifact audit

All twelve timing samples and raw-log SHA-256 values in `native-fixed` match
their JSON records. Every sample executes exactly one iteration and one full
cycle; the six pair orders alternate correctly. The independently recomputed
medians are main **34.347473090 seconds/op** and optimized candidate
**34.271514715 seconds/op**, **-0.2211469%** runtime. Allocated bytes fall from
5,323,802,028 to 5,308,562,328 (**-0.2862559%**), and allocations from
32,474,959 to 32,314,887. The small runtime difference is not claimed
statistically significant. Revision files identify main `f02caaa0` and candidate
`4c597ea3`. These are fresh-process measurements on native Linux/amd64,
Go 1.26.10, GOMAXPROCS=4, not the full package-history diagnostic.

Both separate outcome audits pass exactly 4,000 releasing tasks, 4,000 pipelined
tasks and 4,000 solver starts, with the full per-node/node-identity/ledger checks
unchanged. CPU/memory profile file hashes, profile log hashes and every GC
aggregate match. Each profile process has 75 GC cycles and 94 MB peak live heap;
main/candidate background-mark CPU is 1632.27/1646.12 ms and mark-assist CPU is
12.496/15.437 ms. These are individual instrumented whole-process observations.
No substantial GC reduction or statistically established speedup follows from
these profiles. The optimization removes a small reproducible allocation
increase without reducing the observed completed workload.

## History diagnostic parser repair

The first native full-history diagnostic completed all main benchmarks and
reported PASS, then its runner failed parsing. Go GC output can interrupt the
printed benchmark label: the label is followed by a GC line and the numeric
result arrives much later without its label. The original parser accepted only
single-line labeled results. All raw rows remain available; the failure is in
result collection, not evidence of a scheduler/benchmark failure.

The runner now tracks the pending benchmark label across intervening GC output,
requires exactly all twelve original benchmarks with six counts each in their
original order, and rejects unnamed/unfinished results, malformed metrics,
wrong GOMAXPROCS, invalid iteration counts and ambiguous PASS/FAIL output.
The actual failed main log recovers all 72 samples, with the target at ordinal
positions 67–72 and median 34.7965350835 seconds/op. It supplies no PR or cleanup
comparison yet. A separate normalization recovers GC lines printed on the same
line as benchmark labels: all 1,029 cycle IDs are present consecutively; the
previous summary silently omitted 60 such lines.

Python syntax validation, the actual failed raw log, a conventional single-line
version of the same 72 rows, and ten malformed controls were checked. Controls
include missing rows/names/PASS, malformed metrics, a dangling label, an unnamed
result, complete six-row blocks swapped with counts preserved, wrong
GOMAXPROCS and zero iterations. No Go source or benchmark workload changed.

## Repeated final native AMD64 cohort

The independently audited repeat cohort at `b503d3b5` again has twelve matching
timing rows/log hashes, correct alternating order, one iteration and one full
cycle per sample. Main/candidate medians are **31.6080158935/31.740695993
seconds/op**, **+0.4197673%** runtime, **-0.2934166%** allocated bytes and
**-0.4927706%** allocations. Both exact full-size outcome audits pass, including
4,000 solver starts, placements, original victim nodes and per-node ledgers.
All profile/log hashes and GC aggregates reproduce: 75 cycles and 94 MB peak
live heap on both sides; background-mark CPU 1642.73/1624.47 ms and mark-assist
CPU 14.805/13.532 ms. The two optimized native AMD64 cohorts support repeatable
allocation reduction and runtime near parity, without establishing a statistically
significant speedup. Compare each cohort to its own baseline; their different
absolute runtimes are evidence of between-run variation.

## Original-PR full-history evidence and incomplete cleanup ablation

[History job 146202919928](https://github.com/kai-scheduler/KAI-Scheduler/actions/runs/47687710731/job/146202919928)
completed three benchmark processes with PASS before result collection failed
on another stdout/stderr byte interleave. The fourth main-clean process never
ran. Raw log SHA-256 values and all available profile/post-run hashes match
the checkpoint artifact. Main and original PR each contain the expected 72
samples. One precisely identified interleave in the third log was reconstructed
separately for forensic analysis: a `gc ` prefix was detached from cycle 22,
which was interrupted by the next benchmark name, while its numeric benchmark
row remained intact. This reconstruction changes no metric value and is not
used as a new production parser heuristic.

| Process block, in execution order | Target median seconds/op | Final goroutines | Final HeapAlloc MiB | Ants purge / ticktock goroutines | Cache controller / reflector / resync / FIFO goroutines each |
|---|---:|---:|---:|---:|---:|
| Main f02caaa0 | 35.9900209705 | 4,611 | 49.81 | 272 / 272 | 813 |
| Original PR 3574634c | 25.9776314945 | 5,308 | 52.84 | 313 / 313 | 936 |
| Original PR with cleanup | 21.454577158 | 3 | 26.09 | 1 / 1 | 0 |

Every recovered target count executes one iteration and one full cycle; each
block has all 72 samples in the correct order. GC cycle IDs are complete and
continuous: 1–1,087, 1–962 and 1–1,402 respectively. The remaining single ants
pool in the cleanup snapshot is the process-global pool. These snapshots
establish retained infrastructure goroutines under the original fixture and
their removal by the combined cleanup intervention in that process.

Original PR runtime is 27.82% below main in this instrumented single-block
comparison, so the reported 54.52% slowdown is not reproduced here either.
Cleanup PR runtime is 17.41% below the preceding original-PR block, but those
measurements are confounded with time/order and profiling. Without main-clean,
there is no complete two-by-two interaction comparison. No claim that a leak
caused the original CI slowdown follows. The history artifacts do not include
full-size final-state outcome audits for original PR/cleanup controls; their
one-cycle metrics alone do not prove 4,000 final placements. Exact outcome
audits remain established for main, integrated b5b33af2 and optimized cohorts.

## Target-focused CPU in the incomplete history run

The embedded Go profile symbols permit `go tool pprof -top` focused on the exact
target benchmark wrapper without downloading the binaries. Across the six target
cycles, wrapper cumulative sampled CPU is main **203.04 s**, original PR
**151.76 s**, and cleanup PR **127.47 s**. The corresponding summed benchmark
wall times are **205.6250 / 154.6562 / 130.7587 s**, giving sampled wrapper CPU /
wall ratios **0.987 / 0.981 / 0.975**. Thus the larger main wall time in this
particular run broadly tracks sampled CPU consumed under the target wrapper;
the profiles do not support describing it primarily as extra blocked/descheduled
time with otherwise equal sampled CPU.

Shared hot paths account for much of the difference: victim-candidate collection
has cumulative CPU 74.97 / 54.77 / 43.46 s, minimum-runtime protection checks
15.87 / 11.48 / 8.64 s, and job ordering 26.23 / 20.55 / 20.26 s. These samples
do not count machine instructions or establish whether extra CPU seconds reflect
algorithm work counts, cache effects, CPU frequency, or other host/process
conditions. Background GC goroutines are excluded by the wrapper focus, and
wrapper CPU can include setup or untimed teardown. This analysis neither proves
host steal nor explains the original historical CI slowdown.

## Separate diagnostic output streams

Further combined-stream parsing would remain fragile because stdout and runtime
stderr writes can interleave within a line or even a GC field. The history runner
now captures stdout and stderr in separate files. Benchmark samples are parsed
only from stdout; GC cycles only from stderr. Both log paths and SHA-256 values
are checkpointed even if a block fails. The existing `*.log` artifact upload
includes both files. Benchmark inputs, count, duration, actions and profile flags
remain unchanged.

Python syntax and a mocked complete two-block run passed: distinct output file
descriptors, 72 samples per block, GC summary from stderr only, both log hashes,
profile-file hashes and final complete checkpoint. The simulation launched no
subprocesses or Go tests. A real four-block rerun remains necessary to complete
the cleanup comparison.

## Completed split-stream full-history diagnostic

[History job 146212226255](https://github.com/kai-scheduler/KAI-Scheduler/actions/runs/47690684470/job/146212226255)
passed all four full-history processes and all four separate untimed outcome
audits. Artifact `16006169120` was independently downloaded and audited.
All **288 samples** match their JSON records and stdout hashes, all stderr hashes
and GC aggregates reproduce, and every CPU/memory profile and post-run snapshot
hash matches. Each block has exactly 72 samples, twelve original benchmarks in
registered order with six counts each; all 24 target measurements execute one
iteration and report one full cycle. Revision files identify exact main
`f02caaa0` and original PR `3574634c`.

| Process block, in execution order | Target median seconds/op | Final goroutines | Final HeapAlloc MiB | Ants purge / ticktock each | Cache controller / reflector / resync / FIFO each | Whole-process GC cycles |
|---|---:|---:|---:|---:|---:|---:|
| Main | 30.703992874 | 4,118 | 47.00 | 243 | 726 | 1,048 |
| Original PR | 30.346084924 | 4,815 | 50.05 | 284 | 849 | 941 |
| Original PR with cleanup | 30.062792386 | 3 | 25.98 | 1 | 0 | 1,315 |
| Main with cleanup | 29.890140722 | 3 | 26.48 | 1 | 0 | 1,415 |

All GC cycle IDs are consecutive from one through each listed total. The one
remaining ants pool under cleanup is the process-global pool. Original PR is
about 1.17% faster than main without cleanup and about 0.58% slower with cleanup;
cleanup reduces main's median about 2.65% and PR's about 0.93%. These small
single-block differences are not claimed statistically significant. Each block's
six target counts share process history, cleanup runs later, and earlier
benchmarks can perform different iteration counts under default duration. Thus
this completed comparison establishes removal of retained goroutine roots, but
does not prove a causal runtime interaction or that these roots caused the
historical 54.52% CI slowdown. Whole-process GC totals also include differing
prefix iteration counts and forced collections; their increase under cleanup is
not evidence of a runtime regression by itself.

Every separate outcome audit passes exactly 4,000 releasing tasks, 4,000 pipelined
tasks and 4,000 solver starts, unchanged original victim nodes, eight releasing
and eight pipelined tasks per node, and GPU ledgers 0 idle / 0 releasing / 16
used. These are separate executions of the same four binaries and exact fixture;
there is no outcome instrumentation inside timed samples. Cleanup timers and
scope remain as reviewed above.

Target-focused cumulative sampled CPU is main **182.24 s**, PR **179.76 s**,
cleanup PR **177.15 s**, cleanup main **176.40 s**. The corresponding summed six
benchmark wall times are **184.2539 / 181.8451 / 180.0691 / 179.3050 s**.
Wrapper CPU can include untimed setup/teardown and excludes background GC;
these paired numbers are not exact CPU utilization. They do not support a large
extra blocked-time explanation or identify the old CI slowdown's cause.

## Third optimized native AMD64 cohort and final workflow review

The latest fresh-process split-stream cohort has twelve matching timing samples,
stdout/stderr hashes, alternating pair order and one iteration/full cycle each.
Main/candidate medians are **26.2770659745 / 26.330197084 seconds/op**,
**+0.2021957%** runtime, **-0.2892883%** bytes and **-0.4928000%** allocations.
Both exact full-size outcome audits pass. Profile-file hashes and GC summaries
match their separate stderr files: main/candidate 76/75 cycles, peak live heap
95/95 MB, background-mark CPU 1577.00/1564.13 ms and mark-assist CPU
10.323/10.007 ms. Together the three optimized native cohorts consistently show
allocation reduction and near-parity runtime, not an established speedup.

The final workflow event change retains `workflow_dispatch` and `contents: read`
while removing automatic PR synchronization triggers. It makes future costly
replays opt-in and does not change the frozen definition of the completed run.
No source-review blocker was found. No production scheduling code changed in
this final workflow adjustment.

The separately requested review of the two elastic e2e assertion diffs found no
blocking issue: fewer disrupted jobs is the first agreed quality criterion, and
0/2 survivor distribution is therefore preferred to 1/1 for equal two-pod
removal. Assertions retain high-priority/reclaimer scheduling, require exactly
two original surviving UIDs on their original nodes, Running and nonterminating,
and reject replacements, relocation, excess eviction and 1/1 distribution.
`ForPodScheduled` checks PodScheduled condition rather than Running; the change
retains that existing scope. No cluster e2e tests were run by this reviewer.

## Final review status

All requested fresh-process native AMD64 and complete original-PR history,
profile, GC, identity/placement and cleanup-control artifact audits pass. The
historical 54.52% slowdown was not reproduced in these later runs and its precise
cause remains unresolved. The reproducible allocation increase was removed
without reducing the observed audited workload or weakening quality checks.
No benchmarks or Go tests were launched by this reviewer; only profile analysis,
source review, synthetic runner validation and artifact audits were performed.
