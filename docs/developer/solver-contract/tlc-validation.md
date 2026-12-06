<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# TLA+ and initial comparison validation, 2026-12-06

The model-check results below remain valid. The later
[reclaim comparison expansion](reclaim-comparison-validation.md) supersedes the
six-fixture coverage and ScenarioInfo correspondence limitation of this record;
final scenarios are now reconstructed independently from observed effects.

Accepted decisions: [decisions.md](decisions.md). Baseline is upstream main
`80fdef6373cedf3cec052b2942b8da82bce576db`; the previous prose/checker groundwork
is `dfc9e4e7`. Production JobSolver, NodeLocalGreedy, MultiNodeGang, reclaim,
placement, policy and Statement implementations are unchanged.

## TLA+ model checks

The final stable suite passed **35/35**: **14 positive checks**, **13 mutation
counterexamples**, and **8 reachability witnesses**. See the machine-readable
[results and input hashes](tlc-results.json), [suite manifest](tla/suite.json),
and [model assumptions/bounds](tla/README.md). A fresh independent reviewer ran
the full suite separately with identical outcomes and unchanged input hashes.

The state-transition module is [SolverContract.tla](tla/SolverContract.tla).
[QualityOrdering.tla](tla/QualityOrdering.tla) separately checks the four comparison
stages against independent expected winners. The model is actual executable TLA+;
no PlusCal translation or prose-only substitution is involved.

| Positive configuration | Generated / distinct states | Checked purpose |
|---|---:|---|
| Admission | 521 / 212 | Full batch, recursive original gang, ownership, accounting, regression coverage/quality |
| Elastic | 369 / 180 | Existing admission member, selected growth batch, cancelled victim eviction |
| Resize | 317 / 164 | Same-node growth with no new task-count progress |
| Relocation | 665 / 244 | Victim restoration chain and existing reservation movement |
| Failure | 261 / 81 | Rejected candidates return Unknown and no statement |
| BudgetExhaustion | 64 / 23 | Bounded Unknown without infeasibility claim |
| Protected | 521 / 212 | Reject forbidden victim while retaining a legal solution |
| ProtectedOnly | 261 / 81 | No legal baseline when only forbidden solution remains |
| SimulationFailure | 541 / 235 | Failed Fit followed by undo and fallback |
| QualityJobs / Evictions / Relocations / Ranks | 2 / 2 each | Independently expected lexicographic winner at each stage |
| FairProgress | 453 / 144 | Conditional temporal eventual completion |

FairProgress checks `EventuallyScheduled` with weak fairness of a finite acyclic
protocol and explicit assumptions: a fixed successful request, caller commits,
successful undo, successful finite external operations, and eventual resource
release. Ordinary Spec permits stuttering, exhaustion, external partial failures
and exceptional undo failure. No general starvation freedom is claimed.

## TLC negative checks

Each mutation must exit with invariant-violation code 12, name the exact expected
invariant, emit a state trace, and explore nonzero states. An unrelated invariant,
parser/evaluator/runtime error, timeout, or unfinished positive exploration fails
the runner. Six runner-unit checks exercise this classification.

| Mutation | Required violation |
|---|---|
| Leak unsuccessful statement | NoStatementOnFailure |
| Split atomic gang batch | VictimBatchIntegrity |
| Drop required admission task | Admission |
| Bypass validator | ValidatorAccepted |
| Incomplete speculative undo | CleanRollback |
| Pick worse-than-baseline result | BaselineQuality |
| Omit relocation from score | ScoreCorrect |
| Invert each of four quality stages | ExpectedWinner (four separate configurations) |
| Ignore protected victim | ProtectedVictims |
| Premature unsuccessful return despite designated baseline coverage | BaselineCovered |

The eight witness configurations deliberately assert the absence of admission,
resize, same-node relocation, partial external commit, clean Unknown, protected
candidate rejection, cancelled eviction, and failed simulation/fallback. Their
expected counterexamples establish reachability, preventing claims supported only
by unreachable success conditions. Witness failure is intentional and distinct
from a mutation of correct behavior.

## Toolchain and reproduction

Pinned official [TLA+ release v1.7.4](https://github.com/tlaplus/tlaplus/releases/tag/v1.7.4),
`tla2tools.jar` SHA-256:

```text
936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88
```

TLC identifies itself as Version 2.19, revision 5a47802. Execution used OpenJDK
21.0.5. The jar is a temporary external tool, not vendored into the repository.
Download the jar from that pinned release and provide a Java 11+ runtime:

```sh
python3 docs/developer/solver-contract/tla/run_tlc.py \
  --jar /path/to/tla2tools.jar \
  --java /path/to/java \
  --output /tmp/kai-tlc-results
python3 -m unittest discover -s docs/developer/solver-contract/tla -p 'test_*.py'
```

The runner rejects a different jar checksum and records hashes of every model,
configuration, suite and runner. It fails the run if those files change during
checking. Each JVM gets its own Java temporary directory: concurrent SANY runs
otherwise race over extracted standard-module filenames such as Naturals.tla.

Local complete logs/counterexamples: `/private/tmp/kai-tlc-results-final/`.
Portable log archive: `/private/tmp/kai-tlc-evidence.zip`. Those paths are local
artifacts; the committed JSON and executable suite preserve reproducibility.

## Comparison harness checks

See [comparison.md](comparison.md) for the injectable paired runner, detached
starting state, versioned baseline artifacts, exact score, actual capture coverage,
and required retained validation. The standalone scalar checker remains a separate
reduced oracle. No score can bypass a failed structural/policy validation gate.

The new performance helper implements the accepted **strictly greater than 10%**
median runtime or allocated-byte review trigger on repeated runs with matching
workload/configuration/budget/host keys. Allocation counts are informational.
Tests cover exact threshold, runtime-only/memory triggers, outliers, invalid or
incomparable series and integer-overflow boundaries. Metadata keys are caller
attestations; repeated samples alone do not prove measurement stability. A review
trigger is not an automatic rejection or permission to trade away validity.

Full current solver/reclaim integration, subgroup, policy and Statement tests
passed together; the new harness tests have additional targeted final reruns after
independent review fixes. The command and final repository validation status are
recorded in the final validation section below.

## Verification boundary

The finite model has six tasks, three victim jobs, six allocation identities,
three candidate plans, a fixed recursive subgroup tree, and scenario-specific
budget/policy assumptions. It enumerates feasible operation interleavings of those
plans, not all possible cluster states, real generator implementations, or arbitrary
subgroup trees. Its scalar Fit/Policy contracts do not prove DRA, GPU-sharing,
NUMA, storage, affinity, topology or hierarchical-fairness implementations.

TLC establishes checked model properties for those configurations, not Go
refinement. Baseline-versus-itself live captures establish harness plumbing, not
that a future rewrite passes. Six bounded live fixtures do not instrument every
existing action/e2e table; remaining fixtures retain ordinary expected-state tests
and need additional comparison adapters before claiming universal regression
quality coverage. External commit is intentionally non-atomic. Same-placement
restarts that remain actual evictions are checked by independent effect sets in
QualityOrdering/Go, while main-model exact-identity restoration assumes cancellation.

## Final Go and repository validation

Passed the combined existing and new suites:

```sh
go test ./pkg/scheduler/actions/common/... ./pkg/scheduler/actions/reclaim/... \
  ./pkg/scheduler/actions/integration_tests/reclaim/... \
  ./pkg/scheduler/plugins/nodelocalgreedy/... ./pkg/scheduler/plugins/multinodegang/... \
  ./pkg/scheduler/api/podgroup_info/... ./pkg/scheduler/plugins/proportion/reclaimable/... \
  ./pkg/scheduler/plugins/minruntime/... ./pkg/scheduler/framework/... -count=1
```

After independent-review corrections, an unfiltered final
`go test ./pkg/scheduler/actions/common/solvers/... -count=1` passed again,
including real-pod status, same-location eviction, accepted-probe/final-state
mismatch and failed-result raw-status regression checks. Both independent reviewers
also ran their affected suites. Reports are
[tla-independent-review.md](tla-independent-review.md) and
[comparison-independent-review.md](comparison-independent-review.md).

The live adapter verifies that retained validator acceptance was observed on the
exact returned scheduling snapshot. It still assumes that ScenarioInfo supplied
to the retained callback truthfully describes that state. A future arbitrary
implementation must discharge that correspondence obligation or reconstruct its
final scenario independently; this harness is not an untrusted policy-certificate
verifier. That limitation is distinct from the fixed stale-probe acceptance defect.

Ten one-operation baseline samples were recorded for each of the existing
10-node large-job and single-GPU full-cycle benchmarks; raw samples and measurement
metadata are in [benchmark-baseline.json](benchmark-baseline.json). Median values:

| Workload | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| Large-job reclaim, 10 nodes | 115691687.5 | 4874016 | 53304.5 |
| Many single-GPU jobs full cycle, 10 nodes | 126275271 | 9092584 | 97005.5 |

These are repeated baseline observations, not a candidate comparison, latency SLA,
or proof that one-operation sampling is sufficiently stable for a 10% trigger.

`make validate LOCALBIN=/Users/dlifshitz/Documents/Projects/KAI-Scheduler/bin`
completed manifest/license/mock generation, formatting and `go vet ./...`, then
failed at Docker-based golangci-lint v2.11.3 because the Docker daemon was
unavailable. All generated tracked files match the baseline. The cached local
fallback `go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.11.4 run -v -c .golangci.yaml`
passed with **0 issues**. This patch-version fallback is not a claim that the exact
Docker CI environment or full make-validate command passed. `git diff --check`
passed. No cluster e2e run was performed for this formal-model/harness change.
