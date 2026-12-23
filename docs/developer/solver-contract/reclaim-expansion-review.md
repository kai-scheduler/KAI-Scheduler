<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Independent reclaim expansion review

Review baseline: `8e24ae7f`. This reviewer independently read the accepted
decisions, specification, comparison documentation and retained reclaim source
before reading the new helper. No production solver changes are authorized.

## Independently derived acceptance requirements

1. Obtain the pending job, selected batch, queues, subgroup minima, core membership,
   preemptibility, resource requests and victim eligibility from the real common
   pre-attempt state. Neither callback `ScenarioInfo` getter is a trusted source.
2. Reconstruct victim identities from final scheduling effects, including remaining
   Releasing tasks, moved reservations and running-to-Pipelined transitions.
   Restored victims must remain present for policy when consolidation is disabled;
   when enabled the retained policy decides its own exclusion. Do not replace a
   full original job with a clone whose subgroup/core minima have been relaxed.
3. Preserve pre-attempt reclaimer resource demand. `proportion.buildReclaimerInfo`
   calls the cached `GetTasksToAllocateInitResourceVector`; computing this from an
   already admitted job can turn nonzero demand into zero. Frozen policy state
   must include its vector map and admission semantics.
4. Queue policy baseline precedes speculative allocation/eviction.
   `proportion.OnJobSolutionStartFn` clones queues into `jobSimulationQueues`.
   Calling it after search would double-apply or erase scenario effects.
5. Read final task placement from actual session state, distinguishing allocated,
   binding, bound and running pods from Pipelined reservations. Same-node device
   or NUMA changes count as relocation; a running pod needs an eviction effect.
6. Policy acceptance must describe the exact final effects and returned statement.
   Earlier accepted partial probes cannot certify later effects. The final design
   independently reconstructs policy inputs and does not require callback evidence.
   Reconstructed final policy rejection overrides any callback success.
7. Resize is a separate contract. Its real running task must stay in place, and
   the stand-in's growth request must come from the real resize source. Ordinary
   admission progress cannot silently normalize a fabricated resize result.
8. Broaden comparison through existing fixture catalogs and actual returned
   statements. Preserve action/predicate expectations; action postcommit state
   alone cannot verify speculative ownership or rollback. Report fixtures, real
   attempts, successful attempts, exceptions and uninstrumented catalogs exactly.

Source evidence: `proportion.go` lines 144-148 (queue snapshot), 163-182
(scenario resource accounting), 186-211 and 267-281 (core/elastic and restored
victims), 385-397 (reclaimer demand); `scenario/base_scenario.go` lines 145-166
(original job plus chosen task identities), 207-219 (callback getters);
`by_pod_solver.go` lines 132-155 (callback before returning statement).

## Reconstruction review and independent check

The stable reconstruction helper removes the former callback trust boundary.
`BeginJob` freezes original session jobs and the trusted caller's admission or
resize selection before search. `Scenario` derives victim task identities from
changes to actual session status, node, device, NUMA and claim/storage identity;
it uses original full victim jobs and overlays affected tasks with their actual
final allocation, including accepted resource/GPU requirements, received type,
virtual status, device, NUMA and claim placement. Original immutable requests and
full-job policy metadata remain frozen. An earlier implementation retained original
accepted task vectors; the final implementation corrects that historical limitation.
`TestReconstructUsesDestinationAcceptedResourcesForRestoredVictim` moves a
GPU-memory task between real nodes with different GPU memory capacities, exercises
retained node accounting, and verifies reconstruction uses the changed destination
quota while the full original job remains unchanged. No callback argument or
callback acceptance is consumed.
Pre-attempt pending demand is recomputed on detached selected tasks, avoiding the
post-admission zero-demand cache problem. Original subgroup trees and minimum-runtime
timestamps survive cloning. The runner initializes policy queues before search.

An initial negative test used unconditional true/false callbacks and did not prove
the requested boundary. This review requested a real policy negative. The added
`TestReconstructRejectsActualIllegalEffectsDespiteAcceptedDescriptors` now calls
the same retained `ReclaimScenarioValidatorFn` twice: fabricated supplied scenarios
are accepted while actual eviction from an in-quota victim queue is rejected by
reconstruction. It exercises omitted victims, fabricated victims, wrong preemptor
and resize descriptors. The test changes status directly to isolate policy inputs;
it does not itself demonstrate a returned statement's full lifecycle. Existing
live adapters separately exercise actual solver statements and discard.

Independent command, run after these changes:

```sh
go test ./pkg/scheduler/test_utils/solver_comparison -count=1
```

Result: PASS (`ok`, 2.585s package runtime); repeated after final capture changes
and added capture regressions, PASS (`ok`, 4.338s package runtime). An earlier one-second invocation was
terminated before producing output; the completed command above supersedes it.

## Scope and remaining review obligations

The expanded adapters select real existing fixture catalogs and preserve ordinary
action tests. Integration comparisons rebuild a specified initial boundary after
preparatory actions; they do not automatically instrument every later round of the
original multi-round integration scenario. A skipped fixture is still counted as
visited and cannot be called a compared successful solve. Original gang satisfaction and real same-node deferred-resize room
are checked after solve; the draft's candidate-claimed `GrowthReady` was corrected
after review. Final policy validation uses the independently rebuilt scenario.

An early review identified that scenario quota validation alone does not establish
initial victim eligibility or protected core membership. The final `BeginJob` now
freezes eligible victim jobs by draining the retained pre-attempt reclaim queue,
including resize-node restrictions, and freezes protected semi-preemptible core
task identities. `ValidateFinal` independently rejects changed tasks that were not
originally allocated, whose job was not initially eligible, or whose task identity
was protected. `TestReconstructChecksInitialVictimEligibility` covers non-preemptible
jobs, protected semi-preemptible core tasks and minimum-runtime protection; each
case demonstrates quota-only acceptance followed by independent eligibility
rejection. These historical findings are resolved in the final implementation.

Atomic victim batch selection, fit at each operation, and every specialized
device/NUMA/claim/storage ledger remain retained simulation/batch dependencies. The eventual-capacity check examines actual
session idle-plus-releasing vectors; it is not an independent summation of all
task demands. After review the score capture was expanded from GPU group IDs and NUMA zone
indices to full fractional-group, claim, NUMA zone and memory-group placement
identities. Same-node changes in those identities now enter relocation scoring.
Running relocation counts a pod requiring eviction, but final placement alone
does not prove the statement contains the corresponding ordered eviction operation.
Resource and placement projections, however broad, are not a proof
of conformance to the entire specification. In particular, claim identity is used
for reconstructing policy victims but is not a new score tie-break criterion.

The final projection explicitly normalizes accepted-resource scratch for tasks
still Pending; fractional-group and NUMA scratch require an empty node as well. Raw
scratch differences are recorded separately, not hidden as byte-for-byte equality.
Actual node/status, requested resources, virtual status and claim differences remain
failures. Retained reservation and running-task resource/placement differences are
not normalized. `NodeInfo.addTask` calls `setAcceptedResources` before accounting;
that method recomputes accepted resources from original requests on active use.
This supports the accepted-resource scratch boundary, without proving every plugin
ignores every stale Pending field. Specialized tests remain necessary.

## Stable adapter review

Reviewed the expanded existing action/integration catalog adapters and their
calls added to specialized fixtures. Existing expected-outcome assertions remain
in place. Integration adapters use a specified initial boundary after allocate
and consolidation; they do not claim every multi-round action attempt. A separate
GPU-DRA adapter enables its real feature gate. Immutable policy metadata includes
queue, priority, preemptibility and original recursive subgroup/podset hierarchy.

The adapter author's full-run log `/private/tmp/reclaim-final-expanded.log` shows
the actions/reclaim package PASS (55.327s), with catalog totals of 97 fixtures,
82 admission attempts, 12 resize attempts, 71 successful comparisons, 23 unknown
comparisons and 14 fixtures skipped at the selected boundary. The 140 scratch
changes are runner observations, so baseline and candidate can each contribute;
they are not 140 distinct failing fixtures. These are reviewed log results, not a
second independent execution of the full package by this reviewer.

The selected integration catalog command in
`/private/tmp/integration-final-catalog.log` also passes (22.575s). Its 52 external
fixtures plus three GPU-DRA fixtures total 55 fixtures, 50 admission attempts,
46 successful comparisons, four unknown comparisons, 14 skipped fixtures and
82 runner scratch observations. This is evidence for that selected catalog
command, not an independently rerun entire integration package. Bespoke adapters
added within existing tests are additional and are not included in these catalog
totals. Across these catalogs: 152 fixtures, 144 compared attempts, 117 successful
and 27 unknown comparisons; 28 fixture-boundary skips.

A final independent targeted `git diff --check` passed. An independent helper rerun
at an intermediate revision was blocked before compilation by sandbox denial of
an existing `~/Library/Caches/go-build` entry. Earlier independent helper runs
passed as recorded above. This historical local execution limitation is superseded
for final-suite evidence by the root agent's completed run below; it remains distinct
from independent execution by this reviewer.

## Final root test evidence

Reviewed `/private/tmp/kai-reclaim-comparison-final.jsonl`: all eight final packages
passed with no package failures: idle-GPU filters, node-affinity filters, scenario,
contractcheck, solvers, solver-comparison helpers, actions/reclaim and integration
reclaim. The final helper package passed in 4.885s; the complete actions/reclaim
package passed in 58.277s and the complete integration reclaim package in 103.203s.
This final full-package evidence supersedes the earlier selected integration
catalog run for suite status. Catalog counts above retain their narrower meaning;
the final full-suite run does not turn skipped boundaries into compared attempts.

No blocking defect remains in the reviewed ScenarioInfo trust removal or actual
catalog adapters. Approval is bounded by the explicitly retained dependencies and
normalization above. It does not cover every round, every suite or every contract
invariant, and it is not approval of a production solver rewrite.
