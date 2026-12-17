# Multi-Node Gang Scenario Generator Plugin

## Overview

The `sg-multinodegang` plugin registers the `MultiNodeGang` scenario generator. A scenario generator proposes *scenarios* to the `reclaim`, `preempt` and `consolidation` actions: a pending PodGroup plus a set of running pods to evict (victims). The action simulates each scenario and stops at the first one that places the pending PodGroup.

`MultiNodeGang` proposes victim sets that can span several nodes. It is the generator for gangs that need room on more than one node at once. Its narrower partner is `sg-nodelocalgreedy`, which only tries victims from one node at a time.

The plugin does not score nodes or order jobs. The `allocate` action does not use scenario generators.

## Enabling the Plugin

The plugin is **enabled by default**, with priority 350 in the operator's default plugin list (see [Scheduler configuration customization](../operator/scheduler-config-customization.md)). It is also in the scheduler's built-in fallback configuration in [`scheduler_conf_util.go`](../../pkg/scheduler/conf_util/scheduler_conf_util.go). The plugin name is `sg-multinodegang`, as registered in [`factory.go`](../../pkg/scheduler/plugins/factory.go).

To turn it off, set `enabled: false` under `spec.plugins` on the `SchedulingShard`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    sg-multinodegang:
      enabled: false
```

If no scenario generator is enabled, `reclaim`, `preempt` and `consolidation` find no scenarios and evict nothing.

When installing via Helm, the same settings go under `scheduler.plugins` in your values file.

## Configuration

The plugin takes no arguments. Any arguments you set are ignored.

The time the generator may spend is set by `spec.scenarioSearchBudgets` on the `SchedulingShard` (alpha), under the generator name `MultiNodeGang`, not the plugin name:

```yaml
spec:
  scenarioSearchBudgets:
    maxGeneratorSearchDuration:
      MultiNodeGang: "2m"
```

| Budget | Default | Meaning |
|---|---|---|
| `maxGeneratorSearchDuration.MultiNodeGang` | `2m` | Time this generator may spend on one pending PodGroup |
| `maxJobSearchDuration` | `4m` | Time all generators together may spend on one pending PodGroup |
| `maxActionSearchDuration.default` | `5m` | Time one action may spend on scenario search |

`0s` means no limit. A key in `maxGeneratorSearchDuration` that is not `default` or a registered generator name makes the scheduler fail to open the session. With Helm, the same block goes under `scheduler.scenarioSearchBudgets`. See the [scenario generator design](../developer/designs/reclaim-generator-portfolio-design.md#configuration) for all budget fields.

## Behaviour

### Order of the generators

At session open, each enabled scenario generator plugin registers its generator, in plugin priority order. With the defaults, `sg-nodelocalgreedy` (360) registers before `sg-multinodegang` (350).

For each pending PodGroup, the action tries the generators one after the other. Each generator gets the whole search for that PodGroup, within its time budget, before the next one starts. The search stops at the first generator that finds a solution.

When exactly these two generators are registered, in the default order, the solver swaps them for PodGroups with more than one pod: `MultiNodeGang` goes first and `NodeLocalGreedy` second. A single-pod PodGroup keeps the registration order. If you change the priorities so that `sg-multinodegang` registers first, it goes first for every PodGroup.

### Partial gangs

For a PodGroup with several pods to place, the action first looks for the largest number of those pods it can place (doubling, then binary search), and then tries all of them. Each attempt asks the generator for scenarios again. Victims found for a successful smaller attempt are kept as *recorded victims* and stay in every later scenario.

### Scenarios

The generator builds scenarios in two loops.

**Outer loop: add victims.** It takes candidate victim PodGroups one at a time, in the order of the action's victim queue, and adds the pods each one gives up to a growing victim set. A PodGroup with elastic capacity gives up only part of its pods at a time; the rest goes back into the queue. After each step, quick checks reject sets that can't work, for example because the cluster still wouldn't have enough idle GPUs for the pending pods, or no available node meets their node affinity. Rejected sets are not simulated, and the loop adds the next victim.

**Inner loop: pick nodes.** For each victim set that passes the checks, the generator emits smaller scenarios built from the nodes that run the victims:

1. It gives each such node a capacity: GPUs idle or being released on it, plus GPUs that the victims and recorded victims on it would free. Nodes below the smallest GPU request of a pending pod are dropped.
2. It sorts the nodes by capacity, smallest first. Equal capacities keep the order in which the victims were added.
3. The first scenario uses the fewest nodes whose capacity, together with the free GPUs on the feasible nodes that run no victims, covers the GPUs the pending pods request. Each next scenario adds 1, 2, 4, … more nodes, up to all of them. If even all the nodes are not enough, the generator emits nothing for this victim set and the outer loop adds the next victim.

A scenario's victims are every victim batch with a pod on a picked node, including that batch's pods on other nodes. So a victim gang is evicted whole, not just the part on one node.

The very first scenario adds no new victims: it holds only the recorded victims, if any.

The action skips scenarios it already simulated and rejected for the same pending PodGroup, even if another generator proposed them.

## Limitations

- **GPU-based sizing.** Node capacity and the first scenario's size count GPUs only. For pods that request no GPUs, the first scenario has no picked nodes, and nodes are added from there.
- **Time-bounded.** When a budget runs out, the search moves on or stops, even if a solution exists further on.
- **Victim order comes from the action.** The generator doesn't choose which PodGroups are candidate victims or their order; the action's victim queue does.

## Implementation

Source: [`pkg/scheduler/plugins/multinodegang/`](../../pkg/scheduler/plugins/multinodegang/).

- `OnSessionOpen` in `multinodegang.go` calls `AddScenarioGenerator` in [`session_plugins.go`](../../pkg/scheduler/framework/session_plugins.go), unless a generator with the same name is already registered.
- `NewMultiNodeGangGenerator` in `generator.go` wraps `PodAccumulatedScenarioBuilder` in [`pod_scenario_builder.go`](../../pkg/scheduler/actions/common/solvers/pod_scenario_builder.go); the node picking is in [`sub_scenario_emitter.go`](../../pkg/scheduler/actions/common/solvers/sub_scenario_emitter.go).
- The generator order, the swap for multi-pod PodGroups and the partial-gang search are in [`job_solver.go`](../../pkg/scheduler/actions/common/solvers/job_solver.go). Budgets are in [`search_budget.go`](../../pkg/scheduler/actions/common/solvers/search_budget.go).
- Design: [Reclaim Bounded Scenario Generator Portfolio](../developer/designs/reclaim-generator-portfolio-design.md).
- Tests: [`multinodegang_test.go`](../../pkg/scheduler/plugins/multinodegang/multinodegang_test.go), [`generator_test.go`](../../pkg/scheduler/plugins/multinodegang/generator_test.go).
