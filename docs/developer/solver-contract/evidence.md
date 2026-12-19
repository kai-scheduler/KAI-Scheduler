<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Requirement evidence matrix

Baseline extraction evidence is supplemented by [accepted decisions](decisions.md),
[TLA+ validation](tlc-validation.md), and [comparison capture coverage](comparison.md).

Baseline `80fdef6373cedf3cec052b2942b8da82bce576db`. Paths are repository relative.
Symbols below are searchable source anchors. Integration tests use fake sessions
and mock cache operations; e2e source assertions were inspected, not executed on a
cluster. Passing a fixture is evidence for the scoped rule, not a universal proof.

| Contract | Source and concrete evidence | Validation / remaining gap |
|---|---|---|
| H-ADMIT, H-GANG | `pkg/scheduler/actions/reclaim/reclaim_sub_group_test.go:TestHandleReclaimSubGroups`, partial-admission case: pending-job-0 and -2 Pipelined, -1 and -3 Pending; `api/podgroup_info/allocation_info_test.go:Test_GetTasksToAllocate_SimulatedPendingAdmissionRespectsMinAvailable`, `Test_GetTasksToAllocate_SimulatedAdmissionSkipsUnreadyChild` | Existing batch tests + normalized explicit required-task certificate. Full automatic Batch extraction is not an independent oracle. |
| H-GANG recursive | `pkg/scheduler/api/podgroup_info/subgroup_info/subgroupset_test.go:TestSubGroupSet_IsGangSatisfied`; `subgroupset.go:IsGangSatisfied`; `podset.go:IsGangSatisfied`; `test/e2e/suites/reclaim/reclaim_min_subgroup_specs.go` | Recursive semantics remain existing tests only; checker groups are flat. Core identity/readiness need a richer witness. |
| I-PROBE | `pkg/scheduler/actions/common/solvers/job_solver.go:getPartialJobRepresentative`, `tryProbeAndDiscard`; `job_solver_test.go:TestSearchMaxSolvableKSkipsFullProbe`; `job_solver_result_test.go:TestSolveWithResultRunsCompletePartialSearchForOneGeneratorBeforeNext` | Existing probe and portfolio tests; no proof of monotone heuristic feasibility. |
| H-FIT fractional | `pkg/scheduler/actions/integration_tests/reclaim/reclaimFractional_test.go:TestReclaimFractionalIntegrationTest`, `TestReclaimCanUseFullyEvictedFractionalGpuForDifferentComputeMode` | Existing integration tests. Two time-slice halves must be evicted for one SM-sharing half: scalar fractions alone cannot certify feasibility. |
| H-FIT GPU memory/MIG | `pkg/scheduler/actions/reclaim/reclaimGpuMemory_test.go:TestHandleReclaimGpuMemory`; `reclaimMIG_test.go:TestMIGReclaim`; `pkg/scheduler/actions/integration_tests/reclaim/reclaimMIG_test.go:TestMIGReclaim` | Preserve actual GPU memory/profile identities and accepted accounting. Reduced checker does not model these. |
| H-FIT DRA | `pkg/scheduler/actions/reclaim/reclaim_dra_releasing_test.go:TestReclaimDRAWithDevicesOfReleasingVictims`; `pkg/scheduler/actions/integration_tests/reclaim/reclaim_gpu_dra_test.go:TestReclaimGpuDRAIntegrationTest`; `reclaim_dra_overflow_test.go:TestDRAOverflowDoesNotBlockReclaimInSameQueue` | Existing integration fixtures; claims/device sharing and overflow rejection remain plugin tests. |
| H-FIT NUMA | `pkg/scheduler/actions/reclaim/reclaim_numa_test.go:TestHandleReclaimNuma`; `pkg/scheduler/actions/common/numa_allocation_test.go:TestNumaSolveFailurePreservesPlacement` | Node-wide spare resources do not certify per-zone fit. |
| H-FIT topology | `pkg/scheduler/actions/allocate/allocate_multi_topology_test.go:TestHandleTopologyAllocation_LostSubgroupStaysInRootRequiredTopologyDomain`; e2e `test/e2e/suites/allocate/topology/topology_test.go` required-node replacement case; integration allocation topology required/preferred cases | Preserve existing placement context and required constraints; preferred topology can fall back. Checker explicit allowed nodes are only an input abstraction. |
| H-RELEASE | `test/e2e/suites/reclaim/reclaim_releasing_{affinity,host_port,dra}_test.go`: each requires only one PodGroup eviction while old victims terminate; `pkg/scheduler/actions/reclaim/reclaim_pod_anti_affinity_test.go:TestReclaimWithRequiredAntiAffinityAgainstVictims` | Cross-cycle release behavior inspected in e2e source; must run on cluster for rewrite. |
| H-IDENTITY | `pkg/scheduler/actions/common/solvers/contractcheck/checker_test.go:TestCheckRejectsMutations` (new acceptance artifact); production task UID and node-name maps throughout solver/Statement | Duplicate/unknown identity, duplicate placement/victim and unrelated placement mutations rejected. Full operation fidelity remains a richer-adapter obligation. |
| H-ROLLBACK, H-DISCARD | `pkg/scheduler/actions/integration_tests/reclaim/reclaim_topology_test.go:TestUnschedulableDistributedReclaimTopology` checks attempted search, Pending reclaimer, zero Releasing and Pipelined across jobs; `pkg/scheduler/framework/statement.go:Rollback`, `Discard` | Existing integration test plus live adapter task-state snapshot assertions; Check itself does not verify rollback. Device/plugin ledgers need dedicated snapshots. |
| H-VALIDATE | `pkg/scheduler/actions/common/solvers/by_pod_solver.go:handleScenarioSolution`, discard on rejection and node-set rollback; solver tests | Must check statement lifecycle, not just returned boolean. |
| G-BOOL | `pkg/scheduler/actions/common/solvers/job_solver.go:SolveWithResult`, post-scenario original gang/progress computation; `reclaim/reclaim.go:reclaimForPendingTasks`, `solveDeferredResize` | Reachability of false + nonnil statement needs explicit reproducer/adversarial callback; source branch exists. No claim of observed production leak. |
| H-COMMIT-BOUNDARY | `pkg/scheduler/framework/statement.go:Commit` sequential operations, eviction errors logged, allocation error can return early; `reclaim/reclaim.go` logs commit error | Add failure injection before claiming external atomicity or complete error reporting. |
| P-CROSS-QUEUE, P-ORDER | `pkg/scheduler/actions/reclaim/reclaim.go:getReclaimVictimCandidates`; `reclaim_victim_queue_test.go:TestOrderedVictimsQueueCachesFilteredCandidatesPerReclaimer`, `TestOrderedVictimsQueueRechecksDynamicJobState`; `pkg/scheduler/actions/utils/job_order_by_queue.go` | Explicit eligibility input in checker; ordering remains live policy tests. |
| P-FAIR | `pkg/scheduler/plugins/proportion/reclaimable/reclaimable.go`, `filter_victims.go`, `strategies/strategies.go` and their tests; `pkg/scheduler/actions/reclaim/reclaimDepartments_test.go:TestHandleDepartmentsReclaim`; integration cross-hierarchy root-leaf test | Requires ancestor accounting, CPU/memory/GPU and per-batch strategy; reduced checker cannot certify fairness. |
| P-FAIR e2e | `test/e2e/suites/reclaim/reclaim_specs.go:DescribeReclaimSpecs`, under-quota/over-quota/fair-share matrix and priority/weight cases; `hierarchy_level_fairness_specs.go` changes fairness type and checks reclaim | Retain configured policy across cycles. No unconditional global fairness theorem. |
| P-BATCH | `pkg/scheduler/api/podgroup_info/eviction_info_test.go:TestGetTasksToEvict_Table`, `TestGetTasksToEvict_HierarchicalTree`; `pkg/scheduler/plugins/nodelocalgreedy/generator_test.go:TestNodeLocalGreedyKeepsWholeVictimJobs`, `TestMultiNodeGangPreservesWholeGangVictims` | Checker supports explicit atomic victim sets, but those sets must be independently derived. |
| P-CORE | `pkg/scheduler/api/podgroup_info/eviction_info_test.go:TestGetTasksToEvict_SemiPreemptible`, `TestGetTasksToEvict_Stale`, `TestGetTasksToEvict_NeverEvictsCore` | A minimum remaining count alone does not verify protected task identity. |
| P-RUNTIME | `pkg/scheduler/plugins/minruntime/minruntime.go:reclaimFilterFn`, `reclaimScenarioValidatorFn`, `validVictimForMinAvailable`; e2e `reclaim_elastic_test.go` min-runtime case and `reclaim_test.go` simple priority with min runtime | Candidate filtering intentionally permits elastic victims, then validates affected PodSet minima. |
| P-RESTORE | `pkg/scheduler/actions/common/action.go:TryToVirtuallyAllocatePreemptorAndGetVictims`; `solvers/by_pod_solver.go:tryScenarioWithEvictedVictims`, `handleScenarioSolution`; `plugins/proportion/proportion.go:getVictimResources` | Distinguish Releasing from restored Pipelined tasks; consolidation changes validator accounting. |
| H-ACTION, P-RESIZE | `pkg/scheduler/actions/reclaim/reclaim_deferred_resize_test.go:TestReclaimForDeferredResize`, `TestReclaimForDeferredResizeIgnoresPendingDemandInVictimFilter`; `reclaim_deferred_resize_wiring_test.go`; `common/deferredresize/deferred_resize.go` | Resize stand-ins are a separate success mode: do not apply ordinary strict task-count progress to the real job. |
| P-BUDGET, P-REASON | `pkg/scheduler/actions/common/solvers/search_budget_test.go`, `job_solver_result_test.go`; `pkg/scheduler/actions/reclaim/reclaim_budget_test.go:TestAttemptToReclaimLetsSolverApplyMinJobBudgetAfterActionBudgetExpires` | Fake-clock boundaries and real action test. Job floor and non-preemptible callbacks prevent a hard action wall-clock SLA. |
| I-SEARCH | `pkg/scheduler/actions/common/solvers/job_solver_test.go:TestGeneratorsForJobUsesJobShapeForDefaultPortfolio`; `job_solver_result_test.go:TestSolveWithResultUsesJobGeneratorOrderAcrossProbesAndFallback`; `reclaim_benchmark_test.go:TestReclaimSkipsDuplicateScenariosBeforeSimulation` | Preserve tests initially. Propose changing internal search tests explicitly when the rewritten architecture differs. |
| G-LOCALITY | `pkg/scheduler/actions/reclaim/reclaim_anchor_victim_test.go:TestReclaimAnchorVictim`, control; sub-scenario emitter selects entire batches across nodes | Both anchor tests pass live despite a stale failure comment. No general minimum-victim or victim-on-destination-node theorem. |
| G-PERF | action reclaim unschedulable/missing-PVC benchmarks; integration reclaim large-job/full-cycle benchmarks | Workloads and metrics, not specified thresholds. See validation.md and independent performance review. |

## Coverage inventory

All baseline exported Test/Benchmark entry points under the following roots are listed in
[test-inventory.tsv](test-inventory.tsv). The inventory is a navigation artifact;
it does not claim every table case has been semantically audited or every e2e
assertion has been executed. The requirement matrix and independent reviews are
the semantic evidence.

- `pkg/scheduler/actions/common/solvers`
- `pkg/scheduler/actions/reclaim`
- `pkg/scheduler/actions/integration_tests`
- `pkg/scheduler/plugins/nodelocalgreedy`, `multinodegang`, `proportion/reclaimable`, `minruntime`
- `pkg/scheduler/api/podgroup_info`
- `test/e2e/suites/reclaim`, `allocate`, `numa`

The inventory also includes named Ginkgo `It` assertions in those e2e roots.
