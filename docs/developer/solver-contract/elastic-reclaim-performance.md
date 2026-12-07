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

Six alternating unprofiled Linux pairs confirm the improvement against exact
main, with no concurrent local builds/tests/lint:

| Nodes | Main median seconds | Fixed median seconds | Runtime | Bytes |
| --- | ---: | ---: | ---: | ---: |
| 500 | 0.281 | 0.240 | -14.36% | -44.31% |
| 1000 | 1.088 | 0.921 | -15.39% | -45.53% |

The tested fixed code commit is
`5c8adc28186cf856aeff97a72d3abd01fba7cd26`; later report-only updates do not
change those production sources.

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

## Why earlier benchmark gains did not establish scale-test gains

The earlier six-case local comparison sampled selected 10/100-node job shapes.
Existing larger CI cases also existed, but increasing node count for many small
victim jobs does not exercise one large elastic victim repeatedly yielding single
pods. The former can use the one-task-job shortcut; the latter entered full batch
rank capture for each independent reclaimer. The new elastic benchmark reproduces
that missing path and its allocation/GC regression on both Darwin and Linux.
The failure was workload/path coverage, not evidence that timing benchmarks are
incapable of detecting the problem.

The measurement boundaries also differ. The original six benchmarks include
fixture/session construction and scheduler actions with mocked external effects.
The new elastic benchmark excludes construction to isolate action cost. Live
tests include API creation, informer propagation, repeated scheduling cycles,
eviction, binding and controller reconciliation. Lower solver CPU time therefore
does not establish an equal reduction in end-to-end completion time. This is an
architectural distinction, not a measured attribution of the topology or research
regressions to a particular external component.

Aggregate benchmark runtime also does not establish p95 decision latency. Costly
individual decisions, failed probes and resource pressure can delay other jobs.
The current investigation measures the elastic rank-capture/GC cause; it does not
claim CPU attribution for every live-matrix scenario. Distributed reclaim and
consolidation did improve in the original live runs, but those wins did not
justify an overall performance claim. The final matrix must retain all outcomes,
remaining regressions and single-run variability rather than average them into
one unqualified speedup.

## Half-cluster capacity: the closer benchmark counterpart

`BenchmarkReclaimLargeJobs` does match the live half-capacity scenario's main
cardinalities: eight single-GPU victim jobs per node and one gang of N/2 pods,
each requesting eight GPUs. The missing-elastic-workload explanation does not
explain this case. Six alternating Linux pairs at the matching scales confirm
that the benchmark improvement survives scaling:

| Nodes | Main median seconds | Fixed median seconds | Runtime |
| --- | ---: | ---: | ---: |
| 500 | 1.386 | 0.527 | -62.00% |
| 1000 | 5.198 | 1.566 | -69.87% |

CPU profiles also show lower reclaim-action CPU, rather than merely faster
fixture construction. However, the benchmark stops at mocked victim release and
root pipelining; the live metric is PodGroup creation through the last successful
PodScheduled timestamp. The benchmark's absolute savings cannot be subtracted
from live timings measured on different machines/configurations to identify
which live phase dominates. The available aggregate reports do not provide that
phase attribution. The live timestamps also have second precision, which limits
visibility of small changes; this does not establish the cause of any given tie.

There is a further verified fixture sensitivity. Jobs have strictly ordered
creation times, and victim placement is hardcoded as `node=i%N`. A rank-ordered
prefix then needs approximately `7N+k` one-GPU victims before k whole eight-GPU
nodes can become available. Repeated prefix probes can revisit that large prefix;
full-first search benefits from avoiding those repetitions.

A temporary Go-overlay control changes only placement to `node=i/8`, keeping
counts, GPU requests and creation ordering unchanged. Six alternating pairs give:

| Nodes | Main packed seconds | Fixed packed seconds | Runtime |
| --- | ---: | ---: | ---: |
| 500 | 0.556 | 0.452 | -18.67% |
| 1000 | 1.544 | 1.244 | -19.43% |

This demonstrates that the benchmark gain depends strongly on rank/placement
geometry. It does not establish the live geometry: direct cluster access was
unavailable with expired local AWS sessions, and refreshed access was requested.
The live reclaimer queue also uses automatic quota within a hierarchy, whereas
the benchmark fixes its deserved GPU quota at `8N`; resolved live entitlement must
be inspected before assigning that difference an effect.

The full-capacity live case is a different victim shape: it starts with full-node
eight-GPU victims. At 500 nodes, half-capacity reclaim can evict 2,000 single-GPU pods,
while full-capacity reclaim can evict 500 full-node pods. Their GPU-capacity labels
alone therefore do not make their external eviction work comparable. Neither
this count difference nor the layout control proves an API/binder bottleneck;
that still requires actual live phase evidence.

## Public CI, separate baseline

Public build, standard tests and all e2e categories passed for code commit
`5c8adc28`. A coverage-report artifact download failed with HTTP 502; only that
reporting job was retried, successfully. Passing tests were not rerun.

The public performance job also passed its own gate, which rejects runtime
regressions above 50% with p<0.05. Its actual checkout baseline was
`6b9b27739fe775501b267df64e78a0b5129b7054`, different from the event metadata
base `f02caaa0` and the exact live baseline `80fdef63`. These results must not be
silently merged with the pinned-baseline comparison.

Significant reported runtime regressions include single-GPU full-cycle at 500 nodes
+11.34%, its minimum-runtime variant +9.46%, preempt medium +8.26%, and
unschedulable at 100 nodes +4.85%. Large-job at 1000 nodes improves 71.04%. Elastic benchmark
rows exist only on the PR side, so this CI report cannot establish a main-relative
elastic speedup. The 500-node single-GPU regression remains a review flag despite
the successful CI conclusion.

## Source-supported eviction transport bound

There is a concrete unmodeled transport mechanism beyond generic API overhead.
The scheduler's CLI defaults are 50 QPS and burst 300; server initialization applies
those to its Kubernetes REST config. The standard live launcher and scale setup
leave those scheduler flags unchanged, although the setup raises binder and
podgrouper client limits. Actual deployed arguments remain unobserved here.

`SchedulerCache.Evict` dispatches asynchronous workers, and each default-evictor
worker makes an individual Kubernetes pod DELETE. Framework session closure
waits for these workers before the next scheduling cycle. The benchmark uses
mock cache operations, so it does not pay the API-token wait or run actual worker
completion. The typed Kubernetes clientset shares one token bucket between its
core-resource requests; separate KAI, binder and podgrouper clients have separate
buckets and must not be counted into this 50 QPS budget.

With one active scheduler client at those defaults, a full initial bucket, no
client restart/custom limiter, and all needed deletions after the metric starts,
the optimistic token-issuance lower bound is `max(0,(D-300)/50)` seconds:

| Half-cluster case | Required one-GPU victim deletes | Conditional lower bound |
| --- | ---: | ---: |
| 500 fully occupied nodes | 2000 | 34 seconds |
| 1000 fully occupied nodes | 4000 | 74 seconds |

Other requests sharing the bucket consume more tokens; server and informer
latencies can add further delay. These bounds overlap solver CPU and must not be
added to benchmark time. They establish a concrete conditional mechanism for
large action-CPU gains to have a modest effect on live completion, not a measured
decomposition of the 69s/155s observations. Inspect deployed flags, actual DELETE
counts, close-session timing and client-throttling evidence before declaring the
actual bottleneck. A live result below a bound would falsify at least one of its
assumptions.

## Fresh live 500-node comparison (interim)

Both reports contain 20 successful test records, use the pinned `80fdef63`/`5c8adc28`
sources, and match declared resources, five real nodes, 500 simulated nodes and
empty test focus. Workload dimensions and recorded outcome counters match;
there are no outcome-count changes. This is one fresh pair, not a significance
study. The 1000-node pair remains pending.

| Metric | Main seconds | Fixed seconds | Change |
| --- | ---: | ---: | ---: |
| Allocate with preferred topology | 113.169 | 89.826 | -20.63% |
| Allocate without preferred topology | 58.644 | 89.565 | +52.73% |
| Disaggregated inference allocation | 91.032 | 32.251 | -64.57% |
| Disaggregated inference reclaim | 1.834 | 1.052 | -42.63% |
| Zone-constrained hero job reclaim | 74.480 | 71.506 | -3.99% |
| Fill Cluster with single GPU Jobs | 77.076 | 76.560 | -0.67% |
| Fill Cluster with single GPU Jobs - scheduler is running while submitting jobs | 174.272 | 174.051 | -0.13% |
| Fill Cluster with single GPU Jobs with 400 pending tasks in background | 76.955 | 76.733 | -0.29% |
| Average time to unschedulable for distributed job | 216.100 | 203.500 | -5.83% |
| Reclaim time for one very large job (250 pods) | 68.000 | 69.000 | +1.47% |
| Measuring reclaim time for single GPU | 1.422 | 1.386 | -2.53% |
| Reclaim 4000 single GPU Jobs | 241.002 | 214.105 | -11.16% |
| Multi Node Reclaim for distributed jobs | 95.833 | 88.912 | -7.22% |
| Consolidation to run multiple distributed jobs | 34.839 | 31.184 | -10.49% |
| Reclaim time for one very large job (500 pods) | 25.000 | 28.000 | +12.00% |
| Elastic distributed job reclaim | 11.852 | 12.383 | +4.49% |
| Mixed fractions saturation - allocation | 407.797 | 410.048 | +0.55% |
| Mixed fractions saturation - scheduling | 407.797 | 410.048 | +0.55% |
| Research workloads - decision latency p95 | 224.750 | 293.816 | +30.73% |
| Research workloads - decision latency max | 224.750 | 293.816 | +30.73% |

The large elastic slowdown is removed at 500 nodes: the previous branch run took
34.5s; the fixed run takes 12.383s against 11.852s on fresh main. This establishes
return to near-baseline timing in this pair, not a statistically demonstrated
live speedup. Half-capacity reclaim remains 68→69s despite the microbenchmark
improvement. Research p95 remains worse, 224.750→293.816s. Allocate without
preferred topology is also slower in this pair; several topology/inference
metrics vary substantially across the original and refreshed runs, so their
single-run direction must not be treated as causal proof. Overall performance
remains mixed.
