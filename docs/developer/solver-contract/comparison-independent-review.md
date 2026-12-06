<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Independent comparison review

Reviewed against accepted decisions dated 2026-12-06 and specification v0.2.
Review scope: comparison.go, artifact.go, performance.go, their tests, the live
JobSolver adapters, and the TLA README/QualityOrdering relationship. Production
solvers were not changed by this reviewer. This is a bounded implementation
review, not a proof of refinement or retained-component correctness.

## Findings communicated for correction

1. **Final retained-policy acceptance was not bound to the returned scenario.**
   The live runner recorded the last callback's boolean, but independently checked
   only scalar feasibility after return. An implementation could validate a legal
   probe and then return a different final scenario without validating it. The
   existing negative that never called the callback did not cover this case.
   Require an accepted observation of the exact final scheduling projection or
   reconstruct and independently validate the returned scenario.
2. **The live status projection conflated real pods and reservations, and hid
   status-only rollback leaks.** `Status == Running` classified Bound/Binding pods
   as reservation-only for actual eviction counts. All non-active statuses were
   represented by the same empty placement and false booleans. Preserve raw
   statuses and classify real allocated pods separately from pipelined
   reservations; verify unknown/discard equality includes those statuses. The
   original fixtures used Running victims, so passing those fixtures did not
   exclude these counterexamples.

Both findings were sent to the author and parent reviewer and corrected. The
live adapter now requires equality between the accepted callback's captured
scheduling projection and the returned projection. An adversarial implementation
that changes the result after acceptance is rejected. TaskState now preserves raw
status; unsuccessful returns, unselected pending tasks and otherwise unchanged
victims cannot silently change it. Allocated/Binding/Bound/Running are real pods,
while Pipelined is a reservation. The new capture test checks all five statuses
and actual eviction with an unchanged placement followed by Pipelined status.

The corrected affected suites passed again independently (same second command
below). A final full, unfiltered run of both packages also passed:
`go test ./pkg/scheduler/actions/common/solvers/contractcheck ./pkg/scheduler/actions/common/solvers -count=1`
(0.429s and 4.133s respectively, using the same cache). No remaining blocking discrepancy was found within these bounded
fixtures. Retained-policy validation still assumes the solver supplies a truthful
ScenarioInfo describing the simulated state when it calls the validator; matching
the observation's snapshot does not reconstruct that interface's victim set.
An arbitrary future runner must discharge this adapter obligation or independently
reconstruct and validate its final scenario. This is not an untrusted-solver
policy certificate verifier. The final comparison.md explicitly records this
ScenarioInfo trust boundary as well.

## Independently checked behavior

Before corrections, both commands passed with
`GOCACHE=/private/tmp/kai-contract-go-cache`:

```sh
go test ./pkg/scheduler/actions/common/solvers/contractcheck -count=1
go test ./pkg/scheduler/actions/common/solvers/contractcheck ./pkg/scheduler/actions/common/solvers -run 'TestContract|TestComparison|TestPerformance|TestPersisted|TestFrozen|TestPaired' -count=1
```

Source/test checks independently confirmed first-appearance victim list indexes
(including repeated-batch gaps), private frozen ranks, detached runner inputs and
outcomes, UID/job membership checks, selected-batch protection, strict admission
progress, resize without task-count progress, reservation relocation without pod
eviction, same-node device and NUMA relocation, duplicate effect rejection, and
the `[8,1]` versus `[5,3]` orientation. Final cancelled effects are excluded;
same-location reservation after an actual termination remains an eviction.

Artifact replay calls RunPaired again with a required external validator; encoded
policy booleans do not bypass that callback. Unknown baseline results carry no
infeasibility or candidate-success requirement. The performance helper uses
separate runtime/bytes medians, records allocation-count medians, requires repeated
comparable samples, and uses a strict greater-than-10-percent review threshold.
These are caller-attested benchmark identities, not measured host stability.

QualityOrdering isolates each tuple level and the rank example. Its actual
eviction sets are independent of placement. The main model's exclusion of
same-placement restarts is now explicitly documented, so this model split is
consistent with the agreed score rather than an implicit equality claim.

## Coverage boundary

The six live fixtures compare current JobSolver with itself; they establish
adapter plumbing for bounded whole-GPU/CPU cases. They do not establish quality
for a replacement or instrument every existing scheduler test. Device/NUMA and
reservation counterexamples are certificate-unit cases, not live feature tests.
Policy, hierarchy, specialized feasibility, undo failures and external partial
commit remain separate retained-component/model obligations. No test here proves
heuristic completeness or global optimality.
