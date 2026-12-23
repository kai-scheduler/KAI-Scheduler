<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Reclaim comparison expansion validation, 2026-12-06

The comparison adapter now reconstructs final policy scenarios from actual
session effects and frozen preattempt input. Solver-supplied `ScenarioInfo`,
victim strings and callback acceptance are not evidence for this gate. See
[the adapter contract](comparison.md) and
[per-fixture machine-readable results](reclaim-comparison-results.json).

Source main: `80fdef6373cedf3cec052b2942b8da82bce576db`. Harness parent:
`8e24ae7f`. Production JobSolver, NodeLocalGreedy, MultiNodeGang, reclaim actions,
policy, placement and Statement implementations are unchanged. The default paired
runs compare current against current. A future implementation must be injected
through `solver_comparison.Options.Candidate` while retaining `Current` as baseline;
these results do not certify a future rewrite.

## Existing reclaim tests

Final command, after all code changes:

```sh
go test ./pkg/scheduler/test_utils/solver_comparison \
  ./pkg/scheduler/actions/common/solvers/... \
  ./pkg/scheduler/actions/reclaim \
  ./pkg/scheduler/actions/integration_tests/reclaim -count=1 -json
```

All eight packages passed. Full reclaim action package: 58.277s; full reclaim
integration package: 103.203s. Original expected-outcome assertions and multi-round
action sequences also ran and passed. The result artifact records package outcomes,
individual fixture invocation statistics and the raw JSON log's SHA-256.

| Instrumented scope | Fixture invocations | Admission attempts | Resize attempts | Successful pairs | Unknown pairs | No-target skips |
|---|---:|---:|---:|---:|---:|---:|
| Action catalogs | 97 | 82 | 12 | 71 | 23 | 14 |
| Integration catalogs | 55 | 50 | 0 | 46 | 4 | 14 |
| All catalogs | 152 | 132 | 12 | 117 | 27 | 28 |
| Actions including bespoke regressions | 104 | 86 | 14 | 76 | 24 | 15 |
| Integration including bespoke regressions | 61 | 135 | 0 | 129 | 6 | 14 |
| Total including bespoke regressions | 165 | 221 | 14 | 205 | 30 | 29 |

These are invocation counts, not distinct fixture names. A fixture can contain
multiple target jobs. Each target is solved independently from the common fixture
boundary, rather than committing preceding compared targets. Unknown means a real
attempt without a returned solution; it does not prove infeasibility. A no-target
skip means there was no eligible admission or deferred resize at that boundary.
The artifact identifies each invocation so skips and attempted failures are visible.

Action catalogs cover fair share, departments, gangs, elasticity, nested subgroups,
GPU memory, MIG, anti-affinity, NUMA and resize. Integration catalogs cover basic,
fractional, MIG and GPU-DRA fixtures. Bespoke calls cover queue anchors, terminating
claims, missing PVCs, duplicate scenarios, deferred resize with pending demand,
distributed topology, cross-hierarchy queues, many single-GPU jobs, fractional
compute mode and DRA overflow. Comparison is outside benchmark timing loops.

Integration adapters prepare independent builds with retained allocate/consolidation
and any documented fixture setup before reclaim. They compare individual returned
live statements, validate before commit and discard. They do not instrument every
later round of the original integration tests. Plumbing-only queue/budget tests
retain ordinary assertions without inventing scored solutions. Cluster e2e tests
were neither instrumented nor run by this change.

## Scenario reconstruction and negative checks

`BeginJob` freezes the caller-authenticated target, exact ready admission batch or
real resize demand, original full victim jobs, immutable subgroup metadata, initial
victim eligibility and protected semi-preemptible core tasks. Final status,
node, full fractional allocations, claims and NUMA placement determine affected
victims. Full undo removes effects; reservation relocation remains an effect.
Affected victim tasks carry detached final accepted quota/allocation fields while
original full job descriptors and immutable requests remain frozen. Queue policy
uses its existing preattempt baseline; it is not reset after simulation.

Helper and scalar checker tests passed, including these negative boundaries:

- The same retained policy validator accepts supplied scenarios with omitted or
  fabricated victims, wrong preemptor or misleading resize descriptors, then
  rejects the actual independently reconstructed illegal effects.
- Initially non-preemptible jobs, minimum-runtime-protected jobs and protected
  semi-preemptible core tasks remain forbidden even if quota validation accepts.
- Mutation of shared subgroup minimum/topology pointers cannot change the frozen
  contract; mutation of successful results' immutable policy is rejected.
- Claim-only reservation moves count as disruption and relocation. Active resource,
  raw status/node, claim and reservation rollback changes are detected.
- Restoring a GPU-memory victim using actual NodeInfo.RemoveTask/AddTask onto a
  different-capacity GPU changes accepted quota. The reconstructed affected task
  matches the final allocation while its original full job remains frozen.

Positive legacy toy victims now explicitly declare Preemptible, rather than using
an unrestricted test queue to bypass the real initial eligibility requirement.
No production preemptibility behavior changed.

## Rollback projection

The baseline leaves some Pending task scratch caches after Discard. The adapter
normalizes accepted resource/GPU caches for Pending tasks and group/NUMA proposals
only for Pending tasks without a node. It preserves raw node/status, requests,
claims and virtual state; active and reservation allocations remain strict.
Sparse zero entries in shared-GPU accounting maps equal absent entries. Source
justification and bounded regression coverage are recorded in [comparison.md](comparison.md).

The final run logged 400 raw Pending-scratch changes across baseline and candidate
executions (222 in catalogs). These are diagnostic observations, not 400 separate
fixtures or tolerated active allocation leaks. This is effective scheduling-state
rollback equality, not byte-for-byte restoration of every cache field.

## Independent reviews

Two reviewers received independent tasks without this conversation's context.
They derived requirements from repository decisions/source, reviewed the adapter,
and ran the targeted checks identified in their reports:

- [Reclaim coverage and reconstruction review](reclaim-expansion-review.md).
- [Adversarial reconstruction review](reconstruction-adversarial-review.md).

Review findings led to real retained-validator negatives, independent eligibility
and core checks, actual resize feasibility, private hierarchy/pointer isolation,
full claim/device/NUMA capture, immutable policy capture, and final destination
accepted-resource overlay. Both reports resolve blocking findings within their
stated scope. Their independently run checks are distinguished from the author's
full-suite results; the latter are recorded above.

Final effects do not prove the internal atomic batch operation trace, physical fit
at each intermediate step or every specialized allocator's ledger. Retained
simulation and specialized tests still supply those obligations. Eventual-capacity
sanity checks node idle-plus-releasing vectors; they do not independently sum all
task demands. This expansion removes the ScenarioInfo truthfulness assumption,
not the retained policy/simulation dependencies or the model-to-Go refinement gap.

## Repository validation

`make validate` passed on 2026-12-06 after Docker was started. The complete
rerun finished with exit code 0, including manifest/license/mock generation,
formatting, vet, Docker lint with the Makefile-pinned golangci-lint v2.11.3,
and the final `git diff --exit-code`. Docker lint reported **0 issues** and no
tracked generated output changed. Final log:
`/private/tmp/kai-reclaim-expansion-validate-docker-final.log`.

The earlier attempt was blocked by an unavailable Docker daemon; its local
v2.11.4 lint fallback also passed. A first Docker retry exceeded the command's
four-minute limit while its lint container continued and eventually exited 0;
the subsequent full rerun above completed successfully with a longer limit.
`git diff --check` also passed.

## TLA+ and performance checks

No TLA+ model or TLC runner changed in this expansion. The prior
[35-case positive/negative/witness results](tlc-validation.md) remain historical
model-check evidence and were not rerun for these adapter changes. No new runtime
or allocation performance claim is made; the agreed performance review remains
separate from validity and disruption scoring.
