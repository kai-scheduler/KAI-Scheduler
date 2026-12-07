<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Affinity and reclaim fallback performance

The local Linux half-cluster benchmarks improve across all six fixtures while
preserving the previous candidate's scored solutions. The additional Linux
comparisons and standard Docker validation of code `43cd7cd0` are complete.
The refined fixture also passed standard validation. All four uploaded live
reports now show **80/80 successful scenario entries**; performance remains mixed.
Standard code and refined-fixture validation remain passed.

Branch: `codex/solver-affinity-fallback`; parent:
`a1c7b53d2ebc0fec0cabd401122429532bdd7a67`. Candidate code commit:
`43cd7cd0e1f12dc3efe249b954e8f3e57b5d8c9b`. Exact main baseline:
`80fdef6373cedf3cec052b2942b8da82bce576db`.

## Linux measurements with observed inventory

The primary fixture reflects the node inventory measured in all four live
clusters: N eight-GPU KWOK nodes plus five one-GPU workers and three CPU-only
system nodes (eight physical `m5.2xlarge` nodes). Scheduler resources are three
requested CPUs, five CPU limit and 7 GiB memory. This models measured inventory;
it is not a full captured-cluster snapshot replay.

`PackedNoAffinityControl` omits only the pending gang's required affinity.
Victims remain constrained to KWOK nodes in every fixture, so they cannot
relocate onto the one-GPU workers. This makes the control isolate gang affinity.
The refinement changes tests only; production code remains
`43cd7cd0e1f12dc3efe249b954e8f3e57b5d8c9b`. Identical fixture source was overlaid
onto all three refs; fixture SHA-256 is
`ebc058862c5bc8c82c3a34b5877635764238ec8758c1496498f75d535fbfcbc8`.

Precompiled Go 1.26.10 Linux ARM64 binaries ran sequentially in Docker on Apple
M3 Pro, with five CPUs, 7 GiB memory (`--memory=7g`), `GOMAXPROCS=5` and `GOGC=100`.
Six measured triplets followed one excluded warmup triplet. Main/candidate order
alternated; before remained in the middle. All 21 logs passed: 126 single-iteration
cases including warmup, 108 measured cases. Independent review checked every
log hash and sample and recomputed medians, deltas and candidate/main p-values.

Times are medians in seconds; changes compare candidate to exact main.

| Nodes | Fixture | Exact main | Before | Candidate | Time | Bytes | Allocations |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 500 | PackedKWOK | 0.540107 | 0.430867 | 0.260782 | -51.72% | -52.08% | -49.45% |
| 500 | PackedNoAffinityControl | 0.456615 | 0.319716 | 0.270702 | -40.72% | -50.63% | -47.70% |
| 500 | RoundRobinKWOKControl | 2.052010 | 0.559088 | 0.359487 | -82.48% | -68.49% | -70.86% |
| 1000 | PackedKWOK | 1.824958 | 1.672884 | 0.902473 | -50.55% | -54.44% | -49.76% |
| 1000 | PackedNoAffinityControl | 1.469006 | 1.122349 | 0.919333 | -37.42% | -53.25% | -47.80% |
| 1000 | RoundRobinKWOKControl | 8.541984 | 2.260541 | 1.273177 | -85.10% | -68.32% | -72.72% |

All candidate/main time comparisons have `p=0.002, n=6`; all candidate samples
are below all main samples. Candidate uncertainty shown by benchstat is ±11%,
±5%, ±5%, ±5%, ±8% and ±4%, respectively, in table order. PackedKWOK improves
39.48% at 500 nodes and 46.05% at 1,000 nodes relative to parent `a1c7b53d`.
These are small samples from one machine. The JSON retains every metric,
sample and complete benchstat output.

Timing covers `reclaim.New().Execute(ssn)`. Session construction and correctness
assertions are excluded. API propagation, binding, subsequent scheduling cycles
and live completion time are outside this scheduler-action measurement.

The earlier half-cluster results used CPU-only physical-node inventory and a
less isolated no-affinity control. They remain under `legacy_cpu_only_inventory`
in the JSON for provenance, and are superseded by the primary table above.
The additional 12-case comparisons below are unchanged.

## Additional Linux comparisons

The same Linux limits and toolchain were used for six alternating measured
main/candidate pairs after an excluded warmup pair. All 28 logs passed: 168
single-iteration cases including warmup, 144 measured cases. An incomplete
candidate warmup was restarted; all completed measured runs were retained.
Independent review checked every hash and raw sample, recomputed all medians
and percentage changes, and reproduced every reported two-sided Mann–Whitney
p-value by enumerating all 924 allocations of six samples per side.

| Benchmark | Exact main seconds | Candidate seconds | Time change | p-value |
| --- | ---: | ---: | ---: | ---: |
| ReclaimUnschedulableDistributedJob_10Node | 0.125879 | 0.129700 | +3.04% | 0.026 |
| ReclaimUnschedulableDistributedJob_100Node | 3.427393 | 3.800662 | +10.89% | 0.002 |
| ReclaimLargeJobs_10Node | 0.112449 | 0.110559 | -1.68% | 0.004 |
| ReclaimLargeJobs_100Node | 0.217692 | 0.150948 | -30.66% | 0.002 |
| ReclaimLargeJobs_500Node | 1.857637 | 0.616133 | -66.83% | 0.002 |
| ReclaimLargeJobs_1000Node | 7.007129 | 1.844692 | -73.67% | 0.002 |
| ReclaimManySingleGPUJobsFullCycle_10Node | 0.120958 | 0.120581 | -0.31% | 0.818 |
| ReclaimManySingleGPUJobsFullCycle_100Node | 1.016174 | 0.979176 | -3.64% | 0.310 |
| ReclaimManySingleGPUJobsFullCycle_500Node | 31.837544 | 31.217391 | -1.95% | 0.937 |
| ReclaimManySingleGPUJobsFullCycleWithMinRuntime_500Node | 33.836267 | 32.376106 | -4.32% | 0.485 |
| ReclaimKWOKElasticFullCycle/500Nodes | 0.423867 | 0.366642 | -13.50% | 0.002 |
| ReclaimKWOKElasticFullCycle/1000Nodes | 1.665024 | 1.428480 | -14.21% | 0.002 |

**Regression versus exact main:** the 100-node unschedulable distributed fixture
is 10.89% slower (`p=0.002`); the 10-node fixture is 3.04% slower (`p=0.026`).
The 100-node parent isolation below supports treating this as an inherited
tradeoff; the main-relative regression remains and is not claimed solved. Fewer simulated scenarios (15 versus 16 in the
10-node case) do not establish lower wall-clock cost.

The heavy 500-node full-cycle fixtures remain near baseline, with no detected
time difference (`p=0.937` and `p=0.485`); these results do not prove equality.
Elastic full-cycle medians improve 13.50% at 500 nodes and 14.21% at 1,000 nodes
(both `p=0.002`). These are fixture-specific scheduler-action measurements;
they do not establish live end-to-end improvement. The JSON retains every
metric, raw sample and the complete benchstat output, including nonsignificant
comparisons and allocation statistics.

## Parent isolation and CPU profiles

Six alternating parent/candidate pairs, after an excluded warmup pair, isolate
the 100-node unschedulable case against parent `a1c7b53d`. All 14 log hashes and
raw samples were checked. Parent median is 3.780969 s; candidate is 3.870917 s
(+2.38%, `p=0.818`). Both retain 91 duplicates and 195 simulations per operation
in every sample. No additional parent/candidate difference was detected; this
does not prove equivalence. The +10.89% exact-main regression remains an inherited
tradeoff and is not claimed fixed. The 10-node case was not separately isolated.

One Linux profiled PackedKWOK/1000Nodes run per ref with the primary
observed-inventory fixture gives cumulative CPU attribution:

| Ref | Reclaim Execute CPU-s | Retained generator CPU-s | Affinity Filter CPU-s |
| --- | ---: | ---: | ---: |
| Exact main | 1.45 | 0.52 | 0.29 |
| Parent | 1.46 | 0.80 | 0.52 |
| Candidate | 0.80 | 0.03 | No attributed samples in supplied summary |

The generator column is `PodAccumulatedScenarioBuilder.iterate`. These nested
cumulative values overlap and must not be added. Profiles are descriptive
single runs, not additional unprofiled runtime samples. Missing affinity Filter
attribution does not establish zero actual execution time. Raw profile,
summary and run-log hashes are preserved in the JSON evidence manifest.

The old profiles remain under `legacy_cpu_only_inventory_cpu_profiles`.
Absolute values across the legacy and refined batches do not isolate an
inventory-only causal effect: solver refs were interleaved within each batch,
not between the two experiments.

## Mechanism and proof boundary

The prefix GPU gate maintains an optimistic whole-GPU capacity sum before the
retained accumulating filters. It includes every cluster node, clips negative
initial capacity to zero, and credits recorded and appended victims.
Inaccessible nodes and duplicate credits loosen the bound. Whole-GPU requests,
victim quotas and integer node capacities avoid making aggregate rejection
stricter than retained per-pod floating tolerance. Unsupported victim device
modes or noninteger/nonfinite node capacity disable the gate. Retained filters
and simulation still determine feasibility.

Every victim batch follows the existing queue order. The gate skips only outer
prefixes the retained idle-GPU filter must reject; elastic-before-core ordering
and later-batch protection are preserved. Projected fallback bundles retain
their separate stale-gang completion safeguard.

The affinity filter processes appended victim suffixes, groups equal required
constraints and caches successful node witnesses. Pending/recorded lists are
fixed at construction, potential victims append, and a filter's feasible-node
set only grows. Replacing the scenario resets cursors and rebuilds pending
constraints. Independent bundles use fresh builders and filters; their nil
victim queue also disables the prefix gate. Sharing a filter across unrelated
alternatives would violate this boundary.

## Solution quality

Independent parsing confirms **238 attempts: 208 scored successes and 30 unknown
outcomes**. Every candidate and baseline score object matches the corresponding
attempt in the previous report. All 208 successful candidate scores are
unchanged: **207 ties and one gain** against the frozen pre-rewrite solver. The gain preserves
direct victim rank `[3]` while reducing downstream disrupted jobs and pod
evictions from two to one. Unknown outcomes are not scored wins.

Three additional frozen queue-priority cases passed: `PackedKWOK`,
`PackedNoAffinityControl` and `RoundRobinKWOKControl`. Both quality and
victim-order logs contain no failures. These fixture checks support the ordering
and downstream-quality claims without establishing all-workload equivalence.

## Uploaded live matrix

The four reports passed source-pin, scale, full-matrix, resource-setting,
ordered-scenario and per-test status checks: **20 successful entries per report,
80/80 total**, yielding 40 matched baseline/candidate comparisons. Each source
and scale ran once; percentages below are descriptive, with no significance or
repeatability claim. Mixed-fraction and research rows share measurements and
are not independent trials.

The exact baseline is `80fdef6373cedf3cec052b2942b8da82bce576db`; all live
candidate pins are `43cd7cd0e1f12dc3efe249b954e8f3e57b5d8c9b`. Test-only fixture
commit `13e1ecce` changes no algorithm code. All runs used harness
`2c855f98049908d7d8d966e0a29ae6cedd699f3e`, based on master
`e4627713093615534308087ce57e08995d030a46`; its sole behavior change moves
cleanup from evening to next morning (cron 20 to 10), with a comment.

The configured worker count is five; observed physical inventory is eight
nodes including three system nodes. Scheduler requests/limits are 3/5 CPU and
7 GiB; binder 2/4 CPU and 16 GiB; podGroupController 50m/200m CPU and 8000Mi;
queueController 50m/200m CPU and 2Gi; podGrouper 1/2 CPU and 8Gi. Report metadata
matches across the four runs; complete settings and source hashes are in JSON.

| Side / nodes | Launcher | Uploader | Upload conclusion |
| --- | --- | --- | --- |
| baseline / 500 | [47886055232](https://github.com/run-ai/runai-engine/actions/runs/47886055232) | [47923077686](https://github.com/run-ai/runai-engine/actions/runs/47923077686) | completed / success |
| baseline / 1000 | [47886102461](https://github.com/run-ai/runai-engine/actions/runs/47886102461) | [47943666693](https://github.com/run-ai/runai-engine/actions/runs/47943666693) | completed / success |
| candidate / 500 | [47891934555](https://github.com/run-ai/runai-engine/actions/runs/47891934555) | [47929635813](https://github.com/run-ai/runai-engine/actions/runs/47929635813) | completed / success |
| candidate / 1000 | [47891965101](https://github.com/run-ai/runai-engine/actions/runs/47891965101) | [47947860423](https://github.com/run-ai/runai-engine/actions/runs/47947860423) | completed / success |

All launch jobs succeeded. Uploaded report success is checked separately from
launcher success. All four uploader workflows completed successfully.

The following values are the uploaded scenario's primary metric in seconds,
not whole-It runner time. Half/full large-job cases are distinct rows.

| Nodes | Scenario | Primary metric | Main (s) | Candidate (s) | Change |
| ---: | --- | --- | ---: | ---: | ---: |
| 500 | Allocate with preferred topology | time | 76.642 | 73.386 | -4.2% |
| 500 | Allocate without preferred topology | time | 88.368 | 71.988 | -18.5% |
| 500 | Disaggregated inference allocation | duration_seconds | 19.350 | 20.020 | +3.5% |
| 500 | Disaggregated inference reclaim | duration_seconds | 2.215 | 1.898 | -14.3% |
| 500 | Zone-constrained hero job reclaim | duration_seconds | 72.599 | 71.157 | -2.0% |
| 500 | Fill Cluster with single GPU Jobs | time | 76.409 | 76.245 | -0.2% |
| 500 | Fill Cluster with single GPU Jobs - scheduler is running while submitting jobs | time | 172.618 | 174.579 | +1.1% |
| 500 | Fill Cluster with single GPU Jobs with 400 pending tasks in background | time | 77.094 | 77.299 | +0.3% |
| 500 | Average time to unschedulable for distributed job | average time to unschedulable (seconds) | 241.900 | 240.500 | -0.6% |
| 500 | Reclaim time for one very large job [half cluster] | time to reclaim (seconds) | 70.000 | 69.000 | -1.4% |
| 500 | Measuring reclaim time for single GPU | average time to reclaim single GPU (seconds) | 1.408 | 1.482 | +5.3% |
| 500 | Reclaim 4000 single GPU Jobs | time | 216.012 | 232.766 | +7.8% |
| 500 | Multi Node Reclaim for distributed jobs | time | 96.236 | 88.571 | -8.0% |
| 500 | Consolidation to run multiple distributed jobs | time | 34.566 | 31.770 | -8.1% |
| 500 | Reclaim time for one very large job [full cluster] | time to reclaim (seconds) | 28.000 | 27.000 | -3.6% |
| 500 | Elastic distributed job reclaim | duration_seconds | 11.821 | 11.722 | -0.8% |
| 500 | Mixed fractions saturation - allocation | allocation_seconds | 407.218 | 411.513 | +1.1% |
| 500 | Mixed fractions saturation - scheduling | scheduling_seconds | 408.218 | 411.513 | +0.8% |
| 500 | Research workloads - decision latency p95 | decision_p95_seconds | 235.226 | 294.143 | +25.0% |
| 500 | Research workloads - decision latency max | decision_max_seconds | 235.226 | 294.143 | +25.0% |
| 1000 | Allocate with preferred topology | time | 87.030 | 98.173 | +12.8% |
| 1000 | Allocate without preferred topology | time | 34.645 | 84.181 | +143.0% |
| 1000 | Disaggregated inference allocation | duration_seconds | 77.054 | 73.247 | -4.9% |
| 1000 | Disaggregated inference reclaim | duration_seconds | 1.310 | 2.473 | +88.7% |
| 1000 | Zone-constrained hero job reclaim | duration_seconds | 149.468 | 147.475 | -1.3% |
| 1000 | Fill Cluster with single GPU Jobs | time | 156.641 | 157.774 | +0.7% |
| 1000 | Fill Cluster with single GPU Jobs - scheduler is running while submitting jobs | time | 358.338 | 347.328 | -3.1% |
| 1000 | Fill Cluster with single GPU Jobs with 400 pending tasks in background | time | 157.298 | 155.838 | -0.9% |
| 1000 | Average time to unschedulable for distributed job | average time to unschedulable (seconds) | 283.000 | 267.700 | -5.4% |
| 1000 | Reclaim time for one very large job [half cluster] | time to reclaim (seconds) | 147.000 | 145.000 | -1.4% |
| 1000 | Measuring reclaim time for single GPU | average time to reclaim single GPU (seconds) | 1.797 | 2.169 | +20.6% |
| 1000 | Reclaim 8000 single GPU Jobs | time | 637.299 | 713.264 | +11.9% |
| 1000 | Multi Node Reclaim for distributed jobs | time | 253.365 | 188.720 | -25.5% |
| 1000 | Consolidation to run multiple distributed jobs | time | 105.991 | 79.308 | -25.2% |
| 1000 | Reclaim time for one very large job [full cluster] | time to reclaim (seconds) | 57.000 | 65.000 | +14.0% |
| 1000 | Elastic distributed job reclaim | duration_seconds | 23.026 | 22.105 | -4.0% |
| 1000 | Mixed fractions saturation - allocation | allocation_seconds | 838.195 | 837.767 | -0.1% |
| 1000 | Mixed fractions saturation - scheduling | scheduling_seconds | 861.195 | 838.767 | -2.6% |
| 1000 | Research workloads - decision latency p95 | decision_p95_seconds | 224.500 | 237.706 | +5.9% |
| 1000 | Research workloads - decision latency max | decision_max_seconds | 224.500 | 237.706 | +5.9% |

The intended half-cluster reclaim metric improves 70→69 s at 500 nodes and
147→145 s at 1,000 nodes. Elastic reclaim's actual metric is 11.821→11.722 s
and 23.026→22.105 s. A roughly 65-second elastic whole-It interval includes
setup and must not replace the reported reclaim metric.

Residual main-relative regressions remain visible: research latency at 500
nodes rises 25%; 1,000-node allocation rises 12.8% with preferred topology and
143.0% without preferred topology. The latter is not a no-affinity experiment
and must not be conflated with the local `PackedNoAffinityControl`. At 1,000 nodes full-cluster reclaim rises 14.0%, all-single-GPU-job
reclaim 11.9%, and average single-GPU reclaim 20.6%. Disaggregated reclaim rises
88.7%, from 1.310 to 2.473 s, a 1.163-second absolute increase. These observations
are not attributed causally to this patch by a single matrix. They prevent a
claim of broad end-to-end improvement despite the local solver gains.

## Matched half-cluster phase and profile evidence

Independent audit matched the runner's `kwok_test.go:483` markers with one
same-pod/session reclaim attempt per run, whose resource vector requests 4N GPU
quota for N/2 pods. All action/next-Allocate markers, sixteen profile hashes,
manifest bounds and existing profile summaries were checked.

| Nodes | Interval | Main seconds | Candidate seconds |
| ---: | --- | ---: | ---: |
| 500 | Reclaim action | 1.681438 | 0.992255 |
| 500 | Post-actions to session end | 33.940475 | 33.943632 |
| 500 | Next Allocate | Missing end marker | 30.972024 |
| 500 | Whole runner It | 73.959802 | 74.038321 |
| 1000 | Reclaim action | 5.535613 | 2.818574 |
| 1000 | Post-actions to session end | 73.879142 | 73.804116 |
| 1000 | Next Allocate | 64.058329 | 65.042213 |
| 1000 | Whole runner It | 148.371857 | 148.468335 |

The measured Reclaim action drops **40.99% at 500 nodes and 49.08% at 1,000**;
the post-actions gap and whole-It latency are essentially unchanged. The gap
includes CloseSession and bookkeeping, not pure eviction-worker wait. Next
Allocate may include other jobs and extend beyond the runner It; the baseline
500-node end marker is absent from the capture.

CPU values below are inclusive aggregate CPU seconds; each cell gives
**affinity Filter / scenario generation**, with interval unions removing
recursive double counting within each family.

| Window | Nodes | Main CPU-s | Candidate CPU-s |
| --- | ---: | --- | --- |
| Whole It | 500 | 0.22 / 0.39 | 0.01 / 0.07 |
| Whole It | 1000 | 1.02 / 1.90 | No attributed affinity samples / 0.08 |
| Reclaim context | 500 | 0.22 / 0.37 | 0.01 / 0.05 |
| Reclaim context | 1000 | 1.01 / 1.89 | No attributed affinity samples / 0.08 |

Whole-window limiter block attribution is 29,403.76→29,421.19 aggregate
goroutine-seconds at 500 nodes and 137,848.96→137,607.16 at 1,000. Context-window
limiter totals are 5,979.90→22,010.24 and 11,606.10→14,607.96 respectively;
these differently placed windows include concurrent/background work. Client-go
and eviction-worker stacks overlap limiter stacks, so these families must not
be added. Block totals are aggregate blocked goroutine time, **not wall time**.

Whole-It profiles include about 31 seconds before and 45 seconds after the It;
context profiles include about 30 seconds on either side of Reclaim. They do
not isolate the action, and context durations differ between 1,000-node refs.
Missing affinity samples do not establish zero execution. These observations
support reduced solver CPU while API/limiter work remains substantial, without
claiming a direct decomposition of end-to-end delay.

## Validation and evidence

- Standard `make test` and Docker-backed `make validate` passed for production
  code `43cd7cd0`; refined fixture tests and standard validation also passed.
- This final update changes documentation only; passed code/fixture validation
  remains applicable.
- Local quality remains 238 attempts / 208 scored / 30 unknown; 207 ties and one
  gain versus the frozen pre-rewrite solver. Local unschedulable regressions
  and parent-isolation caveats above remain applicable.

Diagnostic cleanup stopped eight own port forwards and the timing collector,
and removed four local kubeconfigs. Remote Vault lease revocation was
unsuccessful (return code 2); those tokens retain their original 24-hour TTL.
Remote credential revocation is not claimed.

The JSON embeds all four reports and metadata, the 40 comparisons, launcher and
uploader evidence, matched phases, profile audit and sixteen profile manifests;
it retains hashes rather than embedding giant raw profiles. Original local
files are under `coverage/affinity-fallback-live/` and
`coverage/affinity-fallback-linux/`. The previous
[elastic report](elastic-reclaim-performance.md) remains unchanged.
