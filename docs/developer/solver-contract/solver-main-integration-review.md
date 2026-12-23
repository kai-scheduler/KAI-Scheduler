<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Independent main integration regression review

Reviewed the pending merge of `origin/main` at `f02caaa` into the solver branch,
2026-12-06, in `/private/tmp/kai-solver-contract`. The reviewer changed only
`main_integration_adversarial_test.go` and this report. The root owns production
fixes, the complete repository test run, generation and validation.

## Historical cause and fixes

The supplied reproduction log contains two real failures in tests newly supplied
by main: a completed core-only scenario and a whole-job scenario were both
simulated instead of deduplicating, and node-local elastic reclaim disrupted
unrelated nodes. These are reproduced integration regressions, not production
incident evidence.

The previous dependency mask chained every elastic removal to all preceding
removals. Independent surplus therefore dragged unrelated victims into a local
proposal. The correction keeps independently removable surplus batches separate
and closes only the final residual core over preceding removals. Multi-batch
local seeds now require a common node before closure. Dependencies can still add
cross-node tasks when necessary to remove the original core safely.

An independent hierarchical regression builds three nested elastic groups under
a root requiring two groups. The actual queue produces five batches, four
independent. All 31 nonempty dependency-closed subsets leave either no victims
running or a survivor set satisfying the original root hierarchy. This checks
the relaxed masks against concrete surviving tasks, rather than counting
Releasing tasks as satisfied gang members. It is finite evidence, not a proof
over every possible hierarchy or plugin ordering.

Completion canonicalizes potential partitions only for jobs to which it actually
adds stale leftovers. Recorded partitions remain independent. A new regression
requires the original recorded representative pointer to survive, joins the two
completed potential tasks into one representative, preserves two unrelated
potential partitions, and checks fingerprint idempotence. Canonicalizing every
partition indiscriminately would violate this test.

Refinement must perform the same completion as primary evaluation before retained
simulation. A new regression supplies a whole-job three-victim incumbent, then a
two-victim core alternative. The validator must see all three tasks on every
initial/trial/replay call, with at least three calls; the final survivor set must
satisfy the original gang, and discard restores original victim/pending states.
This specifically exercises the lookahead path missed by the upstream primary
evaluation test.

## Additional capacity regression discovered during review

The new external completion changes the meaning of a pre-completion capacity
bound. A retained NodeLocalGreedy outer prefix is validated before its per-node
projection. Its projected core-only plan can therefore lack enough scalar GPUs
until `addVictimsLeftStale` supplies the remaining original job tasks. Rejecting
that projection before completion can hide a useful fallback route, particularly
when the job lies outside the bounded improvement index.

The independent witness has three pending one-GPU tasks, a victim minimum of two,
two core tasks on one node and a surplus task on another node. Completing the
two-task projection produces three victims and passes the actual retained
simulator. Before repair, `VictimBundleGenerator.Next` rejected that projected
fallback and returned nil. This failed at the explicit reachability assertion in
`/private/tmp/kai-main-integration-adversarial-capacity.log`; the prior feasibility
assertion passed. The test supplies the fallback projection directly to isolate
the post-index path; it does not claim to be a full seventeen-job action replay.

The root's conservative repair bypasses a negative whole-GPU fallback bound for
Preempt/Reclaim when any selected job omits original tasks. Later completion may
add credits, so the incomplete bound cannot establish rejection. Whole-job plans
retain the original pruning, and consolidation retains its non-completing path.
Bypassing more partial plans than strictly necessary costs exploration but does
not falsely reject a feasible completed plan. Completion remains outside the
generator, avoiding mutations to emitted-key/quality state during indexing.

The capacity boundary test passed after repair. The first repair also exposed a
nil-context panic in existing specialized-mode unit controls; this was reported
to the root for a guard. Production contexts are populated, so this was a helper
compatibility regression rather than a demonstrated live scheduler nil path.

## Independently executed checks

The original stale-completion action tests, both node-local reclaim sizes, the
earlier elastic-core gang regression, and the first two new adversarial tests
passed in a focused multi-package execution. Packages with no matching tests
only compiled. Log: `/private/tmp/kai-main-integration-independent-tests.log`.

After the nil-context guard, all four new adversarial tests and all existing
`TestFallbackGPUCapacity` cases passed in an independent final run:

```sh
GOCACHE=/private/tmp/kai-contract-go-cache go test \
  ./pkg/scheduler/actions/common/solvers \
  -run '^TestMainIntegration|^TestFallbackGPUCapacity' -count=1 -v
```

Log: `/private/tmp/kai-main-integration-capacity-final.log`.

Each new test was also mutation-checked separately using Go `-overlay`, without
editing the shared production files. Reverting only canonical completion to the
merged main version fails the potential-representative identity assertion;
reverting only the dependency fix fails independent surplus reachability;
reverting only refinement completion exposes two victims to the validator;
reverting only capacity handling rejects the simulator-proven fallback plan.
All four runs reached and failed their intended assertions, with no build errors.
Overlays and complete failure logs are in
`/private/tmp/kai-main-integration-mutations/`.

No blocking review finding remains after these repairs. No full-suite or
benchmark claim is inferred from these focused executions. Main integration
changes generator dependencies and completion, so earlier quality/performance
measurements are historical evidence rather than a fresh measurement of this
merged source.

## Elastic generator assertion follow-up

The root's first complete diagnostic run found an older rewrite-added generator
test requiring every emitted alternative to be a literal prefix of the peeling
order. That requirement conflicts with independently selectable surplus: a later
surplus singleton can safely leave the original minimum intact without evicting
an earlier singleton. The assertion was stronger than the gang invariant and
was coupled to the repaired implementation's former ordering.

The revised test still covers both default generators and victim sizes three
and five. It derives the final core from the retained peeling routine, requires
any candidate touching that core to include the complete original victim size,
checks each candidate's actual surviving task set against the original gang,
and requires that the full eviction alternative is emitted. Inputs, minima,
generator factories and the complete-eviction reachability requirement are
unchanged. This legitimately permits independent surplus while retaining the
specific core protection that motivated the original regression. This follow-up
was a light source review; the root owns its execution and final full test run.

## Final full-test and paired-quality evidence audit

The reviewer independently inspected the root's completed
`/private/tmp/kai-solver-make-test-final.log`: 234 Helm tests passed, 192 Go
package result lines report success, no failure lines occur, and the make target
reports successful completion. This is an audit of the root's execution, not a
second independent full repository execution.

`solver-main-integration-results.json` matches its raw JSON log SHA-256 at
`/private/tmp/kai-solver-main-quality.jsonl`. All three recorded packages passed
without failure events. The exact set of 237 package/test attempt identities
matches the previous uncapped artifact. Every baseline outcome and score is
unchanged. Every previous candidate success remains successful with a no-worse
score; all baseline successes carry live candidate statements. Both sides retain
207 solved and 30 generator-exhausted results.

All seven particular strict improvements retain their exact test identities:
five existing gains and two default-generator witnesses. The reviewer checked
all per-attempt raw outcome/statement flags and final-effect score text against
the artifact, summed fixture totals independently, and verified all 14 recorded
production hashes against the current reviewed source.

## Final merged-source benchmark audit

The reviewer independently audited `solver-main-integration-benchmarks.json`:
all 14 raw-log SHA-256 values match, the seven paired rounds alternate side
order, every log has six distinct workloads, and all 84 sample iteration counts
and metrics match the raw three-iteration benchmark rows. No raw log contains a
failure. Every runtime, allocated-byte and allocation-count median was independently
recomputed. All 14 production hashes match the reviewed working files and the
paired-quality artifact. The candidate revision identifies the pre-merge HEAD;
those hashes identify the actual measured merged working source.

All six stored Go performance-review objects agree with those medians and the
strict `candidateMedian > baselineMedian * 1.1` rule. All 12 runtime/byte flags
are false. Final changes from the `80415270` detached baseline are:

| Workload | Runtime change | Allocated bytes change |
| --- | ---: | ---: |
| Large jobs, 10 nodes | -4.53% | -41.72% |
| Large jobs, 100 nodes | -28.47% | -53.41% |
| Many single-GPU jobs, 10 nodes | +1.28% | -1.11% |
| Many single-GPU jobs, 100 nodes | +0.87% | +1.65% |
| Unschedulable distributed job, 10 nodes | +1.58% | +5.31% |
| Unschedulable distributed job, 100 nodes | +8.47% | +6.77% |

The 100-node failure runtime remains slower by 8.47%, below the agreed trigger;
the absence of a trigger does not mean zero regression or statistical confidence.
Failure simulations are consistently 15 versus 16 at 10 nodes and 195 versus
286 at 100 nodes, candidate versus baseline. The count cap remains absent;
canonical duplicate hints and conservative pre-simulation filtering change the
explored streams. This report does not relabel those streams as identical
exploration. No 500-node result is included or claimed.

No production optimization was made in response to interim benchmark samples.
The final measured hashes are the same hashes whose paired quality was audited
above. These finite checks resolve the requested performance-review triggers
for the six original 10/100-node workloads; they do not prove universal scheduler
performance or coverage.
