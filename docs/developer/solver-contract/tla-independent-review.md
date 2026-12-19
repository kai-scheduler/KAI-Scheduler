<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Independent TLA+ and comparison review

Review basis: accepted decisions in `decisions.md`, baseline solver and Statement
source, followed by the actual model and comparison drafts. This reviewer did not
author the model, configurations, runner, or Go harness. The review covers bounded
model evidence and test adapters; it cannot establish Go refinement.

## Independently derived adversarial obligations

These checks were recorded before implementation drafts were available.

- Admission success needs the complete selected batch, the original recursive
  gang tree and strict active-used progress. A reduced internal probe must not
  supply a public success. Resize instead needs room on the existing node,
  preserves the real task's placement and does not require count progress.
- Candidate generation, fallback and budget expiry must be reachable. Failure
  must be Unknown, with no live statement and successful undo restoring every
  explicitly modeled ledger. A budget cannot force a callback-level wall clock
  guarantee. Undo failure must not be reported as clean rollback.
- Victim batches must remain atomic across nodes. Core/protection and validator
  rejection must be exercised by reachable rejected candidates, not merely
  excluded from the universe. Recursive reservation moves must charge the source
  and destination exactly once. Device and NUMA identities matter even when the
  node is unchanged.
- Quality applies only to valid, policy-accepted outcomes and counts final
  effects once per task/job. A running pod evicted and relocated counts both
  eviction and relocation. Moving only a reservation counts disruption and
  relocation, but no actual eviction. Fully cancelling an eviction while
  restoring the original placement contributes nothing.
- Quality compares distinct disrupted jobs, actual eviction pods, relocated
  tasks, then descending frozen victim-rank sequences. The sequence `[1,8]`
  loses to `[3,5]`. Ranks are job UID identities from the common pre-search
  state, with first appearance winning across elastic batches. They cannot
  depend on search history or candidate enumeration order. Equal scores permit
  different placements; no hidden tie break is authorized.
- Every positive configuration needs reachable successful and relevant rejected
  paths; small finite bounds and retained-component assumptions must be explicit.
  Mutation negatives must report their named invariant, rather than succeeding
  on parser errors, missing Java, unrelated invariant failure or timeout.
- Liveness must assume the exact environmental recurrence, release and external
  success needed by its scenario. Fairness of one broad disjunctive action does
  not ensure each competing job is chosen. No general starvation-freedom claim
  follows from finite-state success.
- Go adapters need actual solver results and independent pre-state capture.
  Synthetic certificate enumeration alone cannot claim whole-suite coverage.
  External partial commit and recovery remain separate from speculative success.

## Findings raised during draft review

1. The first model draft used a flat two-task gang and no protected-victim
   example. Requested recursive original-tree satisfaction and reachable policy
   rejection of a protected candidate. The revised model includes recursive
   `Satisfied` over five tree nodes. Its empty spare leaf means the successful
   branch requires both populated leaves; this is a particular bounded hierarchy,
   not coverage of all subgroup structures.
2. Initial A/B plans differed first on disrupted-job count, leaving secondary
   counters and rank orientation unexercised. Requested isolated checks for each
   comparison stage and cancellation, rather than inferring them from one
   wrong-quality counterexample.
3. Initial comparison code accepted unexplained victim status-only changes and
   mutations of pending-job tasks outside the selected batch. The author added
   structural rejection. Same-location actual eviction must be distinguished from
   a fully cancelled eviction using final state, not location equality alone;
   that distinction was corrected too.
4. Initial TLC execution exposed an evaluator error from an unparenthesized
   conditional assignment. The runner correctly rejected the result, including
   negative cases; the model author corrected conditional grouping.
5. The first live fixture assumed direct JobSolver admission on an idle node.
   The real baseline returned Unknown for that fixture. The review required
   documenting this observation and preserving production behavior, rather than
   manufacturing baseline coverage.
6. Requested an actual conditional temporal check: the safety specification alone
   permits infinite stuttering. Eventual scheduling needs a separate specification
   with explicit recurrence/release/external-success assumptions.

## Independent executions

Run from `/private/tmp/kai-solver-contract` on 2026-12-06:

```sh
python3 -m unittest discover -s docs/developer/solver-contract/tla -p test_run_tlc.py -v
go test ./pkg/scheduler/actions/common/solvers/contractcheck -count=1
go test ./pkg/scheduler/actions/common/solvers -run TestContractComparisonLiveJobSolver -count=1
python3 docs/developer/solver-contract/tla/run_tlc.py \
  --jar /private/tmp/kai-tla-tools/tla2tools-1.7.4.jar \
  --java /Applications/GoLand.app/Contents/jbr/Contents/Home/bin/java \
  --output /private/tmp/kai-tlc-review \
  --case Admission --case Resize --case MutateWrongQuality --case WitnessPartialCommit
```

The six runner classifier tests and comparison package passed. The initial live
run found finding 5 above. After conditional-grouping fixes, independent TLC
checks passed: Admission 520 generated/211 distinct states, Resize 316/163,
MutateWrongQuality 261/82 (the named `QualityNoWorse` violation), and
WitnessPartialCommit 277/97 (the named `NoPartialCommitWitness` violation).
These counts describe that intermediate reviewed model; final suite evidence will
be recorded separately after the remaining findings are reconciled.

TLC needs a local Java management socket, denied by this sandbox. The model was
run with approved sandbox escalation; the earlier socket error was not counted
as verification. The runner requires the pinned jar checksum, a completed clean
positive run, or exit 12, a trace and exactly the named invariant for a negative.
Timeouts and parser/evaluator/runtime errors are failures. No runner defect was
found in this review.

## Final stable review

All actionable findings above were reconciled in the reviewed final drafts.
The independent final suite completed with **35/35 expected results: 14 positive,
13 mutation-negative and eight reachability witnesses**. Output, exact counts,
tool versions and source SHA-256 digests are in
`/private/tmp/kai-tlc-review-stable35/results.json`; `inputs_unchanged` and
`all_passed` are both true. The executable command was the TLC command above with
`--output /private/tmp/kai-tlc-review-stable35` and without `--case` filters.

| Positive configuration | Generated / distinct states |
| --- | --- |
| Admission | 521 / 212 |
| Elastic | 369 / 180 |
| Resize | 317 / 164 |
| Relocation | 665 / 244 |
| Failure | 261 / 81 |
| BudgetExhaustion | 64 / 23 |
| Protected | 521 / 212 |
| ProtectedOnly | 261 / 81 |
| SimulationFailure | 541 / 235 |
| QualityJobs, QualityEvictions, QualityRelocations, QualityRanks | 2 / 2 each |
| FairProgress | 453 / 144 |

`BaselineCovered` now catches premature failure despite a designated successful
baseline; `BaselineQuality` checks the fixed valid A certificate. The unused
best-seen `QualityNoWorse` diagnostic is excluded from normative configurations.
Thus the model does not demand that every replacement optimize all explored
candidates. Separate score fixtures isolate all four lexicographic stages with
independently stated winners and inversion negatives. Their final-effect sets
are stage-local supplied fixtures, not an independent feasibility proof.

ProtectedOnly makes the forbidden c-moving candidate the sole otherwise accepted
choice; its protection-bypass negative fails `ProtectedVictims`. A separate
witness reaches protected rejection. Failed Fit, fallback, clean Unknown,
fully cancelled eviction, same-node relocation, resize success and partial
external commit also have reachable witnesses. These checks address vacuity for
the represented scenarios, not exhaustive scheduler scenarios.

`FairProgress` checks an actual temporal property, rather than just a successful
reachable state. Its `ProgressNext` excludes caller discard, undo failure and
premature/failed external completion and requires release before completing.
Weak fairness of the broad action is sufficient for this particular finite,
acyclic, single-request protocol: every nonstuttering action advances its finite
phase/attempt/completed-operation measure. It would not imply fairness between
multiple competing requests. The documented claim is correctly limited to this
environment, with no starvation or wall-clock guarantee.

The runner now isolates each JVM's standard-module extraction directory and
checks source/config/runner digests remain unchanged during a suite. One review
run overlapping final author edits correctly failed that stability check; it is
not counted as passing evidence. The stable rerun above is authoritative.

Final independent Go checks passed:

```sh
go test ./pkg/scheduler/actions/common/solvers/contractcheck \
  ./pkg/scheduler/actions/common/solvers \
  -run 'TestComparison|TestPaired|TestPerformance|TestBaseline|TestContractComparisonLive' -count=1
python3 -m unittest discover -s docs/developer/solver-contract/tla -p test_run_tlc.py -v
```

The comparison layer rejects the previously identified unexplained state changes,
unselected pending-task mutations and duplicate device/NUMA identities. It freezes
the raw first-appearance job index, compares descending rank sequences, and checks
both validity gates before quality. Actual JobSolver capture covers the documented
five admission/failure fixtures and one resize fixture; baseline and current are
self-compared, with injectable implementations. The retained-policy observer also
rejects a candidate that bypasses the validator. Resize explicitly records the
baseline's false admission-progress boolean alongside its live statement and
successful search reason, then uses the approved resize-specific criterion.
Scalar capacity and node resource-accounting rollback are checked in these
fixtures. This does not instrument all existing action tests or independently
prove specialized policy/device behavior.

`ComparePerformance` keeps performance separate from validity and quality. It
checks matching caller-attested workload/configuration/budget/host keys and
repeated samples, calculates runtime/bytes/allocation medians, and triggers review
only above 10 percent runtime or byte regression. Exact 10 percent and allocation
counts alone do not reject a result. The tests exercise the threshold and overflow
boundary. Host stability and comparable measurement boundaries remain caller
obligations; this review performed no new performance experiment.

The bounded model assumes retained Fit/policy and successful undo contracts. Its
six identities provide scalar per-identity capacity, not realistic shared-device
or NUMA accounting. The recursive gang tree is one fixed five-node tree. Main
plans identify exact-placement restoration with cancellation; same-placement
eviction effects are instead represented by the separate effect-set fixtures.
Production Go is not connected by a refinement mapping or trace-conformance
proof. External commit is explicitly partial and recovery failures are exceptional.
With these declared limits, no unresolved blocking issue remains in the reviewed
model/runner/comparison scope. Full repository validation is the parent task's
responsibility; this reviewer changed only this report.
