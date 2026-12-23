<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Independent solver rewrite review

Reviewed 2026-12-06 in `/private/tmp/kai-solver-contract`, branch
`codex/solver-rewrite`. This review read the accepted decisions and implementation
independently, supplied early findings, and then inspected the completed production
diff and new regression tests. No production files were edited by this reviewer.

## Findings

No blocking correctness defect was found in the final production diff within the
reviewed scope. This is a source review and bounded execution result, not a proof
of Go refinement, complete search, optimal quality, or starvation freedom.

- Admission acceptance checks the original job's gang hierarchy, active-task
  progress, and placement of every task in the selected batch. A relaxed probe
  representative cannot establish ordinary admission success.
- The final acceptance predicate is composed with the retained policy validator
  before `byPodSolver` reports success. Rejection therefore follows its existing
  statement discard and feasible-node-map rollback paths, and search can continue
  to another candidate in the same stream.
- Successful prefix statements are discarded and their ownership cleared before
  continuing. A failed heuristic prefix no longer suppresses an independent full
  batch attempt. Prefix search remains a hint heuristic; its returned integer is
  not evidence of the true maximum feasible prefix.
- Resize acceptance checks the actual task's existing node and retained in-place
  growth-capacity predicate without requiring task-count progress. The real
  deferred-resize paired fixture exercises growth that initially requires reclaim;
  the smaller new unit regression separately checks the returned success flag.
- Generator registration order and generator deadlines across probes are retained.
  `BeginJob` remains responsible for the minimum job allowance. MultiNodeGang's
  eager construction preserves the original check boundary before the first
  candidate request. NodeLocalGreedy materializes one candidate per request while
  retaining the victim stream and whole-job selection behavior.
- Candidate-stream equivalence checks include recorded victims, elastic jobs, and
  representative batch membership. Both frozen generator sources match the
  pre-rewrite sources after identifier renaming. The frozen JobSolver matches
  after identifier renaming apart from removal of its duplicate shared queue type
  declaration and the corresponding unused import.
- Paired fixture execution now selects the frozen orchestration and both frozen
  default generators on the baseline side. It rebuilds common starting state and
  uses the existing independent final-effect reconstruction. The small live
  contract fixtures also compare frozen baseline against candidate; they no
  longer compare candidate against itself.

## Independently executed checks

The following command passed on the reviewed diff with the warm writable cache:

```sh
GOCACHE=/private/tmp/kai-contract-go-cache go test \
  ./pkg/scheduler/actions/common/solvers/... \
  ./pkg/scheduler/plugins/nodelocalgreedy/... \
  ./pkg/scheduler/plugins/multinodegang/... \
  ./pkg/scheduler/test_utils/solver_comparison \
  -run 'TestContract|TestGeneratorRewrite|TestRewrittenGenerators|TestScenarioPortfolio|TestSearchBudget' \
  -count=1
```

The command completed successfully in 13.9 seconds. Packages reporting
`[no tests to run]` only compiled under this name filter; this command must not be
described as their full test suite. Reviewed tests include original-hierarchy
rejection and continued search, baseline-prefix-miss/candidate-success, resize
success, live baseline quality comparisons, and generator candidate equivalence.

## Limits and remaining validation ownership

Statement rollback guarantees remain conditional on successful undo. The retained
`Statement.Discard` ignores undo-operation errors; this review does not claim
exceptional recovery failures produce clean state. External partial commit and
recovery behavior remain retained, with no new atomicity promise.

The production search still returns the first accepted full candidate. The
accepted quality order is evaluated from final effects in paired tests; the
rewrite does not exhaustively optimize every possible valid placement. Passing
finite comparisons establishes coverage and quality only for their actual
fixtures, configurations, and budgets. Device, NUMA, storage, fairness, and policy
correctness continue to depend on retained specialized components and tests.

The root agent owns reporting the complete action-suite comparison totals,
performance samples, and `make validate` result. This review did not independently
repeat those broader runs or infer their completion from a partially written log.
TLC results were not used as evidence that these Go paths conform to the model.
