<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Accepted rewrite decisions (2026-12-06)

These user-approved decisions supersede the open choices in specification v0.1.
Baseline remains upstream main 80fdef6373cedf3cec052b2942b8da82bce576db;
contract groundwork is commit dfc9e4e7. The direct-first quality decisions below
supersede the original global disruption-first score.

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
4. Compare VALID, policy-accepted final results lexicographically:
   (a) descending unique direct victim BATCH ranks, smaller sequence better;
   (b) fewer distinct secondary disrupted victim jobs;
   (c) fewer distinct secondary actual pod evictions;
   (d) fewer distinct secondary relocated tasks or reservations;
   (e) descending secondary JOB ranks, smaller sequence better.
   Direct order strictly wins even when it causes more downstream disruption.
   Direct {1,2} beats {0,3}. Proper-prefix sequences prefer the shorter sequence.
   Tied solutions need no additional deterministic placement tie break.
5. Direct means an actually affected task originally on a selected root task's
   FINAL reservation node (the existing node for resize). Every other affected
   task is secondary, including off-root gang companions and disconnected effects.
   Node association is deliberate; it does not prove resource-level causality.
   Recursive explanations retain shared children/multiple parents. Direct membership
   wins over a longer path. Count each secondary job/task once, including secondary
   tasks of a job that also has direct tasks. Running-pod moves count eviction and
   relocation; reservation-only moves count relocation without pod eviction.
   Same-node GPU/device/claim/NUMA changes count as relocation. Fully undone effects
   do not count. Evaluate final state, never speculative attempt history.
6. Freeze the retained pre-search eviction BATCH stream, using GetTasksToEvict and
   residual CloneWithTasks/PushJob. Multiple elastic/core batches of one JobUID have
   distinct ranks; preserve atomic membership. Retain queue hierarchy and plugin
   chain precedence, with no global elastic override. Secondary job ranks use the
   JobUID's first occurrence in that stream. Neither solver may mutate this reference.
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
Go refinement from TLC success. Preserve retained policy and statement behavior when evaluating the authorized
solver rewrite.
