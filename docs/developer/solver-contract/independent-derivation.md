<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Independent derivation of solver and reclaim behavior

Evidence baseline: commit `80fdef6373cedf3cec052b2942b8da82bce576db`, verified with `git rev-parse HEAD`. This note was derived from implementation and existing tests without reading a new specification draft. Paths below are repository relative. “Invariant” means a property the implementation deliberately preserves under successful statement operations; “policy” means a configurable scheduling decision; “incidental” means search mechanics or ordering that should not become an external guarantee merely because the implementation currently uses it.

## Scope of a solve

**Invariant:** `JobSolver.SolveWithResult` in `pkg/scheduler/actions/common/solvers/job_solver.go` starts from `GetTasksToAllocate(..., SimulatedTaskAllocation)`. Its target is the **next allocation batch**, not every pod whose status is Pending. A new gang can require many pods in that batch; an already satisfied elastic PodSet usually contributes one. A satisfied parent can add an entire unsatisfied child gang. Therefore “all pending tasks or nothing” in the `Solve` comment must be interpreted relative to this selected batch. It is false if interpreted as all Pending pods in the original job.

**Invariant:** internal successful prefix probes are discarded. Only a successful final probe at the full selected-batch size returns a live statement. A smaller successful prefix supplies victim hints; it is not committed as a partial admission. `searchMaxSolvableK` probes values below `n`; `solvePendingJobWithGenerator` separately probes `n` if a positive prefix was found. A one-task job goes straight to its full probe.

**Incidental:** prefixes use exponential growth followed by binary search. This assumes enough monotonicity to make the search useful, but does not establish mathematical completeness. In particular, if the one-task probe fails, the generator's full batch is not tried. Topology, affinity, validator policy and greedy placement can make search success depend on more than scalar resource demand.

**Invariant:** a successful final scenario must make the original job gang satisfied and increase its active-used task count for the returned `solved` boolean to be true. Read the actual return expression: the method still returns `solution.statement` and a `SearchResult` whose reason is `solved` when its final `jobSolved` check is false. Thus the strongest general signature contract is not `solved == (statement != nil)`. Normal reclaim expects admission-consistent input that makes those agree; an exhaustive test of the discrepancy is absent.

Evidence: `job_solver_test.go`: `TestSearchMaxSolvableKSkipsFullProbe`, `TestSearchMaxSolvableKSkipsSingleTaskFullProbe`; `job_solver_result_test.go`: `TestSolveWithResultRunsCompletePartialSearchForOneGeneratorBeforeNext`, `TestSearchMaxSolvableKStopsAfterTerminalPartialProbe`.

## Subgroup semantics

**Invariant:** the hierarchy has PodSet leaves with `minAvailable` and SubGroupSet internal nodes with `minSubGroup`. An internal minimum counts **direct children**, each recursively satisfying its own minimum. A nil `minSubGroup` requires every direct child; it is not a job-wide sum of leaf pod minima. See `pkg/scheduler/api/podgroup_info/subgroup_info/subgroupset.go`: `GetMinMembersToSatisfy`, `GetNumActiveAllocatedDirectSubGroups`, `IsReadyForScheduling`, `IsGangSatisfied`.

**Invariant:** readiness, minimum allocation, and gang satisfaction are distinct predicates. PodSet readiness counts alive nongated pods; minimum allocation counts active-allocated statuses; gang satisfaction counts active-used statuses. `Pipelined` belongs to both active groups. `Releasing` and `StuckInReleasing` count as active used but not active allocated. Consequently a gang can remain `IsGangSatisfied()` while terminating pods must be replaced to meet active allocation. These distinctions come from `subgroup_info/podset.go` and `pkg/scheduler/api/pod_status/pod_status.go`.

**Invariant:** `allocation_info.go` enforces readiness for Real and Simulated allocation. While an internal minimum is unmet, it gathers the missing number of unsatisfied direct child contributions, skipping already satisfied children; recursive child order comes from `SubGroupOrderFn`. Once the internal minimum is met, it chooses the first child that has an allocation contribution. A PodSet below its own minimum contributes its deficit as a batch; at/above the minimum it grows by one task. Partial and VictimReallocation modes relax gang admission; the latter lets an evicted victim restore available tasks even while below its former minimum.

**Invariant:** `getPartialJobRepresentative` includes original allocated pods plus the selected prefix, caps represented PodSet minima by represented task counts, and recursively caps explicit `minSubGroup` by the number of nonempty direct members. These are internal search representatives. They do not change the original API object's minima or authorize externally visible undersized gang admission. A smaller clone cannot be treated as the original job for proof of full admission.

**Policy:** subgroup order and task order are plugin functions. Picking one prioritized child rather than exploring alternate child subsets is not an optimality guarantee. A hierarchy with root minimum one and two leaf gangs can prefer an unschedulable first gang over a schedulable second one; the solver is not a general subset-selection optimizer.

Evidence: `pkg/scheduler/api/podgroup_info/allocation_info_test.go`: `Test_GetTasksToAllocate`, `Test_GetTasksToAllocate_SkipsUnreadyChildInGangPhase`, `Test_GetTasksToAllocate_VictimReallocationBelowMinAvailable`, `Test_GetTasksToAllocate_PartialModeBelowMinAvailable`, `Test_GetTasksToAllocate_SimulatedPendingAdmissionRespectsMinAvailable`, `Test_GetTasksToAllocate_SimulatedAdmissionSkipsUnreadyChild`, `Test_GetTasksToAllocate_CachesByAdmissionSemantics`, `Test_GetTasksToAllocate_MinSubGroupZero`.

`pkg/scheduler/actions/reclaim/reclaim_sub_group_test.go`, `TestHandleReclaimSubGroups`, covers initial subgroup admission, partial allocation relative to all job pods, inability to satisfy a subgroup gang, partial subgroup eviction and complete eviction. Its test labels saying “partial allocation of the pending job” do not contradict atomicity of the next selected batch.

## Victim eligibility, order and batching

**Invariant for reclaim:** `pkg/scheduler/actions/reclaim/reclaim.go` excludes the reclaimer's own queue, applies every `ReclaimVictimFilter`, then initializes victim queues with `FilterNonPreemptible` and `FilterNonActiveAllocated`. It checks `CanReclaimResources` before attempting the job. These are separate gates, not substitutes for final scenario validation. A candidate may pass filtering yet make an invalid combined solution.

**Policy:** victim order is hierarchical queue order, reversed at queue comparisons, with `VictimOrderFn` within a leaf. It is not a flat global sort by pod priority, age or GPU size. `pkg/scheduler/actions/utils/job_order_by_queue.go` passes already popped victims plus the next candidate to queue comparisons; consuming a victim can change subsequent ordering. Elastic representatives can be pushed back. Fixed ranks observed in one queue snapshot are not immutable ranks for all subsequent search states.

**Invariant:** a queue generator caches discovery once per generator closure and returns fresh mutable queues for independent probes/generators. Queue initialization rechecks dynamic task/preemptibility state each time. Do not conflate candidate discovery caching with reuse of a consumed queue. Evidence: `pkg/scheduler/actions/utils/action.go`: `NewCachedVictimsQueueGenerator`; `reclaim_victim_queue_test.go`: `TestOrderedVictimsQueueCachesFilteredCandidatesPerReclaimer`, `TestOrderedVictimsQueueRechecksDynamicJobState`, `TestOrderedVictimsQueueOnNodeKeepsOnlyJobsOnTheNode`.

**Invariant:** `pkg/scheduler/api/podgroup_info/eviction_info.go`, `GetTasksToEvict`, returns an eviction **batch** and whether more active tasks remain. For ordinary jobs it first seeks recursive elastic surplus, then drops a whole direct member when there are surplus satisfied children, then falls back to the whole remaining subtree. PodSet elastic surplus is peeled one task at a time. The reverse subgroup/task order governs this selection. A gang victim can span nodes; choosing its node does not authorize evicting only the local fraction of that batch.

**Invariant:** semi-preemptible jobs do not take the full-gang fallback. They offer stale noncore members first, then elastic surplus, and filter returned tasks against `GetCoreTasks`. The protected core is hierarchical, not merely each leaf's individual minimum. A job at its protected core can yield zero victims; the accumulator must not endlessly requeue that empty batch.

Evidence: `pkg/scheduler/api/podgroup_info/eviction_info_test.go`: `TestGetTasksToEvict_Table`, `TestGetTasksToEvict_SemiPreemptible`, `TestGetTasksToEvict_HierarchicalTree`, `TestGetTasksToEvict_Stale`, `TestGetTasksToEvict_NeverEvictsCore`; `pkg/scheduler/actions/common/solvers/pod_scenario_builder.go`: `addNextPotentialVictims`.

## Candidate search versus actual victims

**Invariant:** a candidate is simulated before it can be committed. `by_pod_solver.go` first evicts recorded plus potential victims into a statement, adds their nodes to the feasible map, then runs normal allocation machinery: queue capacity, subgroup topology subsets, ordered nodes, predicates, NUMA/GPU placement and statement pipelining. Resource-total filters alone do not prove feasibility.

**Invariant:** the simulation restores/reallocates potential victim jobs as well as the reclaimer, ordered through `common.GetJobsToAllocate` and `TryToVirtuallyAllocatePreemptorAndGetVictims` in `pkg/scheduler/actions/common/action.go`. Unrelated pending jobs present in that queue are explicitly skipped. Victims can keep running by undoing an eviction, remain Releasing, or be Pipelined to another location. “Potential victim” therefore does not imply an eventual API eviction.

**Invariant:** final scenario validation occurs after simulation and observes live original tasks through `BaseScenario.GetVictims()`, not a static list that assumes every offered task is evicted. Validator rejection discards the statement. Framework validation combines registered validators with logical AND; no registered validators means acceptance. Proportion policy interprets current task status and consolidation configuration when quantifying reclaimed resources. See `pkg/scheduler/framework/session_plugins.go`: `ReclaimScenarioValidatorFn`; `pkg/scheduler/plugins/proportion/proportion.go`: `reclaimableFn`, `getVictimResources`.

**Policy:** `AllowConsolidatingReclaim` changes whether re-pipelined victims count as reclaim victims for policy/accounting. `handleScenarioSolution` ultimately reports both Releasing and Pipelined victim tasks. A logged victim list is not an exact list of pods that will simply disappear without replacement reservations.

**Incidental:** the solver currently requires at least one total victim (`byPodSolver.solve` rejects zero). Reclaim is not an idle-allocation pass even if a generator can build a no-victim scenario. The builder test accepting a no-victim scenario is a builder capability, not proof that `JobSolver` can solve it.

**Incidental:** MultiNodeGang (`pkg/scheduler/plugins/multinodegang/generator.go`) uses accumulated candidates and `sub_scenario_emitter.go`. The emitter ranks victim-bearing nodes by ascending estimated capacity, uses first-seen order for equal capacity, starts at the smallest covering prefix, then expands by growing steps. It preserves each batch across nodes, but does not enumerate all node subsets. NodeLocalGreedy (`pkg/scheduler/plugins/nodelocalgreedy/generator.go`) tries nodes of the newest accumulated victim and includes selected jobs' batches across nodes. Its name does not mean all victims or all placements are node local.

**Incidental:** `generatorsForJob` swaps exactly the default two-registration portfolio to try MultiNodeGang first for jobs with more than one total pod, including an elastic job whose next batch is only one pod. Custom portfolios retain their registration order. Each generator completes its partial-prefix/full-batch search before fallback; victim hints reset between generators, while failed scenario fingerprints deduplicate across them. Neither first accepted solution nor these heuristics promise minimum victim count, minimum disrupted work, exhaustive search or deterministic tied placement. Map iteration also appears in task and batch aggregation.

Evidence: `job_solver_test.go`: `TestGeneratorsForJobUsesJobShapeForDefaultPortfolio`; `job_solver_result_test.go`: `TestSolveWithResultUsesJobGeneratorOrderAcrossProbesAndFallback`, `TestSolveWithResultStillSolvesWhenGeneratorRepeatsScenarios`; `scenario_fingerprint_test.go`: `TestSolveWithResultDedupsAcrossGenerators`, `TestFingerprintScenarioIsOrderIndependent`.

## Reservations and resource accounting

**Invariant:** successful simulated placements are reservations (`Pipelined`), not immediate binding. `common/allocate.go` treats all non-Real modes as simulation and routes placement through `Statement.Pipeline`. A reservation has a destination node and consumes future availability. It may belong to the reclaimer or a moved victim. A moved victim also has a source location being freed; diagrams that display only the reclaimer lose part of the solution.

**Invariant:** `pkg/scheduler/api/node_info/node_info.go` tracks a Releasing task as releasing capacity and subtracts a Pipelined task from releasing capacity. The relevant fit view includes idle plus future releasing resources, with specialized GPU/DRA/storage/NUMA handling. A Pipelined task need not prove that the resources are idle now. `StuckInReleasing` is deliberately excluded from reusable releasing status.

**Invariant:** `Statement.Pipeline` in `pkg/scheduler/framework/statement.go` can undo an eviction on the original node when allowed and placement is unchanged. GPU group or NUMA placement changes prevent that shortcut. Thus replanning a victim onto the same hostname can still require eviction/re-pipelining if its actual device/NUMA placement changes. Normal host identity alone is insufficient to infer “unevicted.”

Do not confuse scheduling reservations with GPU-sharing resource reservation pods. Node accounting explicitly treats `IsResourceReservationTask` specially by excluding its GPU vector charge. The two concepts share a word but are different objects and lifecycles.

Evidence: `pkg/scheduler/plugins/numa/reclaim_repipeline_test.go`: `TestReclaimRepipelineDoesNotGoNegative`; `pkg/scheduler/actions/common/allocate_pipeline_test.go`; reclaim DRA releasing tests in `pkg/scheduler/actions/reclaim/reclaim_dra_releasing_test.go` and `pkg/scheduler/actions/integration_tests/reclaim/reclaim_gpu_dra_test.go`; fractional mode transition test `TestReclaimCanUseFullyEvictedFractionalGpuForDifferentComputeMode` in `reclaimFractional_test.go`.

## Failure state and statement ownership

**Invariant:** solved statements are speculative and live. The caller owns exactly one subsequent Commit or Discard. Intermediate successful probes discard their statements; rejected and failed scenario solves discard/rollback their speculative allocation and eviction operations. Victim nodes added solely by a failed/rejected scenario must be removed from the shared feasible map. `by_pod_solver_test.go` directly checks `TestSolveRollsBackFeasibleNodeAdditionsOnValidatorRejection`, with `TestSolveSolvesSameScenarioWithoutValidator` as positive control.

The intended restoration invariant concerns task placement/status and scheduler resource accounting managed through statement operations. It should **not** be expanded to byte-for-byte immutability of every session/job field: `allocateTask` adds task fit errors, `handleFailedTaskAllocation` adds job fit errors, hooks execute, metrics increment, and task-selection caches are populated during simulation. `Statement.Discard` also ignores undo errors. A universal no-side-effects theorem under arbitrary plugin/undo failures is not established by this code.

**Invariant:** a failed full search must not commit useful-looking smaller probes or leave victims Releasing/reservations Pipelined. `pkg/scheduler/actions/integration_tests/reclaim/reclaim_topology_test.go`, `TestUnschedulableDistributedReclaimTopology`, explicitly checks all jobs for zero Releasing and Pipelined tasks after failure and verifies the distributed job remains Pending. `reclaimGang_test.go`, `TestHandleGangReclaim`, includes “If can't allocate all tasks, dont' reclaim”. These are concrete state assertions; neither is a complete fault-injection proof over all plugins/resources.

**Invariant:** Commit is not a distributed atomic transaction. `Statement.Commit` executes cache effects sequentially, logs eviction errors and can continue, and may stop at an allocation error after earlier effects have happened. It clears operations; reclaim logs a commit failure. Therefore successful simulation guarantees neither successful external eviction nor immediate binding, and Commit failure does not imply rollback of already delivered external effects.

`SearchResult` reasons describe **search termination**, not proofs of physical impossibility: solved, deadline exhausted, generators exhausted, no generator, not attempted. No tasks produces a generators-exhausted result with a not-attempted metric override. Nil `SearchResult` methods are safe. Generator time limits can lead to fallback/exhaustion; action/job deadline and not-attempted stop outer reclaim. A configured minimum per-job budget can permit a job attempt even after action time is spent. Time budgets are cooperative checks, not cancellation of arbitrary long plugin callbacks.

Evidence: `job_solver_result_test.go`: `TestSolveWithResultReturnsTerminalResultWhenNoTasksToAllocate`, `TestSolveWithResultReturnsNoGeneratorWhenGeneratorFuncIsNil`, `TestSolveWithResultReportsDeadlineWhenBudgetExhaustsDuringScenarioSearch`; `search_budget_test.go`: `TestBeginJobGuaranteesMinSearchWhenActionBudgetExpired`, `TestBeginJobReturnsNotAttemptedWhenActionBudgetExpired`, `TestGeneratorBudgetMovesToNextGeneratorWhenExpired`; reclaim `TestAttemptToReclaimLetsSolverApplyMinJobBudgetAfterActionBudgetExpires`.

## What integration, e2e and benchmarks actually establish

`pkg/scheduler/actions/integration_tests/reclaim/reclaim_topology_test.go`, `TestDefaultGeneratorPortfolioPreservesTopologyReclaimCoverage`, checks that the default portfolio reaches MultiNodeGang, not that it must solve an unschedulable topology. `reclaim_many_single_gpu_topology_test.go` tests both a complete action cycle and reclaim-specific behavior. `TestReclaimCrossHierarchyRootLeafVictimDoesNotPanic` covers asymmetric queue depth; this is a separate hierarchy from the within-job subgroup hierarchy.

`pkg/scheduler/actions/reclaim/reclaim_anchor_victim_test.go`, `TestReclaimAnchorVictim` and `TestReclaimAnchorVictim_ControlNoProtectedQueue`, supply an important policy counterexample: a protected queue can appear early in queue order while a sibling elsewhere is legally reclaimable. An implementation limited to a protected-prefix anchor can miss the legal subset. **The file's comments saying the test “currently FAILS” are stale on this baseline: both tests passed in the live targeted run.** Do not report a current reproduced bug from those comments. The default portfolio has another generator capable of escaping the prefix.

`test/e2e/suites/reclaim/reclaim_min_subgroup_specs.go`, `DescribeReclaimMinSubGroupSpecs`, starts four one-pod subgroups with root minimum two, admits another queue's CPU job and checks at least two victim pods remain scheduled. This is real cluster intent, but the final “at least two” assertion does not prove an exact number of victims or uninterrupted protection throughout the transition. `reclaim_elastic_specs.go`, `DescribeReclaimElasticSpecs`, covers reclaiming surplus tasks and an entire elastic job. `reclaim_specs.go`, `DescribeReclaimSpecs`, exercises quota/fair-share combinations, priority reclaim and over-quota weight proportion. These establish configured policy scenarios, not universal promises across disabled/replaced plugins. E2e was inspected, not executed here.

`pkg/scheduler/actions/reclaim/reclaim_benchmark_test.go` scales an unschedulable distributed job across 10–1000 nodes, adds anti-affinity/topology failure cases and reports scenarios simulated/duplicates per operation. `TestReclaimSkipsDuplicateScenariosBeforeSimulation` is a correctness companion to that workload. `reclaim_missing_pvc_benchmark_test.go` adds a victim-invariant missing-PVC failure (`TestMissingPVCReclaimTopologyHasVolumeBindingFailure`). These workloads constrain avoidable search work, not completeness or a fixed wall-clock latency bound.

`pkg/scheduler/actions/integration_tests/reclaim/reclaim_benchmark_test.go` benchmarks large jobs and many single-GPU jobs over complete scheduling cycles, including minimum runtime and retained heap/fit-error measurements. Scenario-budget command-line overrides intentionally change the measured search. Throughput or memory results require machine, flags, topology and iteration count; source presence alone supplies no performance number. No benchmarks were run for this documentation derivation.

## Verification and remaining gaps

Ran on the pinned checkout with Go 1.26.10:

```sh
go test ./pkg/scheduler/actions/common/solvers ./pkg/scheduler/api/podgroup_info ./pkg/scheduler/actions/reclaim -run 'Test(SolveRollsBackFeasibleNodeAdditionsOnValidatorRejection|SolveSolvesSameScenarioWithoutValidator|SolveWithResult|SearchMaxSolvableK|GeneratorsForJob|_GetTasksToAllocate|GetTasksToEvict|ReclaimAnchorVictim)' -count=1
```

All three packages passed. A first attempt with a one-second process deadline was terminated before results; the complete retry above passed.

Also ran the complete integration reclaim and both generator packages:

```sh
go test ./pkg/scheduler/actions/integration_tests/reclaim ./pkg/scheduler/plugins/nodelocalgreedy ./pkg/scheduler/plugins/multinodegang -count=1
```

All passed (integration package approximately 46 seconds). `git diff --check` passed. Full repository generation/validation belongs to the parent task coordinating this shared checkout; no production code or generated files were edited for this derivation.

Remaining contract gaps worth explicit tests: original-job final boolean versus nonnil statement divergence; full state snapshots after rejected/failed probes across DRA/GPU/NUMA allocations; rollback-error fault injection; Commit partial external failure; nonmonotone prefix feasibility; tied comparator determinism if it ever becomes required; exact conservation assertions covering both source and destination reservations; exhaustive-versus-heuristic reference comparisons on small clusters. None of these gaps by itself proves a production defect.
