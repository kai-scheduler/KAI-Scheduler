# Opt-In Combined Reclaim and Preemption

*Status: Proposed*

Related issues: [#3159](https://github.com/kai-scheduler/KAI-Scheduler/issues/3159)

## Motivation

KAI executes `reclaim` and `preempt` as separate scheduler actions, each searching only its own victim set: `reclaim` considers over-quota victims in other queues, while `preempt` considers lower-priority victims in the same leaf queue. Keeping these actions separate keeps their victim queues short and avoids combinatorial search on the default scheduling path.

However, a pending job that requires resources freed by **both** mechanisms in the same scheduling decision stays stuck Pending even when its queue is entitled to the capacity and eligible victims exist in both classes. Two topologies illustrate why both single-mechanism actions fail:

Assume queue `A` has 4 GPUs of deserved quota and submits a higher-priority 4-GPU pod. `A-low` is a preemptible 2-GPU job in queue `A`; `B` is a preemptible job in queue `B` (0 deserved GPUs); queue priorities are equal.

| Scenario | Node 0 (4 GPUs) | Node 1 (4 GPUs) | Why single actions fail |
|---|---|---|---|
| **Same node** (#3159 reproducer) | `A-low` (2 GPUs), `B` (2 GPUs) | — | Both victims must be evicted to fit 4 GPUs on node 0. `reclaim` cannot evict `A-low`; `preempt` cannot evict `B`. |
| **Separate nodes** (placement vs. quota) | `B` (4 GPUs) | `A-low` (2 GPUs), protected in-quota job (2 GPUs) | `B` frees placement on node 0, while `A-low` frees quota under queue `A`'s 4-GPU limit (or `deserved` / `fairShare` when the limit is unlimited). |

The second scenario also exposes a subtlety in the existing scenario generators: evicting `A-low` frees only 2 GPUs on node 1, which cannot host the 4-GPU target. Both [NodeLocalGreedy][local] and [MultiNodeGang][multi] prune node 1 from placement scenarios regardless of victim pop order (whether `A-low` or `B` pops first). Simply merging both victim lists into one generator input is therefore not enough — the placement candidate `{B}` must survive long enough for `A-low` to be appended to cover queue `A`'s quota deficit (bringing projected usage from `2 + 4 = 6` down to `2 - 2 + 4 = 4`).

As noted in [#3159](https://github.com/kai-scheduler/KAI-Scheduler/issues/3159#issuecomment-8167912040), combining victim classes increases search space and could hurt cycle latency at scale. This design therefore introduces an **opt-in trailing action** (`composed`), disabled by default and guarded by its own search budget, so existing actions remain untouched and operators can benchmark and toggle it independently before considering any broader change.

## Goals / Non-Goals

**Goals**
- Schedule pending jobs that require both intra-queue preemption and cross-queue reclaim in one decision, covering both same-node and separate-node (placement + quota) cases.
- Leave the default action list, existing `reclaim` / `preempt` implementations, and their victim queues completely unchanged.
- Enforce the exact same authorization, queue-hierarchy accounting, minimum-runtime, and elastic-core invariants as standalone `reclaim` and `preempt`.
- Bound search cost with an independent cooperative budget and expose clear metrics/benchmarks to evaluate scale impact.

**Non-Goals**
- Introducing a general move-policy plugin API across all actions (keep validation logic local to `composed` in this phase).
- Granting independent relocation/consolidation authority or changing `reclaim` consolidation safeguards ([#2882](https://github.com/kai-scheduler/KAI-Scheduler/issues/2882)).
- Changing outer-cycle action ordering or introducing entitlement-tiered scheduling ([#2875](https://github.com/kai-scheduler/KAI-Scheduler/issues/2875)).

## Configuration

`composed` is disabled by default. With default `SchedulingShard` action priorities (`allocate` = 500, `consolidation` = 400, `reclaim` = 300, `preempt` = 200, `stalegangeviction` = 100), configuring `composed` at priority `150` places it after `preempt` and before `stalegangeviction`:

```yaml
spec:
  actions:
    composed:
      enabled: true
      priority: 150
  scenarioSearchBudgets:
    maxActionSearchDuration:
      composed: 50ms # illustrative
```

### Ordering and validation

- Both `reclaim` and `preempt` must be enabled and ordered before `composed`. Action-list loading rejects invalid configurations so operators retain independent control over each disruption policy and `composed` never commits a purely single-mechanism plan.
- Because a pending job may have been skipped by an earlier action or reached after that action's budget expired, `composed` still validates current job eligibility independently rather than assuming earlier actions ran exhaustively.
- Registering `composed` in the existing budget machinery adds `constants.ActionComposed` in `github.com/kai-scheduler/api/constants` and wires it into [operator budget validation][operator] and [scheduler budget lookup][budget]. No CRD schema change is required.

## Detailed Design

### Candidate selection and victim lists

For each scheduling cycle where `composed` is enabled:

1. **Eligible pending jobs:** Reuse existing readiness, preemption delay, queue depth, `MinimalJobRepresentatives` deduplication, and victim-independent placement failure filtering.
2. **Short-circuit missing classes:** Skip searching for a target job if either eligible same-leaf lower-priority victims or eligible cross-queue reclaim candidates are absent.
3. **Victim eligibility:**
   - **Same-queue preemption victims** reuse existing preemption eligibility, including [elastic surplus tasks above a protected core][elastic]. Sibling queues under a shared parent are never eligible for preemption; they remain strictly subject to reclaim policy.
   - **Cross-queue reclaim candidates** allow candidates that could become reclaimable once same-queue preemption lowers the target queue's usage; final post-simulation validation determines whether each disruption is actually authorized.

### Placement generation and quota-deficit top-up

1. **Placement candidates:** Feed both eligible victim classes into the existing scenario generator portfolio so same-node mixed scenarios (e.g. `{A-low, B}` on node 0) are emitted directly.
2. **Reusable quota-victim list:** Build a separate ordered list of eligible lower-priority victims in the target's leaf queue — including victims on nodes that cannot host the target — once per target job, and reuse it across placement candidates.
3. **Deficit top-up:** For each placement candidate, compute projected usage through the queue hierarchy (adding the target job and subtracting the candidate's victims), then check whether the target queue exceeds its `MaxAllowed` limit, non-preemptible quota, or the ceiling required by the applicable [reclaim strategy][strategies] (for example, priority-based reclaim from an in-quota sibling strictly requires the reclaimer to fit within `deserved` quota even if its `fairShare` is higher). If a deficit remains:
   - Walk the target leaf queue's preemption victim batches (`GetTasksToEvict`) in standard preemption order.
   - Skip any batch that does not reduce an unmet resource deficit (for example, a CPU-only job when only GPUs are short), and count each task at most once if it is already in the placement candidate.
   - Append batches until all deficits are covered, then stop immediately to avoid over-evicting.
   - If the remaining batches still cannot cover the deficit, reject the candidate immediately without running placement simulation.

   *Example (separate-node case):* placement candidate `{B}` frees 4 GPUs on node 0, leaving queue `A` projected at `2 + 4 = 6` GPUs against its 4-GPU ceiling (a 2-GPU deficit). Deficit top-up appends `A-low` (`-2` GPUs) from node 1, lowering queue `A` to `4 <= 4` and stopping before simulating `{B, A-low}`.

### Partial gang probes and stale victims

Multi-pod gangs use [`searchMaxSolvableK`][probe] to probe partial task subsets (`k < n`) and pass placement hints forward. A partial probe may succeed using only a single victim class; `composed` preserves those hints and discards the probe's statement just as existing solvers do.

Before fingerprinting and deduplicating a candidate scenario, include both the appended quota-deficit victims and any [tasks left stale][stale] by eviction, and recheck eligibility for the expanded set. Enforce the mixed-mechanism requirement only on full-gang candidates: skip any full-gang candidate that still contains only one victim class after expansion.

### Simulation and quota-victim re-pipelining

Each expanded candidate is simulated with the existing placement flow, accepting the first valid full plan (discarding the `Statement` on any rejection so only a complete, validated plan reaches commit). As with existing budgeted actions, the search is approximate and may miss valid plans when a budget expires.

One interaction with existing simulation code requires explicit handling: [`TryToVirtuallyAllocatePreemptor`][repipeline] attempts to re-pipeline evicted victims by calling [`AllocateJob`][alloc], which invokes [`IsJobOverQueueCapacity`][capacity]. For preemptible victims, that capacity check enforces `MaxAllowed` (in addition to non-preemptible quota for non-preemptible workloads) but does not enforce the entitlement ceiling required by the selected reclaim strategy. When the target queue has an unlimited limit (the default in KAI and the setup in #3159), an evicted same-queue victim such as `A-low` would immediately be unevicted back onto node 1 (or re-pipelined onto any spare node with 2 idle GPUs), undoing the entitlement release the plan depended on.

To avoid rejecting valid plans, `composed` enforces the applicable post-move entitlement ceiling when attempting to re-pipeline same-queue victims. Applying this ceiling to all same-queue victims — rather than only victims added during deficit top-up — also covers dual-purpose victims (such as `A-low` in the same-node case) that were selected for placement while simultaneously releasing required entitlement. Both a same-queue preemption and a cross-queue reclaim must survive simulation for a plan to commit.

### Post-simulation validation

Before committing a simulated `Statement`, validate two properties separately across every affected task and queue:

1. **Disruption authorization:** Verify same-leaf priority rules, cross-queue reclaim eligibility, minimum runtime, and elastic subgroup protections. For any victim that was re-pipelined during simulation, require the full set of disruptions to remain legal even if that victim had stayed evicted. `composed` grants no independent permission to relocate a workload.
2. **Actual released capacity:** Account for what the simulated state actually freed, starting from the pre-simulation snapshot:
   - An undone eviction releases nothing and does not count as a disruption — defined strictly by [`Statement.Unevict`][unevict] running. Same-node GPU-index or NUMA placement changes remain `Pipelined` (not unevicted) and still count as disruptions.
   - A re-pipelined victim still consumes resources at its destination; apply only its net resource delta (zero freed if its charge is unchanged).
   - Propagate each departing and arriving task's delta once up `ParentQueue` ancestors, including shared parents, and recheck queue limits, non-preemptible quota, fair share, and sibling saturation on the resulting usage.

## Search Budget and Observability

`composed` uses the existing cooperative `ActionSearchBudget` mechanism under its own `maxActionSearchDuration` key:

- **Timed scope:** Candidate collection, victim list construction, and quota-deficit scans are included inside the budgeted work. Check the cooperative deadline before starting each pending job, during long victim scans, and before launching simulation.
- **Overshoot visibility:** Because an in-flight operation (or `minJobSearchDuration`) can finish past the deadline, emit metrics tracking deadline overshoot and distinguishing budget exhaustion from an exhausted candidate list.
- **Worst-case scan cost:** Even when zero simulations run, scanning running workloads per pending job can be non-trivial on large clusters with many unschedulable jobs; benchmarking that path explicitly is a prerequisite to wider adoption.

## Testing and Benchmarking

### Acceptance tests

| Test case | Expected result |
|---|---|
| Same-node and separate-node examples, both victim pop orders, both generators | Target fits; only `A-low` and `B` are disrupted. |
| Unlimited queue limit with free capacity on node 1 or a spare node | Same-queue victim `A-low` (whether dual-purpose placement+entitlement or deficit top-up) stays evicted rather than being unevicted/re-pipelined back over the entitlement ceiling. |
| Two-pod gang whose `k=1` partial probe needs only one victim class | Partial probe succeeds and passes hints; only the full mixed-mechanism plan commits. |
| Missing victim class, protected elastic core, or insufficient quota | No unauthorized disruption; no simulation runs when the deficit is provably uncoverable. |
| Re-pipelined quota victim with unchanged charge; same-node GPU/NUMA restart | Re-pipelined victim frees no quota (reject plans relying on that credit); non-unevicted same-node restarts still count as disruptions. |
| Shared parent queue and priority-based in-quota reclaim | Each delta applies once up `ParentQueue`; siblings stay reclaim-only; deserved-quota check is enforced. |
| Default config, disabled `reclaim` or `preempt`, expired budget | Default behavior is unchanged; invalid opt-ins fail validation; expired budgets start no further simulations. |

### Scale benchmarks

Extend the [full-cycle benchmark][bench] explicitly (its action list is hardcoded) to compare identical workloads with `composed` disabled vs. enabled. Include adversarial workloads with many distinct unschedulable jobs where both victim classes exist so `MinimalJobRepresentatives` skipping cannot mask search cost. Measure:

- Scheduling cycle p50 and p99 latency
- Candidate-collection / quota-scan duration vs. simulation count
- Extra jobs scheduled and victims disrupted
- Budget deadline overshoot frequency and magnitude

## Open Questions

1. What cluster sizes and additional cycle latency overhead would maintainers consider acceptable for an opt-in trial?
2. Does `composed` fit KAI's action naming conventions, and should `constants.ActionComposed` land in `github.com/kai-scheduler/api` ahead of the scheduler and operator PR?

[local]: https://github.com/kai-scheduler/KAI-Scheduler/blob/84be4b59c384d2d6d845e7b8891df6c6510d02d0/pkg/scheduler/plugins/nodelocalgreedy/generator.go#L114-L119
[multi]: https://github.com/kai-scheduler/KAI-Scheduler/blob/84be4b59c384d2d6d845e7b8891df6c6510d02d0/pkg/scheduler/actions/common/solvers/sub_scenario_emitter.go#L210-L225
[elastic]: https://github.com/kai-scheduler/KAI-Scheduler/blob/84be4b59c384d2d6d845e7b8891df6c6510d02d0/pkg/scheduler/api/podgroup_info/eviction_info.go#L17-L53
[strategies]: https://github.com/kai-scheduler/KAI-Scheduler/blob/84be4b59c384d2d6d845e7b8891df6c6510d02d0/pkg/scheduler/plugins/proportion/reclaimable/strategies/strategies.go#L70-L121
[probe]: https://github.com/kai-scheduler/KAI-Scheduler/blob/84be4b59c384d2d6d845e7b8891df6c6510d02d0/pkg/scheduler/actions/common/solvers/job_solver.go#L184-L198
[stale]: https://github.com/kai-scheduler/KAI-Scheduler/blob/84be4b59c384d2d6d845e7b8891df6c6510d02d0/pkg/scheduler/actions/common/solvers/job_solver.go#L353-L366
[repipeline]: https://github.com/kai-scheduler/KAI-Scheduler/blob/84be4b59c384d2d6d845e7b8891df6c6510d02d0/pkg/scheduler/actions/common/action.go#L76-L116
[alloc]: https://github.com/kai-scheduler/KAI-Scheduler/blob/84be4b59c384d2d6d845e7b8891df6c6510d02d0/pkg/scheduler/actions/common/allocate.go#L35-L44
[capacity]: https://github.com/kai-scheduler/KAI-Scheduler/blob/84be4b59c384d2d6d845e7b8891df6c6510d02d0/pkg/scheduler/plugins/proportion/capacity_policy/capacity_policy.go#L27-L35
[unevict]: https://github.com/kai-scheduler/KAI-Scheduler/blob/84be4b59c384d2d6d845e7b8891df6c6510d02d0/pkg/scheduler/framework/statement.go#L209-L236
[operator]: https://github.com/kai-scheduler/KAI-Scheduler/blob/84be4b59c384d2d6d845e7b8891df6c6510d02d0/pkg/operator/operands/scheduler/resources_for_shard.go#L200-L239
[budget]: https://github.com/kai-scheduler/KAI-Scheduler/blob/84be4b59c384d2d6d845e7b8891df6c6510d02d0/pkg/scheduler/actions/common/solvers/search_budget.go#L385-L395
[bench]: https://github.com/kai-scheduler/KAI-Scheduler/blob/84be4b59c384d2d6d845e7b8891df6c6510d02d0/pkg/scheduler/actions/benchmark_test.go#L141-L166
