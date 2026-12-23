<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Algorithm rewrite adversarial review

Reviewed the evolving working-tree implementation after refactor commit `7885`
on `codex/solver-algorithms`, including the newly introduced victim-bundle search,
final-effect scoring, and discard/replay refinement. This is a bounded source and
test review, not a proof of heuristic completeness or Go refinement from TLA+.

## Found and repaired: residual core selection broke an elastic victim gang

Severity: P1 before repair. A three-pod victim with minimum two is peeled into an
elastic singleton followed by its residual two-pod core. The initial bundle
implementation offered that residual core independently. The retained eviction
selector assumes earlier elastic removals already happened when it reaches core
eviction. Violating that assumption allowed a successful real JobSolver result
which evicted two running pods and left one surviving pod below the victim's
original minimum.

The new `TestAlgorithmAdversarialElasticCoreKeepsRemainingVictimGang` uses the real
default generators and retained reclaim policy: one pending two-GPU task, one
three-GPU node, and the three one-GPU running victim tasks. Before repair its
candidate assertion failed with one surviving task. After repair both the frozen
baseline and rewritten solver pass with zero surviving tasks.

The repair attaches each peeled batch's earlier same-job dependencies and closes
every seed/expansion before deduplication and scoring. The 64-bit representation
is bounded by the final maximum 16 queue pops, hence no more than 16 batches.

The regression deliberately checks the original hierarchy cloned with only
active-allocated survivors. Calling `IsGangSatisfied` directly on the speculative
original job misses this defect because Releasing tasks count as active-used until
termination. This distinction matters for future victim-gang validation.

## Other checks

- Final quality observes live post-simulation task state, deduplicates victim jobs,
  and freezes ordering before probes. Placement identities include node, fractional
  device groups, claims and NUMA placement. Unknown victim ranks are conservative.
- Independent bundles construct fresh accumulating filters. This avoids carrying
  capacity/affinity witnesses from a different alternative.
- Scalar CPU/GPU pruning includes all nodes and clips negative idle capacity,
  making it optimistic; device and topology acceptance remains with retained
  filters/simulation. Specialized coverage also retains the baseline stream.
- Refinement captures baseline feasible nodes before a successful simulation can
  enlarge the shared map. Every trial and replay receives a fresh cloned map.
- Candidate copying preserves atomic representative partitions. Each successful
  trial is discarded before the next; final replay revalidates and compares the
  live final score against its saved certificate score.
- The original incumbent is retained as a fallback certificate when refinement
  finds an improved alternative. Replay makes at most two attempts per saved plan.
  Replay can still fail under placement nondeterminism or nonrepeatable policy;
  no blanket replay-success guarantee follows from these tests.
- Review raised missing budget checks while freezing the rank queue; the current
  implementation now checks the job budget between pops. Snapshot capture still
  scans active tasks, so large-cluster costs require measured performance review.
- Candidate search bounds are 16 queue pops, 24 frontier expansions and 128
  queued frontier entries. Refinement examines at most four more candidates and
  reserves half the remaining allowance for finalization. Budgets remain
  cooperative, with retained simulation and certificate replay as work units.
- Full admission and final recovery attempts use the rewritten factories.
  `HintProbe` selects the frozen generators only for discarded prefix recovery
  probes, where `accept == nil`; it does not route final admission through the
  old implementation. Atomic representatives are materialized lazily after scalar
  capacity qualification rather than cloned for every indexed pool entry.
- Failed-plan memoization now uses pending task identities, the combined recorded
  and potential victim set, atomic representative partitions, and the effective
  union of initial feasible nodes and all victim nodes. Thus it can recognize the
  same simulation plan reached through a different hint route without merging
  plans with different restoration batches or node domains. These are heuristic
  failed-search hints, not proof that a plan is infeasible under every placement
  order. The frozen comparator keeps its original memoization behavior.

## Validation

Command, run after the dependency repair:

```sh
GOCACHE=/private/tmp/kai-contract-go-cache go test ./pkg/scheduler/actions/common/solvers ./pkg/scheduler/plugins/nodelocalgreedy ./pkg/scheduler/plugins/multinodegang -count=1
```

All three packages passed. The focused live regression passed for baseline and
candidate. Its earlier unfixed run failed on the survivor invariant, establishing
that the new assertion detects the production defect rather than merely tracking
the revised candidate stream. Earlier full-package failures were changed
probe-order expectations; those have been updated for direct-full-first search.

No additional blocking production defect was established in this review. This
does not replace broad action comparisons, specialized resource/policy tests,
repeated performance measurements, or repository validation performed by the
implementing agent.

## Independent work-limit tests

The reviewer authored `algorithm_work_limit_test.go` and independently ran:

```sh
GOCACHE=/private/tmp/kai-contract-go-cache go test ./pkg/scheduler/actions/common/solvers -run '^TestAlgorithmWorkLimit' -count=1 -v
```

All four tests passed:

1. Sixty-four distinct, genuinely simulated plans reach retained validation and
   are rejected; the result is attempt-limit exhaustion with no live statement,
   restored pending/victim placements and unchanged node accounting.
2. A complex solution accepted on attempt 64 transfers its still-live statement;
   it is not discarded for refinement or replay. The caller's discard restores
   the original task state and accounting.
3. Ten full, ten prefix and ten final recovery simulations in one generator share
   the same allowance with 34 simulations in the next generator; the job stops at
   64 rather than resetting the cap at a probe or generator boundary.
4. A deliberately nonrepeatable validator accepts the initial complex solution,
   then rejects refinement and both replays of the original certificate. Recovery
   probes run and fail cleanly: 15 search attempts and two separately counted
   replay attempts, with no leaked statement, placement or resource accounting.

The job-wide search cap is `max(64, 8 * selectedTasks)`, with at most four reserved
certificate replays counted separately. `shouldStopSearch` stops the current job
on cap exhaustion. Reclaim/preempt action stop switches continue to stop an action
only for deadline exhaustion/not-attempted, allowing later jobs after one capped
search. The cap narrows exploration. Faster capped failures must be reported as
reduced work/coverage, not equal-coverage search efficiency or infeasibility.

## Final full-run artifact audit

This subsection audits the implementing agent's full run; it is distinct from the
reviewer's focused test executions above. A lightweight Python audit of
`solver-algorithms-results.json` against
`/private/tmp/kai-algorithms-tests-verified.jsonl` confirmed:

- The raw log SHA-256 matches
  `46a2cd77e450e8c7f5f304bb118d63084f1bed4345698b3e534cfadd34469f0e`.
- The raw JSON event log contains 25 package passes and zero failure events.
- All nine recorded production-source hashes match the reviewed working tree.
- Independently recomputed lexicographic score comparisons give 235 original
  attempts: 205 original successes preserved, five strictly better and 200 equal;
  the other 30 remain unknown.
- Two additional real default-factory witnesses both improve disrupted jobs from
  two to one. Including them gives 237 attempts, 207 preserved successes, seven
  improvements, 200 ties and no quality regression among successful baselines.
- Recomputed reason counts match the artifact: baseline 207 solved/30 generator
  exhausted; candidate 207 solved/28 generator exhausted/two attempt-limit
  exhausted. Those two capped unknowns provide no same-coverage efficiency claim.

No CPU tests or benchmarks were launched during this final audit, to avoid
competing with the implementing agent's official repeated benchmark run. Its
performance conclusions and repository-wide validation remain separate evidence.

## Final benchmark artifact audit and remaining review triggers

The reviewer independently parsed all 14 raw benchmark logs referenced by
`solver-algorithms-benchmarks.json`: every SHA-256 matched; every log contained
six benchmark samples and no failure; all 84 artifact samples matched their raw
iteration counts and metrics. Seven paired rounds alternate baseline/candidate
order, with three iterations per sample and session construction inside the
measurement boundary. Independent median calculations matched every recorded
runtime, allocated-byte and allocation-count median. All six performance-review
objects match the actual `ComparePerformance` rule (strictly greater than 10%
median regression). The benchmark's nine source hashes equal the full-run result
artifact's hashes and the reviewed production files.

| Workload | Runtime change | Allocated bytes change | Review trigger |
| --- | ---: | ---: | --- |
| Large jobs, 10 nodes | -4.31% | -41.42% | None |
| Large jobs, 100 nodes | -30.35% | -53.37% | None |
| Many single-GPU jobs, 10 nodes | +1.64% | +0.19% | None |
| Many single-GPU jobs, 100 nodes | +10.77% | +5.67% | Runtime |
| Unschedulable distributed job, 10 nodes | +1.68% | +11.50% | Allocated bytes |
| Unschedulable distributed job, 100 nodes | -24.63% | -27.10% | None; reduced exploration |

The two triggered cases remain documented review findings, not waived checks.
The 100-node unschedulable improvement uses 80 candidate simulations versus 286
baseline simulations and therefore measures a bounded-work tradeoff, not equal
exploration coverage. The 10-node unschedulable case instead performs 17 candidate
simulations versus 16 baseline simulations, with an extra indexed search before
prefix recovery; this and queue/filter/index construction provide concrete extra
work consistent with its allocation increase.

The reviewer also inspected the implementing agent's separate 100-node many-job
CPU profiles and memory allocation profiles at
`/private/tmp/kai-algorithms-many-{candidate,baseline}.{cpu,mem}`. Memory profile
`alloc_space` totals were about 725 MB candidate versus 702 MB baseline; sampled
priority-queue push allocations were about 126 MB versus 82 MB. Both profiles
also show substantial retained victim-candidate collection and pending-job-map
allocation. Source inspection confirms extra frozen-rank queue construction and
new search indexing alongside retained prefix/fallback queue construction, so
queue duplication is a plausible contributor requiring follow-up optimization.
Sampled allocation profiles do not isolate causation or replace the official
repeated allocation measurements.

CPU top reports are dominated by runtime wakeups/condition signaling (about 65%
candidate and 60% baseline), with short samples. They do not establish a precise
scheduler-function cause for the +10.77% repeated median runtime increase. The
profiled invocations are diagnostic evidence separate from the seven official
paired rounds. No global performance improvement, statistical confidence bound,
or automatic acceptance of the two review triggers is claimed.
