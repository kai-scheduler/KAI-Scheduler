<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Independent reconstruction adversarial review

Reviewed the working changes against base `8e24ae7f`, focusing on
`pkg/scheduler/test_utils/solver_comparison/{reconstruct,runner,capture}.go`,
their tests, and the existing reclaim fixture adapters. No production solver
changes or commits were made by this reviewer.

## Retained-validator boundary

`TestReconstructRejectsActualIllegalEffectsDespiteAcceptedDescriptors` meets the
specific negative-test requirement: the **same real** session
`ReclaimScenarioValidatorFn` accepts the supplied forged descriptor and rejects
the independently reconstructed actual effects. Its in-quota victim case covers
omitted victims, fabricated victims, wrong preemptor and resize descriptors. The
earlier unconditional-true/unconditional-false test is useful plumbing coverage
but cannot establish that policy boundary by itself.

The reconstructed preemptor is derived from the trusted caller and original
session job. Admission selection uses simulated admission mode before freezing
the selected subset; the ready-child regression checks the distinction from
partial-mode selection. The preattempt clone avoids post-placement zero-demand
caches, and every Scenario call creates another job clone with fresh allocation
caches. Victims are found from observed effects, independently of supplied final
victim names. Original job/request descriptors and final restored status are kept separately.
A later semantic check below found that accepted resource values must also come
from the final observed task to preserve retained reclaim accounting.

## Concrete findings

1. **Claim-only reservation moves were invisible to capture and scoring.** An
   independent external probe changed an active Pipelined reservation's
   `ExtendedResourceClaim.UID` from `original-claim` to `different-claim`.
   Reconstruction found one affected victim, but the original Capture snapshots
   were byte-for-byte equal. That lost both rollback evidence and relocation /
   disruption scoring. This was reported during implementation. The updated
   Capture includes full claim identity in its placement projection and task
   details; the original equality assertion subsequently failed, confirming that
   specific hole has closed. Claim identity is part of placement identity rather
   than an extra quality tie break.
2. **Initial eligibility differs from final scenario validation.** In particular,
   minruntime's reclaim scenario validator skips nonelastic jobs and relies on
   the initial victim filter to protect them. Merely rebuilding a truthful
   ScenarioInfo cannot replace that filter. This was reported; the updated
   reconstruction freezes an eligible victim UID set from the preattempt retained
   queue and protects the original semi-preemptible core task identities. These
   checks must happen before final policy acceptance, using the original state.
3. **Frozen subgroup metadata originally aliased live jobs.** An independent
   external probe assigned an explicit `minSubGroup` pointer, called BeginJob,
   mutated the live pointer through `GetMinSubGroup`, and observed the changed
   value through the supposedly frozen preemptor returned by Scenario.
   `SubGroupSet.Clone` reuses that pointer and topology constraint pointers;
   `PodSet.Clone` reuses its topology constraint pointer too. This was reported and corrected by detaching subgroup minimum and topology
   metadata at the reconstruction clone boundary. An independent post-fix probe
   confirmed the frozen minimum stays 1 after the live pointer changes to 0.
   The finding concerns descriptor independence, not an observed production
   solver mutation.

External review probes were kept outside the checkout at
`/private/tmp/kai-reconstruction-review-probe`; they are diagnostic reproducers,
not delivered regression tests.

## Atomicity and specialized constraints

Final effects do not independently reconstruct the sequence of initially selected
victim batches. A partial final disruption can follow a valid full batch with
restored mates, so requiring every originally selected task to remain evicted
would reject legitimate outcomes. Atomic batch selection remains a retained
simulation/batch-machinery obligation unless a trusted operation trace is added.
The existing action tests and their original expectations remain necessary.

The adapter checks original pending-job gang satisfaction, exact selected batch
integrity through the comparison oracle, real resize feasibility on the original
node, actual returned statement ownership, final retained policy, and projected
discard equality. Eventual capacity uses actual idle-plus-releasing vectors; it
is not an independent recomputation of device, claim, storage or NUMA accounting.
Full claim/NUMA placement identity improves score and rollback observation but
does not prove the retained specialized fit implementations correct. The current
self-comparisons establish adapter coverage, not replacement quality or search
completeness. Existing fixture attempts at a boundary are not equivalent to every
attempt made by a full multi-action run.

## Independent commands

Executed with `GOCACHE=/private/tmp/kai-contract-go-cache`:

```sh
go test ./pkg/scheduler/test_utils/solver_comparison -count=1
go test ./pkg/scheduler/actions/reclaim ./pkg/scheduler/actions/integration_tests/reclaim ./pkg/scheduler/actions/common/solvers -run TestContract -count=1
```

Both completed successfully. Reported package runtimes were 2.822s for the
helper and 41.487s / 22.334s / 4.959s for action reclaim, integration reclaim and
live solver comparison respectively. The broad run began before the final
eligibility/clone corrections; final targeted revalidation is recorded below
when available. A one-second initial helper invocation timed out without output
and is superseded by the completed helper command.

Independent post-fix reproducers passed (`go test -run TestReview -v -count=1`,
1.257s): claim-only reservation movement now changes the captured snapshot, and
frozen subgroup minimum metadata survives live pointer mutation. The first
helper rerun during eligibility implementation exposed positive fixtures whose
victims had no explicit preemptible setting; those transient failures were
reported to the implementation author rather than interpreted as solver
regressions. The final independent revalidation below supersedes those transient failures.

## Final independent revalidation

The stable helper explicitly makes positive-fixture victims preemptible. The
forged-descriptor negative now also obtains the reconstructed Scenario directly
and asserts rejection by the exact same retained validator that accepted the
forgery. Its result therefore cannot be explained solely by the earlier
eligibility gate. `TestReconstructChecksInitialVictimEligibility` separately
shows real nonelastic minimum-runtime protection, non-preemptible protection,
and semi-preemptible core protection: final scenario validation alone accepts
those effects, while the reconstruction eligibility gate rejects them.

The clone boundary now recursively detaches subgroup minimum pointers and
subgroup/podset topology metadata. Capture records full claim, fractional-device
and NUMA placement identities plus immutable job queue, priority, preemptibility
and hierarchy policy. Pending allocation scratch normalization is explicit and
its changes are recorded separately; that is a bounded semantic projection,
not a claim of byte-for-byte rollback of every mutable field.

Repeated final checks, all with the warm cache specified above, passed:

```sh
go test ./pkg/scheduler/test_utils/solver_comparison ./pkg/scheduler/actions/common/solvers -run 'TestReconstruct|TestContract' -count=1
go test ./pkg/scheduler/test_utils/solver_comparison ./pkg/scheduler/actions/common/solvers/contractcheck -count=1
```

The targeted helper/live-solver package runtimes were 3.112s / 3.644s. The full
helper and scalar comparison packages passed in 5.051s / 0.349s. The independent
external claim-movement and subgroup-alias probes also passed again (1.017s).

No remaining concrete bypass was found in the reviewed reconstruction boundary.
Atomic victim batch selection and specialized operation/ledger correctness remain
the explicit retained-component limitations described above. The catalog and
repository-wide final test totals belong to the main implementation validation;
this review does not substitute the earlier broad run for those final checks.

The requested final stable-state re-review repeated helper/live-solver tests
(4.956s / 4.200s), the full helper and comparison packages (4.951s / 0.251s),
and both independent external adversarial probes (0.906s), all successfully.
The filtered comparison-package invocation contained no matching test names;
the subsequent unfiltered comparison-package run above provides its validation.
No new reconstruction finding emerged from the final source check.

Inspected the parent's completed `/private/tmp/reclaim-final-expanded.log`, which
records successful full action reclaim (55.327s) and integration reclaim
(102.142s) package runs. Its comparison totals are 97 action fixtures, 94 attempts
(82 admission / 12 resize; 71 solved / 23 unknown), plus 55 integration fixtures
(52 general and 3 GPU-DRA), 50 attempts (46 solved / 4 unknown). These are inspected
parent-run evidence, separate from this reviewer's independent commands. Skipped
fixture counts are reported by the adapters and do not imply every fixture
produced a solver attempt; other explicit fixture hooks also remain separate.

## Follow-up: restored accepted resources must be final

A focused follow-up found a further semantic mismatch in the reviewed version:
`Scenario` built victim task descriptors from the frozen original task and copied
only current status and node. Production `BaseScenario.GetVictims`
(`scenario/base_scenario.go`, lines 211-219) replaces those task descriptors with
the current session tasks. `proportion.getResources` (`proportion.go`, lines
267-281) sums those tasks' current `AcceptedResourceVector` unless restored active
tasks are ignored by consolidating reclaim.

`NodeInfo.setAcceptedResources` (`node_info.go`, lines 820-847) recomputes accepted
GPU requirements and vectors during AddTask. In particular, a GPU-memory task
restored onto a node with different GPU-memory capacity has a different accepted
fraction. The reconstruction's original accepted vector therefore can disagree
with the retained final scenario when consolidating reclaim is disabled. This
is a preservation bug in the comparison helper, not a request to change policy
or charge every victim by original resources.

Required correction: preserve original job identity, original immutable request
metadata and preattempt preemptor demand, while overlaying detached **final**
accepted resource/GPU values and final placement/device/claim/status fields on
each affected victim task. Keep the full victim.Job descriptor original for
core/minimum-runtime classification. A regression should relocate a GPU-memory
victim using actual AddTask onto a different-capacity node, and compare the
reconstructed task's accepted fraction/vector with the observed final task.
This finding superseded the earlier statement that no further mismatch remained.
It is now resolved and independently verified as described below.

The final overlay correction copies current accepted resource/GPU values,
received resource type, virtual status, NUMA placement, fractional-device groups
and claim allocations into a detached task descriptor while retaining the frozen
original full job. The new regression
`TestReconstructUsesDestinationAcceptedResourcesForRestoredVictim` uses actual
NodeInfo.RemoveTask/AddTask to restore a 50-memory-unit victim from a 100-unit
GPU node to a 200-unit GPU node. It proves the accepted quota changes, the rebuilt
victim task matches the destination's accepted vector/GPU value, and the full
original job's accepted vector remains frozen.

Independently reran the destination-resource regression, original quota/demand
regression and all four same-validator forged-descriptor cases with the requested
warm cache. All passed (helper package 1.313s). Source review confirms the overlay
now matches BaseScenario's final-task semantics for the fields consumed by the
retained proportion validator. This follow-up finding is resolved.
