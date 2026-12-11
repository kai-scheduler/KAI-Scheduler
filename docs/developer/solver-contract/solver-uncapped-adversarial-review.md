<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Uncapped solver adversarial review

Fresh source review of `codex/solver-performance-uncapped` in
`/private/tmp/kai-solver-contract`, relative to parent `531f362c`, on 2026-12-06.
This reviewer changed no production code.

## Uncapped search

The global `max(64, 8 * selectedTaskCount)` exploration limit, its terminal reason,
and both orchestration/refinement count checks have been removed. Counters remain
observational. Cooperative action/job/generator deadlines remain; the bounded
improvement frontier and bounded finalization replays remain separate mechanisms.
The original prefix fallback is still reachable after the improvement domain.
No residual global attempt-limit reference was found under `pkg/scheduler`.

The new regressions use real retained simulations with enough distinct victim
subsets to defeat duplicate suppression. They require 120 validator rejections,
admission after at least 90 simulations, recovery through both generators and all
probes, and complete restoration after rejected replay. Their counters reconcile
exploration plus replay with validator calls. These assertions test actual search
reachability rather than merely counting emitted candidates.

## Fingerprint and representative correctness

Successful first plans no longer pay for a fingerprint. When the failure cache is
empty, the key is computed after the failed retained simulation has synchronously
discarded or rolled back its statement. Subsequent attempts compute their key
before simulation, as before. The key's relevant membership, task node identities,
and representative partitions are restored on those failure paths. The new
failed-victim-simulation regression compares the stored key with a key captured
before simulation and requires the equivalent next plan to be skipped.

Lazy base construction enumerates exactly the recorded job task maps that
`BaseScenario.RecordedVictimsTasks` enumerates. It preserves per-job atomic
representatives when a capacity-qualified candidate is eventually materialized.
Queue peeling builds residual clones and does not remove tasks from those
recorded jobs. Scalar capacity and recorded-task exclusion therefore retain their
prior inputs. A branch that goes directly to fallback avoids cloning a second
unused recorded representative tree.

The fingerprint remains a heuristic memoization of canonical sets and partitions;
it does not prove equivalent infeasibility for arbitrary order-sensitive plugins.
Deferred hashing does not strengthen that pre-existing claim. Successful rollback
of the retained simulator remains a prerequisite.

## Quality ranks and baseline isolation

The initial eligible rank queue is still constructed before any speculative
simulation. Neither optimization rebuilds it from a later session or substitutes
the bounded candidate-pool order for the accepted quality rank order. Detached
quality-state capture, scoring, candidate copying, replay score checks, and
original-certificate fallback are unchanged in this patch, except that lookahead
can continue beyond the removed global exploration count limit.

The final queue optimization clones the initial heap layout, recreating each
queue comparator against the destination queue and copying parent/child links,
reorder flags and victim-history slices. The search consumes that independent
first clone; the initial rank queue remains untouched. Later requests call the
original factory, restored with `defer` for solver reuse. Shared jobs and policy
objects retain the pre-existing restored-state assumptions.

The three frozen baseline implementations, retained simulator, scenario classes,
framework, original queue implementation, and independent comparison checker
have no diff against the parent. New queue/heap clone methods do not affect the
baseline path. No API or generated source changed.

## Capacity checks

The first singleton can qualify using its victim node's idle/releasing GPU and
CPU capacity plus the victim's accepted resources. This defers a redundant
cluster scan; insufficient local capacity resumes the ordinary frontier. A
successful unit simulation returns directly. If it fails, synchronous discard
precedes lazy global capacity initialization and further candidate generation.

Fallback pruning checks an optimistic cluster-wide whole-GPU bound, including
all idle/releasing nodes and recorded/potential victim credits against all
pending demand. Counting inaccessible or fragmented capacity can overestimate
usable capacity but cannot make this rejection falsely pessimistic. Specialized
pending or victim GPU modes and claims bypass the check. Each later prefix is
checked independently; this introduces no count-based cutoff. Source inspection
found no new false-rejection path. The other independent review owns direct
execution of specialized-mode and capacity-boundary tests.

## Independent paired-quality artifact audit

The full-run raw log at `/private/tmp/kai-uncapped-tests.jsonl` matches
`solver-uncapped-results.json`'s SHA-256. It contains 26 passing packages and no
test/build failure events. All 237 per-attempt raw search reasons, raw success
flags, live-statement flags and quality entries match the artifact. Its fixture
rows sum to the recorded totals: 167 fixtures, 223 admission attempts, 14 resize
attempts, 207 successes, 30 Unknowns and 29 fixture-boundary skips.

Both sides report 207 solved attempts and 30 generator-exhausted attempts. All
baseline successes retain a live candidate statement and a no-worse final score.
Comparison by exact package/test identity against the parent algorithm artifact
preserves baseline scores/reasons and every prior candidate success and score.
The same seven strict gains remain: five legacy gains and two default-generator
witnesses. All 12 artifact production hashes match the reviewed working files.
This is an independent evidence audit; the root executed the full Go suite.

## Independent final benchmark audit

The final seven-round artifact is `solver-uncapped-benchmarks.json`. This audit
independently verified all 14 raw-log SHA-256 values, alternating side order,
six distinct benchmark rows per log, all 84 exact samples and their three
iterations, every runtime/byte/allocation median, and all 12 production hashes.
The hashes equal both the current reviewed files and the full quality artifact.
No raw log contains a benchmark failure. Baseline revision is `80415270`.

The original six benchmark names and default budgets are retained; session
construction and original full action cycles remain inside the measured boundary.
Packages run serially. This reviewer launched no CPU-intensive tests during
sampling. The following final medians supersede the exploratory two-round
diagnostics; changes are relative to the frozen baseline.

| Workload | Runtime change | Allocated bytes change | Strict >10% trigger |
| --- | ---: | ---: | --- |
| Large jobs, 10 nodes | -4.86% | -42.31% | None |
| Large jobs, 100 nodes | -22.20% | -53.44% | None |
| Many single-GPU jobs, 10 nodes | +3.30% | -1.11% | None |
| Many single-GPU jobs, 100 nodes | +0.64% | +1.66% | None |
| Unschedulable distributed job, 10 nodes | +1.91% | +5.27% | None |
| Unschedulable distributed job, 100 nodes | +4.71% | +5.78% | None |

The reviewer independently applied `ComparePerformance`'s actual rule,
`candidateMedian > baselineMedian * 1.1`, to runtime and allocated bytes. Both
flags are false for every workload. The reported ManySingle100 runtime and
Failed10 allocation triggers are resolved in this measurement. This does not
claim zero regression or statistical confidence: all six deltas remain reported.
All six stored performance-review records and their 12 flags match the
independently computed medians and rule.

Failure cases perform 15 versus 16 simulations at 10 nodes and 195 versus 286 at
100 nodes (candidate versus baseline), consistently in all seven rounds. Those
counts include actual simulator calls; the global work cap is absent. Candidate
search uses duplicate hints and the independently reviewed optimistic capacity
rejection before simulation. These are different exploration paths, not identical
simulation streams. The former capped Failure100 speedup is not reused: final
uncapped runtime is +4.71%, and late-search reachability is covered separately by
the 120-rejection and after-90-success regressions.

## Review status

No blocking source defect identified. Independent audits confirm preservation
of all seven particular quality gains, matching frozen-baseline success coverage
for the paired fixtures, and no final >10% runtime or byte trigger among the six
original benchmarks. These finite checks do not prove complete search, global
optimality, arbitrary-plugin equivalence, or rollback success under undo errors.
