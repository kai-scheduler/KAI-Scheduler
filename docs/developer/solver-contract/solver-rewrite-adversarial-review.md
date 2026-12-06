<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Independent solver rewrite review

Reviewed 2026-12-06 in `/private/tmp/kai-solver-contract` against pre-rewrite
commit `80415270`. This review examined the current JobSolver rewrite, both
generator rewrites, frozen implementations, comparison adapter and focused tests.
No production code was changed by this review.

## Findings

No unresolved correctness blocker was found in the reviewed changes. This is a
source review and bounded executable check, not proof of refinement, optimality,
complete regression coverage or retained-component correctness.

An early benchmark concern was reported: the proposed `BenchmarkFixture` reused
the input topology directly, unlike the comparison adapter's independently
rebuilt, detached inputs. The builder assigns tasks into supplied subgroup trees
and invents unspecified fractional-device UUIDs. Such timing results would need
their own equivalence verification. That unused helper was removed during review;
performance acceptance must use the separately executed original benchmark
workloads and record their measurement boundaries and results.

## Baseline isolation

A mechanical comparison reversed the `baseline` identifier renames in all three
frozen files and compared their complete contents against `git show HEAD:<path>`.
Both generator files were identical after renaming. JobSolver differed only by
omission of the duplicate `GenerateVictimsQueue` declaration and its unused import.
The production solver/generator files at pre-rewrite HEAD also had no diff from
the accepted upstream reference `80fdef6373cedf3cec052b2942b8da82bce576db`.

Baseline orchestration and factories therefore remain independently selectable.
The factory-isolation test replaces candidate factories with panicking factories,
successfully runs baseline, then verifies candidate still invokes the originals.
Simulation, policy, builders, budgets, fingerprints and Statement machinery remain
shared deliberately. Comparison agreement cannot independently validate those
shared implementations.

## Admission, resize and ownership

The final admission guard closes over the original selected task list and original
job. It checks original gang satisfaction, active-used progress and allocation of
every selected UID. It does not accept the partial representative's relaxed gang
minima as the original contract.

The guard is composed into the retained scenario validator, so rejection follows
the retained Statement discard and feasible-node restoration path before search
continues. Prefix successes save victim hints, discard their Statement and clear
its pointer; only a final accepted simulation transfers ownership. Ordinary
terminal paths return no Statement. This reasoning assumes retained undo succeeds,
as specified; exceptional undo recovery is not strengthened by the rewrite.

Resize resolves the real task from the session and tests its frozen original node
and available CPU/memory. It does not require active-task-count progress. The live
deferred-resize test starts with an actually overcommitted node and checks growth
readiness and discard restoration. The small helper resize test starts already
growth-ready, so it alone would not establish useful reclaim behavior.

The failed-prefix regression explicitly distinguishes the frozen baseline from
candidate: baseline stops at the failed prefix, candidate tries and solves the
full batch. Terminal budget results still prevent that extra attempt.

## Generators, mutable state and budgets

NodeLocalGreedy drains all node choices from its accumulated state before
advancing its mutable builder; each emitted candidate owns new scenario maps and
potential-victim representatives. Recorded representatives are reused by
`NewSubScenario`. On the reviewed retained path these are descriptors: simulation
allocates the actual session jobs and policy `GetVictims` refreshes its candidate's
victim-task slice, not another candidate's map. No new mutable alias leak was found.

The baseline/candidate stream test covers one through four nodes, elastic and
rigid jobs, recorded victims, flattened task sets and atomic victim batches. It
drains streams without interleaving simulation; equivalence under simulation and
discard is consequently supported by source tracing and the live solver/action
comparisons, rather than this stream test alone.

MultiNodeGang still constructs its queue/builder eagerly. This preserves the
retained boundary between construction and the first portfolio budget check.
NodeLocalGreedy still constructs its queue lazily. The rewritten generators latch
exhaustion. JobSolver passes one generator budget through all probes and preserves
minimum job allowance and terminal stop behavior in the focused budget tests.

## Independent executable checks

All following checks passed with `GOCACHE=/private/tmp/kai-contract-go-cache`:

```sh
go test ./pkg/scheduler/plugins/nodelocalgreedy \
  -run 'TestGeneratorRewrite|TestRewrittenGenerators' -count=1
# package time 4.585s

go test ./pkg/scheduler/actions/common/solvers \
  ./pkg/scheduler/test_utils/solver_comparison \
  -run 'TestContract(FullBatch|Rejects|Resize|ComparisonLiveDeferredResize)|TestBaselineUsesFrozenFactories' \
  -count=1
# package times 3.048s and 3.709s

go test ./pkg/scheduler/actions/common/solvers \
  -run 'TestSolveWithResult(UsesMinJobBudget|ReportsDeadline|RunsCompletePartialSearch|UsesJobGeneratorOrder|StillSolves)|TestSearchMaxSolvableKStops' \
  -count=1
# package time 0.988s
```

An initial invocation using the default Go build cache could not start because
that cache was inaccessible in the sandbox. The successful commands above use
the writable warm cache. Full action suites, performance medians and repository
validation are owned by the main execution and are not claimed as independently
rerun here. TLC was not run or used as evidence for Go correctness in this review.
