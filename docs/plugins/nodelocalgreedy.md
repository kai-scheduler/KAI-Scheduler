# Node-Local Greedy Scenario Generator Plugin

## Overview

The `sg-nodelocalgreedy` plugin registers the `NodeLocalGreedy` scenario generator. A scenario generator proposes *scenarios* to the `reclaim`, `preempt` and `consolidation` actions: a pending PodGroup plus a set of running pods to evict (victims). The action simulates each scenario and stops at the first one that places the pending PodGroup.

`NodeLocalGreedy` proposes victims from one node at a time. It is meant for the common case where the pending pods fit once one node is freed, and it tries few, small victim sets. Its wider partner is `sg-multinodegang`, which proposes victim sets that span several nodes.

The plugin does not score nodes or order jobs. The `allocate` action does not use scenario generators.

## Enabling the Plugin

The plugin is **enabled by default**, with priority 360 in the operator's default plugin list (see [Scheduler configuration customization](../operator/scheduler-config-customization.md)). It is also in the scheduler's built-in fallback configuration in [`scheduler_conf_util.go`](../../pkg/scheduler/conf_util/scheduler_conf_util.go). The plugin name is `sg-nodelocalgreedy`, as registered in [`factory.go`](../../pkg/scheduler/plugins/factory.go).

To turn it off, set `enabled: false` under `spec.plugins` on the `SchedulingShard`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    sg-nodelocalgreedy:
      enabled: false
```

If no scenario generator is enabled, `reclaim`, `preempt` and `consolidation` find no scenarios and evict nothing.

When installing via Helm, the same settings go under `scheduler.plugins` in your values file.

## Configuration

The plugin takes no arguments. Any arguments you set are ignored.

The time the generator may spend is set by `spec.scenarioSearchBudgets` on the `SchedulingShard` (alpha), under the generator name `NodeLocalGreedy`, not the plugin name:

```yaml
spec:
  scenarioSearchBudgets:
    maxGeneratorSearchDuration:
      NodeLocalGreedy: "30s"
```

| Budget | Default | Meaning |
|---|---|---|
| `maxGeneratorSearchDuration.NodeLocalGreedy` | `30s` | Time this generator may spend on one pending PodGroup |
| `maxJobSearchDuration` | `4m` | Time all generators together may spend on one pending PodGroup |
| `maxActionSearchDuration.default` | `5m` | Time one action may spend on scenario search |

`0s` means no limit. A key in `maxGeneratorSearchDuration` that is not `default` or a registered generator name makes the scheduler fail to open the session. With Helm, the same block goes under `scheduler.scenarioSearchBudgets`. See the [scenario generator design](../developer/designs/reclaim-generator-portfolio-design.md#configuration) for all budget fields.

## Behaviour

### Order of the generators

At session open, each enabled scenario generator plugin registers its generator, in plugin priority order. With the defaults, `sg-nodelocalgreedy` (360) registers before `sg-multinodegang` (350).

For each pending PodGroup, the action tries the generators one after the other. Each generator gets the whole search for that PodGroup, within its time budget, before the next one starts. The search stops at the first generator that finds a solution.

When exactly these two generators are registered, in the default order, the solver swaps them for PodGroups with more than one pod: `MultiNodeGang` goes first and `NodeLocalGreedy` second. So with the default priorities, `NodeLocalGreedy` goes first only for single-pod PodGroups.

### Partial gangs

For a PodGroup with several pods to place, the action first looks for the largest number of those pods it can place (doubling, then binary search), and then tries all of them. Each attempt asks the generator for scenarios again. Victims found for a successful smaller attempt are kept as *recorded victims* and stay in every later scenario.

### Scenarios

The generator takes candidate victim PodGroups one at a time, in the order of the action's victim queue, and adds the pods each one gives up to a growing victim set. A PodGroup with elastic capacity gives up only part of its pods at a time; the rest goes back into the queue. After each step, quick checks reject sets that can't work, for example because the cluster still wouldn't have enough idle GPUs for the pending pods, or no available node meets their node affinity. Rejected sets produce no scenarios, and the generator adds the next victim.

For each victim set that passes the checks, the generator looks at the PodGroup it added last, and emits one scenario per node that runs its pods, in node-name order:

- The scenario's victims are the victims in the set that have a pod on that node. A victim batch is kept whole, so a victim gang that also has pods on other nodes is evicted whole.
- The recorded victims are in every scenario.
- A scenario with the same victims as an earlier one for this victim set is skipped.

If the victim set has no victims yet but there are recorded victims, the generator emits one scenario with only the recorded victims.

The action skips scenarios it already simulated and rejected for the same pending PodGroup, even if another generator proposed them.

## Limitations

- **One node at a time.** A pending gang that needs room on several nodes at once is usually not solved here; `sg-multinodegang` covers that case.
- **Node-name order.** Nodes of the last added victim are tried by name, not by how much room they would free.
- **Time-bounded.** When a budget runs out, the search moves on or stops, even if a solution exists further on.
- **Victim order comes from the action.** The generator doesn't choose which PodGroups are candidate victims or their order; the action's victim queue does.

## Implementation

Source: [`pkg/scheduler/plugins/nodelocalgreedy/`](../../pkg/scheduler/plugins/nodelocalgreedy/).

- `OnSessionOpen` in `nodelocalgreedy.go` calls `AddScenarioGenerator` in [`session_plugins.go`](../../pkg/scheduler/framework/session_plugins.go), unless a generator with the same name is already registered.
- `NewNodeLocalGreedyGenerator` in `generator.go` builds the victim queue on the first `Next` call, takes accumulated victim sets from `PodAccumulatedScenarioBuilder` in [`pod_scenario_builder.go`](../../pkg/scheduler/actions/common/solvers/pod_scenario_builder.go), and splits each into per-node scenarios in `nodeLocalScenarios`.
- The generator order, the swap for multi-pod PodGroups and the partial-gang search are in [`job_solver.go`](../../pkg/scheduler/actions/common/solvers/job_solver.go). Budgets are in [`search_budget.go`](../../pkg/scheduler/actions/common/solvers/search_budget.go).
- Design: [Reclaim Bounded Scenario Generator Portfolio](../developer/designs/reclaim-generator-portfolio-design.md).
- Tests: [`nodelocalgreedy_test.go`](../../pkg/scheduler/plugins/nodelocalgreedy/nodelocalgreedy_test.go), [`generator_test.go`](../../pkg/scheduler/plugins/nodelocalgreedy/generator_test.go).
