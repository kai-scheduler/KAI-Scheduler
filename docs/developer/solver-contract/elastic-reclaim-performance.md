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
zero lint issues. The full live 500/1000-node comparison is complete; its
uploaded reports and all individual outcomes are recorded below. [Machine-readable evidence](elastic-reclaim-performance.json)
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
geometry. It does not establish the live geometry: historical telemetry was
recovered, but live victim rank/placement geometry was not captured.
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
podgrouper client limits. Read-only inspection of the candidate1000 deployment
confirmed that its scheduler arguments contain no QPS or burst override.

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
decomposition of the fresh 69s/147s observations. Inspect deployed flags, actual DELETE
counts, close-session timing and client-throttling evidence before declaring the
actual bottleneck. A live result below a bound would falsify at least one of its
assumptions.

## Historical live profiling: half-capacity reclaim at 1000 nodes

Read-only access to the existing candidate cluster recovered Prometheus metrics
and Pyroscope CPU/block profiles for 2026-12-07 08:23:00–08:25:30 UTC. The runner
entered the half-capacity test at 08:23:00.469 and exited at 08:25:28.918; its
reported scheduling metric is 147 seconds. No workload or configuration was changed.

| Completed phase observation | Duration | First visible query time UTC |
| --- | ---: | --- |
| Reclaim action | 5.455s | 08:23:45 |
| Solved MultiNodeGang search (inside reclaim) | 5.223s | 08:23:45 |
| Close session | 73.870s | 08:24:45 |
| Allocate action | 64.780s | 08:25:45 |

Action/close metrics are last-completed-duration gauges. Query timestamps are
observation times, not phase boundaries, and these series lack job/session IDs.
The allocation observation appears after the test endpoint. Consequently these
values must not be presented as an exact additive decomposition of the 147s;
the search histogram overlaps reclaim rather than adding another phase.

The historical block profile supplies the missing causal evidence:

- `framework.closeSession → SchedulerCache.WaitForWorkers` accounts for about
  **73.507 seconds of recorded blocking**. This identifies eviction-worker
  completion as the dominant blocking path within that close-session observation.
- Eviction workers block in `pods.Delete → Request.tryThrottle →
  tokenBucketRateLimiter.Wait → rate.Limiter.WaitN`. This path totals about
  **136,917 goroutine-seconds**, accumulated across concurrent workers. It is not
  elapsed wall time, and must not be compared directly with 147 seconds.
- The allocation commit path blocks in `createBindRequest → bindRequests.Create
  → Request.tryThrottle → WaitN` for about **51.670 recorded blocking seconds**.
  BindRequest creation is a separate client from core pod deletion; this is
  additional evidence of client throttling, not contention on one shared bucket.
- The original narrow CPU selection records **22.61 sampled CPU seconds**,
  including background work. Subsequent padded queries recovered reclaim samples
  omitted by that selection; use the padded phase comparison below, rather than
  treating this narrow selection as a complete test CPU measurement.

This establishes that the live counterpart pays substantial client-side rate
limiting during eviction and BindRequest creation, whereas the benchmark mocks
those operations. Reducing reclaim search cannot proportionally reduce those
waits. Fixture geometry remains a separate source of benchmark sensitivity;
the actual live victim rank/placement geometry was not captured. These are
initial candidate-only historical profiles. The paired comparison below now
provides main-relative observations. Scrape cadence and profile sampling still
prevent an exact reconstruction of the test timer.

The JSON companion records the profile selectors, epoch interval, artifact hashes
and extracted blocking paths. Scheduler rate-limiter Prometheus series were not
available; the direct throttling evidence comes from the block profile.

## Exact-main versus branch: paired half-capacity profiles at 1000 nodes

The baseline is the actual `80fdef6373cedf3cec052b2942b8da82bce576db` run,
not a newer main checkout. Candidate code is `5c8adc28`. Baseline telemetry was
read from its existing test cluster using the same read-only method as candidate
telemetry; no workloads, configuration, or limits were changed.

The baseline runner entered this test at 08:03:55.776 UTC and exited at
08:06:24.355; candidate entered at 08:23:00.469 and exited at 08:25:28.918.
These runner intervals include setup/polling and differ from the reported metric,
which measures PodGroup creation to the last successful PodScheduled timestamp.

| Half-capacity measurement | Exact main | Branch | Branch minus main |
| --- | ---: | ---: | ---: |
| Reported scheduling completion | 146s | 147s | +1s |
| Completed reclaim action gauge | 5.522s | 5.455s | -0.067s |
| Completed close-session gauge | 73.761s | 73.870s | +0.109s |
| Completed allocate action gauge | 64.365s | 64.780s | +0.415s |
| Profiled worker-wait blocking | 73.413s | 73.507s | +0.095s |
| BindRequest creation → client limiter blocking | 50.107s | 51.670s | +1.563s |

The last two rows overlap the action/close observations; do not add the rows.
Gauges update after completion and lack session/job IDs. Main allocation is first
visible at 08:06:45 and branch allocation at 08:25:45, after each runner endpoint.
Thus this is a comparison of nearby completed-phase observations and profile
stacks, not an exact additive decomposition of either test timer.

Both block profiles directly contain eviction `pods.Delete → tryThrottle →
WaitN` and allocation `bindRequests.Create → tryThrottle → WaitN` paths. The
concurrent eviction-worker limiter totals are approximately 136,385 and 136,917
goroutine-seconds respectively; these are not elapsed wall times. Shared rate
limits are therefore a real common cost, but they do not by themselves explain
why one solver should improve relative to the other.

**The important correction is that the large benchmark speedup did not appear
in live reclaim elapsed time:** the action improves only 67 milliseconds, about
1.2%, while close and allocate remain similar. A roughly 5.5-second action is only
about 4% of the 146-second completion scale to begin with. There is no multi-second
live search saving in this pair that needs a compensating rate-limit slowdown.

CPU profiles also identify where the expected search benefit was lost. Narrow
queries can omit CPU-profile collection intervals: the initial candidate query
showed only 0.01 CPU-seconds under reclaim despite a 5.455-second action. Padded,
aligned 210-second selections (main 08:03:30–08:07:00; branch
08:22:30–08:26:00) recover the reclaim samples on both sides:

| Inclusive CPU under reclaim | Exact main | Branch |
| --- | ---: | ---: |
| Reclaim action | 3.85 CPU-s | 4.42 CPU-s |
| JobSolver | 3.64 CPU-s | 4.18 CPU-s |
| Scenario generation / accumulated scenario builder | 1.76 CPU-s | 2.72 CPU-s |
| Node-affinity filter | 0.94 CPU-s | 1.68 CPU-s |
| Idle-GPU filter | 0.67 CPU-s | 0.98 CPU-s |
| Pod simulation | 1.46 CPU-s | 1.07 CPU-s |

These are sampled inclusive subtree values, so rows overlap. The branch saves
about 0.39 CPU-seconds in pod simulation but spends about 0.96 CPU-seconds more
in scenario generation/accumulation. Total recorded reclaim CPU rises by about
0.57 CPU-seconds. The branch stack explicitly reaches
`VictimBundleGenerator.Next → baselineMultiNodeGangGenerator.Next →
PodAccumulatedScenarioBuilder`, showing that the retained fallback remains a
substantial part of this live case.

There is a concrete fixture gap beyond API mocks and placement geometry: live
`createDistributedJobForKwok` calls `addKWOKTaintsAndAffinity`, giving every pod
required node affinity `type In [kwok]`. The local large-job benchmark pending
fixture has no required node affinity; `NewNodeAffinitiesFilter` returns nil for
that case. Its measured large speedup therefore omits a filter workload that is
material in live profiles and more expensive in the branch. Idle-GPU filtering
is present in the benchmark and must not be described as omitted.

This is an observed cost shift and a confirmed benchmark coverage gap, not an
isolated proof that affinity alone caused the historical live difference. The
synthetic affinity-on/off control below isolates its cost within a packed fixture;
the actual historical placement remains unknown. The previously measured
layout-only control also showed how strongly the local speedup depends on fixture
geometry; actual historical victim rank/placement geometry remains unavailable.

The narrow search histograms show cumulative main sum 4.963671289/count10 and
branch sum 5.222704093/count1, first appearing mid-test. Without explicit zero
boundary samples, do not convert these into a claim of ten versus one attempts
for this test or compare per-attempt means as workload throughput.

The supported explanation has two parts: the representative live solve does not
show the large synthetic benchmark saving, and both versions then pay similar
large transport waits outside solver search. This is one matched run per side,
with sampled profiles and coarse metrics; it establishes the observed mechanism
and costs, not statistical significance or a general performance guarantee.

The same 1000-node clusters also retain nearby phase gauges for the other reclaim
cases, providing context beyond the half-capacity case:

| Scenario | Completion: main → branch | Reclaim gauge: main → branch | Close gauge: main → branch |
| --- | ---: | ---: | ---: |
| Full-capacity gang | 57 → 57s | 3.243 → 2.690s | 13.873 → 13.861s |
| Elastic distributed job | 23.726 → 23.815s | 0.729 → 0.687s | 1.613 → 0.991s |

These are sparse completed-duration gauge observations, not complete phase traces;
allocation durations were not consistently captured for these cases. They must
not be added to reconstruct completion time. The full-capacity case has a modest
observed reclaim saving, while the elastic fix restores near-baseline completion.
The detailed CPU/block attribution above applies specifically to half-capacity
reclaim, not automatically to either of these other workloads.

## Live-shaped half-cluster benchmark with KWOK affinity

`BenchmarkReclaimKWOKHalfCluster` now exercises the half-cluster solver workload
at 500 and 1000 nodes. It includes eight one-GPU victim jobs per eight-GPU node,
one N/2-pod gang requesting eight GPUs per pod, five CPU-only workers, required
`type In [kwok]` affinity, the matching node taint and pod toleration. Every
iteration verifies the full gang is pipelined on N/2 distinct KWOK nodes, with
exactly eight victims releasing on each selected node and no extra reclaimed
nodes. Session construction, fixture preparation, assertions and mock teardown
are outside the timer; only `reclaim.Execute` is timed.

The historical rank/placement geometry was not captured. The benchmark therefore
makes that variable explicit rather than claiming a snapshot replay:

- `PackedKWOK`: victim rank `i` is on node `i/8`, with KWOK affinity.
- `PackedNoAffinityControl`: identical packed fixture, omitting only required
  affinity; node taints and pod tolerations remain present.
- `RoundRobinKWOKControl`: KWOK affinity with victim rank `i` on node `i%N`,
  exposing the layout used by the earlier synthetic benchmark.

The identical new benchmark file was overlaid onto exact main `80fdef63`; its
fixture helpers are byte-identical to the branch helpers. Branch source is
`966dcc56`, whose production solver code remains `5c8adc28`. Six measured
alternating pairs follow one excluded warmup pair, with one iteration per case,
Go 1.26.10, `GOMAXPROCS=5`, and `GOGC=100`. These are native **Darwin/arm64 Apple
M3 Pro** results; Docker was stopped, so this is not a new Linux comparison.
All 84 measured/warmup benchmark iterations passed their solution checks.

| Fixture | Nodes | Main median | Branch median | Runtime change | benchstat p |
| --- | ---: | ---: | ---: | ---: | ---: |
| PackedKWOK | 500 | 0.583s | 0.525s | -9.93% | .009 |
| PackedNoAffinityControl | 500 | 0.483s | 0.349s | -27.61% | .002 |
| RoundRobinKWOKControl | 500 | 2.581s | 0.663s | -74.30% | .002 |
| PackedKWOK | 1000 | 1.910s | 2.009s | +5.20% | .065 |
| PackedNoAffinityControl | 1000 | 1.506s | 1.217s | -19.15% | .002 |
| RoundRobinKWOKControl | 1000 | 10.526s | 2.507s | -76.18% | .002 |

At 1000 nodes, packed KWOK affinity **reproduces the disappearance of the large
benchmark advantage**: main is 1.910s and branch 2.009s. The +5.20% median
slowdown is **not statistically significant** at p<.05 (`p=.065`, n=6), and the
comparison does not establish equivalence. At 500 nodes the branch still improves
9.93%, an absolute saving of about 58ms. Affinity alone is insufficient to
reproduce the issue: round-robin KWOK retains a 74–76% improvement. Removing
affinity from the packed control restores 19–28% improvements.

A separate single profiled pair of `1000Nodes/PackedKWOK` reaches the same
retained fallback and affinity-filter path as the live profile. Inclusive
node-affinity-filter CPU is 0.24s on main and 0.38s on branch; retained generator
CPU is 0.48s and 0.57s respectively. These sampled, overlapping values are
descriptive, not another runtime sample or a stable effect-size estimate.

This closes the identified affinity/layout coverage gap and supplies a small
solver-phase reproducer for further optimization. It does not reproduce live
API throttling or the 146/147-second end-to-end metric, nor prove which victim
layout occurred historically. Queue entitlement remains explicit in the fixture;
the historical resolved live entitlement was not captured. No solver algorithm,
search limit or existing expected result changed. The JSON companion retains all
samples, medians, benchstat output, fixture/helper/binary hashes and log digests.

Run just the reproducer with:

```sh
go test ./pkg/scheduler/actions/integration_tests/reclaim -run '^$' \
  -bench '^BenchmarkReclaimKWOKHalfCluster$/^1000Nodes$/^PackedKWOK$' \
  -benchtime=1x -count=6
```

## Fresh live 500/1000-node comparison (complete)

All four uploaded reports are successful, with 20 successful test records each
(80 total). They use pinned main `80fdef63` and candidate `5c8adc28`, matching
service resources, five real nodes, requested simulated-node counts of 500/1000,
and empty test focus. Workload dimensions and recorded outcome counters match
within each pair; there are no outcome-count changes. Each scale has one fresh
pair, so these comparisons do not establish statistical significance.

| Metric | 500 main seconds | 500 fixed seconds | Change | 1000 main seconds | 1000 fixed seconds | Change |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Allocate with preferred topology | 113.169 | 89.826 | -20.63% | 82.881 | 78.685 | -5.06% |
| Allocate without preferred topology | 58.644 | 89.565 | +52.73% | 73.262 | 18.276 | -75.05% |
| Disaggregated inference allocation | 91.032 | 32.251 | -64.57% | 80.134 | 42.935 | -46.42% |
| Disaggregated inference reclaim | 1.834 | 1.052 | -42.63% | 1.202 | 1.023 | -14.87% |
| Zone-constrained hero job reclaim | 74.480 | 71.506 | -3.99% | 150.309 | 146.120 | -2.79% |
| Fill Cluster with single GPU Jobs | 77.076 | 76.560 | -0.67% | 156.033 | 157.194 | +0.74% |
| Fill Cluster with single GPU Jobs - scheduler is running while submitting jobs | 174.272 | 174.051 | -0.13% | 350.398 | 348.800 | -0.46% |
| Fill Cluster with single GPU Jobs with 400 pending tasks in background | 76.955 | 76.733 | -0.29% | 158.137 | 157.506 | -0.40% |
| Average time to unschedulable for distributed job | 216.100 | 203.500 | -5.83% | 268.600 | 249.900 | -6.96% |
| Reclaim time for one very large job (half capacity: 250/500 pods) | 68.000 | 69.000 | +1.47% | 146.000 | 147.000 | +0.68% |
| Measuring reclaim time for single GPU | 1.422 | 1.386 | -2.53% | 1.686 | 2.142 | +27.05% |
| Reclaim 4000/8000 single GPU Jobs | 241.002 | 214.105 | -11.16% | 856.254 | 735.256 | -14.13% |
| Multi Node Reclaim for distributed jobs | 95.833 | 88.912 | -7.22% | 251.300 | 198.952 | -20.83% |
| Consolidation to run multiple distributed jobs | 34.839 | 31.184 | -10.49% | 103.953 | 81.372 | -21.72% |
| Reclaim time for one very large job (full capacity: 500/1000 pods) | 25.000 | 28.000 | +12.00% | 57.000 | 57.000 | +0.00% |
| Elastic distributed job reclaim | 11.852 | 12.383 | +4.49% | 23.726 | 23.815 | +0.38% |
| Mixed fractions saturation - allocation | 407.797 | 410.048 | +0.55% | 833.224 | 838.683 | +0.66% |
| Mixed fractions saturation - scheduling | 407.797 | 410.048 | +0.55% | 838.224 | 838.683 | +0.05% |
| Research workloads - decision latency p95 | 224.750 | 293.816 | +30.73% | 222.638 | 234.365 | +5.27% |
| Research workloads - decision latency max | 224.750 | 293.816 | +30.73% | 222.638 | 234.365 | +5.27% |

Requested scale labels are 500/1000 nodes. The topology allocation, disaggregated
inference and zone-constrained hero fixtures round those up to 512/1024 nodes;
the JSON preserves each record's actual node and pod counts. Allocation and
scheduling for mixed fractions remain separate metrics: at 1000 nodes, main
records 833.224s allocation and 838.224s scheduling. Research p95 and maximum
are separate records even though their values coincide in these runs.

The large elastic regression is removed at both scales. At 500 nodes, the
previous branch run took 34.5s; the fixed run takes 12.383s against fresh main's
11.852s (+4.49%). At 1000 nodes, fresh main takes 23.726s and the fixed run
23.815s (+0.38%). This establishes return to near-baseline timing in these pairs,
with no demonstrated live speedup.

The half-capacity local CPU improvements of 62.00%/69.87% do not translate into
live completion gains: 68→69s at 500 nodes and 146→147s at 1000 nodes. Full-capacity
reclaim is 25→28s and 57→57s. Research decision p95/max remains worse at both
scales: 224.750→293.816s (+30.73%) and 222.638→234.365s (+5.27%). Average
single-GPU reclaim also worsens at 1000 nodes, 1.686→2.142s (+27.05%), despite
all-8000-job reclaim improving from 856.254→735.256s (-14.13%).

Distributed reclaim and consolidation improve in both pairs. Allocate without
preferred topology worsens at 500 nodes and improves at 1000; topology/inference
metrics also varied substantially across the original and refreshed runs. Their
single-run directions cannot establish causes. Overall live performance remains
mixed, with unresolved latency regressions. The source-supported 50-QPS bound
remains conditional. Aggregate uploaded reports lack phase attribution; recovered
paired 1000-node block profiles directly establish client throttling during
eviction and BindRequest creation on both sides. The paired half-capacity comparison
shows similar elapsed reclaim times, with simulation CPU savings offset by
scenario-accumulation/filter CPU costs. This does not establish API-server
saturation or binder-service latency.

The following private-repository uploader runs contain the exact reports. All
listed launchers and uploaders completed successfully; the report metadata,
individual statuses and artifact-to-uploader association were checked separately.
The workflow `head_sha` identifies the launcher repository, while report metadata
identifies the tested KAI source. Full report hashes, ZIP digests and run metadata
are retained in the companion JSON.

| Side | Requested nodes | Launcher | Uploader | Artifact |
| --- | ---: | --- | --- | --- |
| baseline | 500 | [47754813731](https://github.com/run-ai/runai-engine/actions/runs/47754813731) | [47781042919](https://github.com/run-ai/runai-engine/actions/runs/47781042919) | [16042820921](https://github.com/run-ai/runai-engine/actions/runs/47781042919/artifacts/16042820921) |
| candidate | 500 | [47757644763](https://github.com/run-ai/runai-engine/actions/runs/47757644763) | [47784893429](https://github.com/run-ai/runai-engine/actions/runs/47784893429) | [16043939758](https://github.com/run-ai/runai-engine/actions/runs/47784893429/artifacts/16043939758) |
| baseline | 1000 | [47754824308](https://github.com/run-ai/runai-engine/actions/runs/47754824308) | [47799419273](https://github.com/run-ai/runai-engine/actions/runs/47799419273) | [16050881599](https://github.com/run-ai/runai-engine/actions/runs/47799419273/artifacts/16050881599) |
| candidate | 1000 | [47757654040](https://github.com/run-ai/runai-engine/actions/runs/47757654040) | [47803762257](https://github.com/run-ai/runai-engine/actions/runs/47803762257) | [16053031308](https://github.com/run-ai/runai-engine/actions/runs/47803762257/artifacts/16053031308) |
