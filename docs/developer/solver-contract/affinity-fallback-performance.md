<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Affinity and reclaim fallback performance

The local Linux half-cluster benchmarks improve across all six fixtures while
preserving the previous candidate's scored solutions. The additional Linux
comparisons and standard Docker validation of code `43cd7cd0` are complete.
The refined test fixture also passed standard validation. The live four-run
comparison remains **IN PROGRESS**.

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

## Outstanding work

- Extra Linux comparison benchmarks: **complete**, including the regressions above.
- Unschedulable 100-node parent isolation: **complete**, with no detected additional
  difference; the main-relative regression remains.
- Production code `43cd7cd0`: **passed** `make test` and standard Docker-backed
  `make validate`, including generated-output checks.
- Refined fixture: **passed** all six targeted fixture/priority tests and standard
  `make validate`. Its test-only commit is pending; algorithm code and all four
  live pins remain `43cd7cd0`.
- Live four-run matrix: **IN PROGRESS**. Baseline runs `47886055232` /
  `47886102461`; candidate runs `47891934555` / `47891965101` (500 / 1000 nodes).

Live harness ref: `2c855f98049908d7d8d966e0a29ae6cedd699f3e`, based on master
`e4627713093615534308087ce57e08995d030a46`. Its sole behavior change moves
cleanup from the evening to the next morning (cron 20 to 10), with
an explanatory comment; test definitions and resources are unchanged.
No live result or end-to-end speedup is claimed here.

Raw local evidence is under `coverage/affinity-fallback-linux/`,
`coverage/affinity-fallback-quality.jsonl` and
`coverage/affinity-fallback-victim-order.jsonl`. The adjacent
[JSON report](affinity-fallback-performance.json) preserves measurements,
source/binary/log hashes and pending run metadata. The earlier
[elastic report](elastic-reclaim-performance.md) remains unchanged.
