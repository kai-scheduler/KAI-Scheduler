<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Independent adversarial review

Baseline: upstream `main` at `80fdef6373cedf3cec052b2942b8da82bce576db`.
This review starts from tests and observable assertions, then attempts to falsify the proposed contract. Test source inspection does not imply an e2e cluster run.

## Counterexamples the specification must survive

| Tempting promise | Evidence and precise boundary |
|---|---|
| Success allocates every pending pod | `TestHandleReclaimSubGroups`, case `Reclaim resources for job with sub groups - partial allocation of the pending job` in `pkg/scheduler/actions/reclaim/reclaim_sub_group_test.go`: both subgroup minima are one; `pending-job-0` and `pending-job-2` become Pipelined, while `pending-job-1` and `pending-job-3` remain Pending. A successful admission may satisfy the hierarchy without admitting all pending elasticity. The `JobSolver.Solve` docstring's stronger wording is not reliable evidence. |
| Victims are always whole jobs | `DescribeReclaimElasticSpecs`, `It("Reclaim tasks from elastic jobs")` in `test/e2e/suites/reclaim/reclaim_elastic_specs.go`: two initially two-pod groups each retain one pod after a two-GPU reclaimer schedules. The following `It("Reclaim entire elastic job")` expects zero pods remaining under different demand. Both partial and complete removal are supported. |
| Scalar freed GPUs determine feasibility or minimal disruption | `TestReclaimCanUseFullyEvictedFractionalGpuForDifferentComputeMode` in `pkg/scheduler/actions/integration_tests/reclaim/reclaimFractional_test.go`: two 0.5-GPU time-slicing tasks must become Releasing to pipeline one 0.5-GPU SM-sharing task. The replacement receives a new GPU group and the requested compute-sharing mode. Freed fraction totals alone omit device compatibility and reservation identity. |
| Enough total resources imply topology feasibility | `TestAllocateTopologyIntegrationTest`, case `Topology constraint - job cannot fit in single domain, stays pending`, expects Pending with a required-rack diagnostic. Case `Preferred topology only - still allocates when preferred level cannot be satisfied` admits despite unmet preference. Required constraints and preferences cannot share a hard-feasibility rule. |
| A subtree can choose a new domain without existing placement context | `TestHandleTopologyAllocation_LostSubgroupStaysInRootRequiredTopologyDomain` in `pkg/scheduler/actions/allocate/allocate_multi_topology_test.go`, and e2e topology `It("required node - replacement of a subgroup member stays on the node of the running members")`, preserve the domain determined by surviving members. |
| A failed attempt may leave useful partial reclaim reservations | `TestUnschedulableDistributedReclaimTopology` in `pkg/scheduler/actions/integration_tests/reclaim/reclaim_topology_test.go` asserts an attempt occurred, all distributed tasks remain Pending, and every job has zero Releasing and zero Pipelined tasks. This establishes speculative scheduling rollback, not immutability of metrics, fit diagnostics, or every external side effect. |
| The action duration is a hard wall-clock deadline | `TestAttemptToReclaimLetsSolverApplyMinJobBudgetAfterActionBudgetExpires` waits until an action budget expires, then requires a solver-start callback. Its min-job duration is 50ms; it returns `no_generator`, false, nil statement, and empty victims. A job floor can overrun remaining action duration; cooperative checks also cannot preempt arbitrary callbacks. |
| Exhausting the configured search proves infeasibility | `TestDefaultGeneratorPortfolioPreservesTopologyReclaimCoverage` checks registered NodeLocalGreedy and MultiNodeGang generators and actual MultiNodeGang emission; defaults are 30s and 2m generator budgets. Coverage of that bounded portfolio is not exhaustive enumeration of all legal placements and victim sets. `no_generator` is an especially direct non-proof. |
| A historical regression comment proves a present defect | `TestReclaimAnchorVictim` says it currently fails because a protected queue anchors all scenarios. Both it and `TestReclaimAnchorVictim_ControlNoProtectedQueue` pass in the reviewed checkout. Preserve the protected-job Running expectation and successful reclaimer Pipelined expectation; do not describe the stale comment as a reproduced current bug. |

Global optimality, minimum victim count, and unconditional eventual admission do not follow from any of these tests. The full hierarchy, policy, plugin predicates, search order, budgets, and future cluster changes matter. A placement's required domain does not by itself restrict every collateral whole-gang victim to that domain; any locality guarantee needs its own explicit scope and proof.

## Performance evidence and limits

Observed locally on darwin/arm64, Apple M3 Pro, one iteration:

```text
go test ./pkg/scheduler/actions/reclaim -run '^$' \
  -bench '^BenchmarkReclaimUnschedulableDistributedJob_10Node$' \
  -benchtime=1x -benchmem -count=1

119776333 ns/op  0 duplicate/op  16.00 simulated/op
14418728 B/op  163851 allocs/op
```

This is a smoke measurement, not a stable baseline or latency target. The timed loop constructs a session and mock controller and executes reclaim; it does not isolate solver time. Its unsuccessful ten-node proportional-policy case does not represent large successful distributed jobs, topology, anti-affinity, or missing PVCs.

Preserve distinct workloads when assessing a future implementation:

- `BenchmarkReclaimUnschedulableDistributedJob_{10,50,100,200,500,1000}Node`, `BenchmarkReclaimUnschedulableDistributedJob_AntiAffinity100Node`, and `BenchmarkReclaimUnschedulableDistributedJob_Topology100Node` in action reclaim exercise unsuccessful search; they report simulated and duplicate scenarios per operation.
- `BenchmarkReclaimWithMissingPVCJobs` covers non-resource volume-binding failures. `TestMissingPVCReclaimTopologyHasVolumeBindingFailure` asserts the missing-resource diagnostic rather than merely observing no progress.
- `BenchmarkReclaimLargeJobs_{10,50,100,200,500,1000}Node` in integration reclaim covers successful large jobs and offers budget overrides. Budget changes can change coverage as well as runtime.
- `BenchmarkReclaimManySingleGPUJobsFullCycle_*` measures allocate, consolidation, reclaim, preempt, and stale-gang eviction together. The 500-node heap variant excludes forced GC measurement time and reports fit-error task counts plus live heap after allocation and the full cycle. Its `full_cycles/op` metric is not reclaim-only throughput.

Executed targeted action tests: `TestReclaimAnchorVictim`, `TestReclaimAnchorVictim_ControlNoProtectedQueue`, and `TestAttemptToReclaimLetsSolverApplyMinJobBudgetAfterActionBudgetExpires` passed together (`go test`, `-count=1`). E2e assertions above were inspected, not executed.

## Draft and checker review

Reviewed `specification.md` and `contractcheck/checker.go` plus its tests after the draft became available. No remaining critical correctness claim was falsified within the inspected scope. The conclusions below distinguish an observed contract defect from missing executable coverage.

### Findings and reconciliation

1. **P2, resolved: identity wording.** The first draft required node UIDs, while the existing implementation uses `PodInfo.NodeName`, `ssn.ClusterInfo.Nodes` keyed by name, and name-keyed feasible-node maps. Tasks really do use Kubernetes Pod UIDs (`NewTaskInfo`). The final H-IDENTITY now correctly requires known task UIDs and node names in the coherent snapshot.
2. **Coverage gap, not a checker soundness defect within its declared model:** `TestContractCheckLiveReclaimCertificate` now projects a real `byPodSolver` result for a single-node, one-GPU pending task and one victim. It checks the accepted result, a mutation omitting its required victim, validator-rejected task state, and task state after discard. This is a useful fixture-specific bridge. It is not a general adapter for arbitrary production results: there is no operation log, status-transition model, or hierarchical policy evaluator. The checker alone cannot establish H-ROLLBACK, H-DISCARD, release-order feasibility, queue policy, restoration moves, or device allocation. The live adapter checks task node/status/virtual fields, not all resource ledgers. A rewrite can pass these tests while producing invalid proposals outside that fixture; keep the boundary explicit in checker documentation and rewrite gates.
3. **Evidence limitation:** the observed benchmark is a single smoke iteration on one machine. Performance thresholds remain proposed acceptance decisions, not measured universal limits. Counts, memory and runtime need repeated comparisons using the same workloads, configuration and measurement boundary.

### Attempts to falsify the formal predicates

- Checked the recursive gang equations against `subgroup_info.PodSet.IsGangSatisfied`, `SubGroupSet.IsGangSatisfied`, and `pod_status.IsActiveUsedStatus`. The explicit inclusion of Releasing and StuckInReleasing is correct; the separate ActiveAllocated set prevents confusing admission phase with gang satisfaction.
- Traced the final batch through `GetTasksToAllocate` with `SimulatedTaskAllocation`, `getPartialJobRepresentative`, `probeAtK`, and `AllocateJob`. Final selected-batch placement is compatible with the subgroup counterexample above because that batch includes only the remaining minima; it does not include all four Pending tasks. Relaxed prefix probes are discarded. Batch completion and original-root gang satisfaction remain separate checks.
- Checked node projections in `ByNodeScenario.VictimsTasksFromNodes`: it retrieves complete stored victim representatives for matching jobs rather than selecting only tasks physically on the requested node. Thus P-BATCH's atomicity concerns selected victim batches, and does not require all final Releasing tasks to occupy a reclaimer destination. Reallocation can change which selected victims remain Releasing.
- Traced ordinary unsuccessful scenarios through `byPodSolver.solve`, validator rejection in `handleScenarioSolution`, and probe discard in `tryProbeAndDiscard`. The scheduling-state projection and explicit successful-undo assumptions are necessary: metrics, diagnostics and fit caches can change, and `Statement.Evict` can mutate job status before a later operation fails. Failure injection and recovery remain a separate gap; do not strengthen these statements to unconditional all-state rollback or atomic external commit.
- Verified the G-BOOL caveat directly in `JobSolver.SolveWithResult`: after a solved scenario, it returns the live statement alongside the boolean derived from original-job gang satisfaction/progress. Therefore the draft correctly avoids `!solved => statement == nil` and scopes no-statement rollback separately.
- Reviewed capacity arithmetic in the independent checker: nonnegative validated demand is compared with remaining capacity before subtraction, avoiding additive `int64` overflow. Its exhaustive test enumerates 1,296 certificates in the stated two-node, scalar-resource, two-pending/two-resident universe; this does not enumerate scheduler search outcomes or all problem classes. Flat gang preservation and explicit caller-supplied evictability are coherent within that model.

### Review validation

The checker package passed independently with `GOCACHE=/private/tmp/kai-contract-review-go-cache go test ./pkg/scheduler/actions/common/solvers/contractcheck -count=1`. The first attempt using the default shared Go cache was blocked by filesystem permission on an existing cache entry; the writable temporary-cache retry succeeded. No production files or tests were modified during this review.

The added live adapter also passed independently: `go test ./pkg/scheduler/actions/common/solvers -run '^TestContractCheckLiveReclaimCertificate$' -count=1` (0.644s package time). The evidence matrix's source symbols for GPU memory, MIG, DRA, NUMA, victim core identity, whole-gang projection and termination-sensitive e2e assertions were verified. An earlier matrix draft anticipated recursive gang certificates that the checker does not model; that mismatch was reported and corrected, along with the distinction between checker assertions and adapter rollback observations.

### Final revision check

Reviewed the final `RequiredTasks` and `AtomicVictimBatches` additions. Successful placement must belong to the validated required set, duplicates are rejected, and equal set cardinality then establishes exact selected-batch coverage. Atomic batches validate resident foreign-group identities and reject a nonempty proper selected subset, including cross-node/cross-group units; explicit task protection still wins. No unsound acceptance was identified within this declared flat, scalar, no-restoration subset. Inputs remain trusted projections: the checker does not independently derive the required batch or legal victim units. The new cross-node atomic test includes a useful negative control: removing atomicity from the input allows a partial eviction that scalar capacity and individual group minima alone accept.

Rechecked the new proportion equations against `FitsReclaimStrategy`, `FitsMaintainFairShare`, `ReclaimerFitsDeservedQuota`, `ReclaimeeExceedsDeservedQuota`, `Reclaimable.reclaimResourcesFromReclaimees`, `reclaimingQueuesRemainWithinBoundaries`, and `isFairShareSaturationLowerPerResource`. The strategy alternatives, pre-subtraction checks, affected sibling saturation inequality (including `>=` boundary), zero/unlimited fair-share cases, and non-preemptible ancestor checks agree with the source under the stated symbolic quantity semantics. The formal `Accept` predicate correctly includes trace-sensitive fit, accounting conservation, exact batch, policy acceptance and statement ownership beyond final scalar fit.

Final targeted run passed for both checker and solver packages, covering `TestCheck*`, overflow, exhaustive small certificates, cross-node atomic batches and `TestContractCheckLiveReclaimCertificate` (3.029s and 0.742s package times). No unresolved soundness finding remains in the reviewed subset. The documented richer-policy, restoration, complete-ledger rollback and external recovery gaps remain real acceptance obligations, not properties proved by this small checker.
