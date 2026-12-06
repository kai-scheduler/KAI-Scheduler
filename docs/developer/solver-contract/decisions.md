<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Accepted rewrite decisions (2026-12-06)

These user-approved decisions supersede the open choices in specification v0.1.
Baseline remains upstream main 80fdef6373cedf3cec052b2942b8da82bce576db;
contract groundwork is commit dfc9e4e7. No solver rewrite is authorized in this task.

1. Scope: a later rewrite may replace JobSolver orchestration, probes, fallback,
   budget handling and NodeLocalGreedy/MultiNodeGang candidate generation. Retain
   placement simulation, feasibility checks, policy validators and Statement
   allocation/eviction/reservation/commit/rollback machinery.
2. Results: ordinary admission and deferred resize have distinct success criteria.
   Admission places the full selected batch, satisfies the original gang tree,
   and increases active-used tasks. Resize establishes room for growth on the
   task's existing node and must not require new task-count progress. Every
   unsuccessful return has NO live statement. Returned successful statements
   transfer ownership; callers must commit or discard them.
3. Search is bounded and heuristic. Every returned solution must be valid;
   failure never proves infeasibility. For current successful test scenarios,
   the replacement must also find a solution and be equally good or better.
4. Compare VALID, policy-accepted results lexicographically:
   (a) fewer distinct disrupted victim jobs;
   (b) fewer distinct pods requiring actual eviction;
   (c) fewer distinct relocated victim tasks;
   (d) disrupted jobs' frozen victim ranks, sorted DESCENDING, with the
       lexicographically smaller sequence better. Example [1,8] loses to [3,5].
   Lower indexes are preferred victims; protect higher indexes first. Tied
   solutions may differ in placements/victim pods; no new deterministic tie break.
5. Disrupted jobs include jobs whose existing reservations move even if no
   running pod terminates. Score FINAL EFFECTS after cancellation, never attempted
   candidates or repeated probes. A running pod evicted and restored elsewhere
   counts as eviction and relocation; moving only a reservation counts as
   relocation but not actual pod eviction. Same-node changes to GPU/device or
   NUMA placement count as relocation. Fully undone evictions preserving original
   placement do not count. Each task/job counted at most once per counter.
6. Frozen reference: derive a job-level victim ordering from the common pre-search
   state using retained policy. A job's first appearance sets its rank; multiple
   elastic batches share it. Identify jobs by UID. Compare solvers on equivalent
   copies of the same starting state; exploration cannot modify reference ranks.
7. Layered checking: independently check results, ownership, batch integrity,
   scores and explicit modeled accounting/rollback. Retain specialized simulation
   and policy tests for fractional GPU/MIG/DRA/NUMA, topology/affinity/volumes,
   hierarchical fairness etc. The model declares retained-component assumptions;
   it does NOT prove their implementations.
8. Recovery: preserve existing external commit/recovery behavior, permit partial
   external commit, promise no atomicity. Require clean speculative rollback WHEN
   undo succeeds. Undo failures are exceptional recovery failures, not ordinary
   clean unsuccessful returns. Test rejection/simulation/commit failure paths.
9. Performance: separate repeated comparisons of runtime and allocated bytes on
   identical workloads/configuration/budgets; provisional >10% median regression
   is a review trigger, not automatic acceptance/rejection or a trade for lost
   coverage/quality. Preserve cooperative budgets including minimum job allowance;
   no hard wall-clock guarantee. Allocation counts are also recorded.
10. Progress: check eventual scheduling only for specified scenarios under explicit
    recurrence/release/external-success assumptions. No general starvation freedom.
11. Initial TLA+ scope: admission, resize, candidate generation/fallback, abstract
    budget exhaustion, hierarchical admission, atomic victim batches, eviction,
    restoration/reservation relocation, node/device/NUMA identities, validator
    rejection, successful rollback, ownership, and agreed quality comparison.
    Use separate bounded configurations for gangs, elasticity, relocation chains,
    protected victims and failures. External partial commit is a separate stage.

## Implementation obligations for this task

Encode an actual TLA+ module and executable TLC configurations, run positive checks
and mutation-negative checks which must violate their named invariants, extend
Go comparison support with tests and actual scheduler-result capture, and obtain
independent reviews. Document exact bounds, commands, counts, assumptions, gaps,
and any baseline discrepancy. Do not claim all tests are comparison-instrumented
unless a real adapter actually covers them. Do not claim heuristic optimality or
Go refinement from TLC success. Preserve all production solver behavior.
