<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Elastic reclaim regression investigation

The live comparison exposed a regression absent from the earlier six local
benchmarks. The exact main baseline is
`80fdef6373cedf3cec052b2942b8da82bce576db`; the regressed branch is
`e1c1de792f0d5b5ec0cc19315dd0c2b5ccc60fad`.

## Reproduction and profiles

The added `BenchmarkReclaimKWOKElasticFullCycle` mirrors the live workload:
one elastic victim job has one eight-GPU pod per node, a minimum of half its
pods, and independent eight-GPU reclaimers consume exactly the surplus. The
benchmark runs allocate, consolidation, reclaim, preempt and stale-gang eviction.
Session setup and final checks are excluded from timing. API creation, informer
propagation, actual binding and subsequent cycles are excluded, so these numbers
are scheduler-action measurements rather than live completion times.

CPU/allocation-profiled local runs reproduced the regression:

| Nodes | Exact main seconds | Regressed branch seconds | Main bytes | Regressed bytes |
| --- | ---: | ---: | ---: | ---: |
| 500 | 0.363 | 13.377 | 285,439,896 | 16,950,675,272 |
| 1000 | 1.436 | 99.218 | 1,107,027,744 | 124,310,952,056 |

At 500 nodes, `DrainVictimBatchesUntil` accounts for 83.89% of sampled allocation
space; `CloneWithTasks` accounts for 88.83% across all callers. Refinement accounts
for 14.31%, overlapping its generator allocations. These cumulative percentages
must not be added. Batch capture repeatedly clones a shrinking elastic job for
every remaining batch, then repeats that work for successive independent
reclaimers. The allocation profile establishes this as a major measured cause.
GC and runtime allocation work amplify its cost.

## Linux confirmation

Identical benchmark source was overlaid onto exact main and the regressed
checkout; the fixed checkout used the same source. Precompiled Linux ARM64
binaries ran sequentially with four CPUs/GOMAXPROCS=4, CPU/allocation profiles,
and GC tracing, after builds, tests and lint had finished.

| Nodes | Main seconds | Regressed seconds | Fixed seconds | Regressed bytes | Fixed bytes |
| --- | ---: | ---: | ---: | ---: | ---: |
| 500 | 0.287 | 11.066 | 0.241 | 16,950,343,256 | 158,761,888 |
| 1000 | 1.134 | 81.093 | 0.904 | 124,310,191,688 | 603,196,552 |

At 1000 nodes, rank materialization accounts for 91.18% of sampled allocation
space and GC drain for 32.39% of total CPU samples. Whole-process GC cycles fall
from 590 to 23 at 500 nodes and 1447 to 42 at 1000 nodes; these counts include
initialization/setup. These profiled single-iteration results establish the cause
and its removal, not repeated live-cluster performance.

## Correction and safety conditions

The initial queue peek can now offer its first atomic singleton eviction batch
even when its job has additional elastic/core pods. Before simulation, the solver
captures all existing active victim placements without enumerating the remaining
batch ranks. It still runs retained simulation, policy validation and admission
checks.

Only an observed score of direct batch `[0]` and zero downstream disrupted jobs
can use this certificate. The candidate must have one selected root, exactly the
peeked victim and no recorded victims. Unknown direct collateral receives the
maximum rank and cannot pass. Same-node GPU/NUMA/claim changes and off-root effects
are checked by the existing full-placement observer. This extends the existing
first-batch shortcut; it does not change victim ordering, add a search cap, or
accept a candidate's own description as proof of its final effects.

If certification fails, the solver discards the trial, restores shared feasible
nodes, captures complete ranks from the restored session, replays the candidate,
and enters the ordinary scored search/refinement path. Budget expiry returns a
clean unsuccessful result. Complex cases retain the original rank-capture cost;
this change avoids that cost only when the final effects establish the minimum
nonempty direct vector with no secondary disruption.

Independent review identified shared feasible-node pollution on failed
certification/replay; restoration and an adversarial continuation test cover it.
Additional tests cover first surplus/core preservation, rejected-first fallback,
and unreported same-node GPU/NUMA placement changes. The first-batch regression
test fails on unchanged `e1c1de79` with only the test overlaid.

## Differential quality

All 238 comparison attempts pass with exactly the prior outcomes: 208 successful
comparisons, including the preserved strict downstream quality improvement, and
30 baseline Unknowns. Every successful candidate score is unchanged from
`e1c1de79`; no attempt was removed. The new elastic fixture checks the exact
surviving minimum, exact evictions, unique reclaimer destinations and a matching
eviction on each destination. It does not impose permanent core protection when
demand exceeds the surplus, which would change the existing contract.

## Repeated local comparison

Six alternating exact-main/fixed pairs used precompiled binaries, GOMAXPROCS=4,
and one iteration at each scale. Platform: Darwin ARM64, Apple M3 Pro. These are
local results, not Linux or live-cluster certification.

| Nodes | Main median seconds | Fixed median seconds | Runtime | Bytes |
| --- | ---: | ---: | ---: | ---: |
| 500 | 0.350 | 0.310 | -11.52% | -44.31% |
| 1000 | 1.366 | 1.184 | -13.32% | -45.54% |

The six existing workloads were also rerun against the exact main baseline in
six alternating pairs. Runtime / allocated-byte median changes were:

| Workload | Runtime | Bytes |
| --- | ---: | ---: |
| Unschedulable 10 nodes | +0.77% | +5.33% |
| Unschedulable 100 nodes | +10.70% | +6.89% |
| Large jobs 10 nodes | -1.73% | -38.13% |
| Large jobs 100 nodes | -27.28% | -52.54% |
| Single GPU 10 nodes | -0.52% | -3.30% |
| Single GPU 100 nodes | -1.02% | -1.31% |

The unschedulable 100-node result exceeds the provisional 10% runtime review
threshold. All six candidate samples exceed all six baseline samples; it must
not be dismissed as noise. This compares the whole rewritten candidate with
main, not this fix with its parent. The elastic certificate does not activate
in this workload; a separate parent/fixed measurement isolates this patch. Six alternating
parent/fixed pairs of that benchmark measured 2.486 versus 2.469 seconds
(-0.67%), with effectively unchanged allocation bytes (-0.013%). This supports
treating the observed main-relative flag as a remaining rewrite tradeoff, not
an effect introduced by the elastic certificate. Absolute times from these
separate experiments are not interchangeable.

Exact-final-source quality capture and all affected solver/helper/plugin/action
packages pass. Native `make validate` with the exact pinned golangci-lint v2.11.3
override passed generation, formatting, vet, lint (zero issues) and final diff.
Standard Docker-backed `make test` and `make validate` also pass, including
zero lint issues. Live results are pending; do not interpret launcher success
as a completed scale test. [Machine-readable evidence](elastic-reclaim-performance.json)
records the source hashes, paired samples and exact comparison attempts.
