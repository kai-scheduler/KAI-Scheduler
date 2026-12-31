# Taint Toleration Plugin

## Overview

The `tainttoleration` plugin makes the scheduler avoid nodes that have `PreferNoSchedule` taints the pod does not tolerate. It is a soft preference: the node stays eligible, and the plugin only lowers its score.

Hard taint effects (`NoSchedule` and `NoExecute`) are not handled here. The `predicates` plugin filters out nodes with those taints.

## Enabling the Plugin

The plugin is **off by default**. Turn it on by adding it under `spec.plugins` on the `SchedulingShard`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    tainttoleration: {}
```

See [Scheduler configuration customization](../operator/scheduler-config-customization.md) for the full list of plugins and how they are configured.

## Configuration

The plugin takes no arguments. `tainttoleration: {}` is the only configuration needed.

## Behaviour

For each pod, the plugin counts the `PreferNoSchedule` taints on each node that the pod does not tolerate. The count sets a negative score, which the scheduler adds to the scores from the other plugins. Nodes with a higher total are preferred.

Only `PreferNoSchedule` taints are counted. A pod tolerates a taint when its tolerations match the taint's key, value and effect, using the standard Kubernetes rules. A toleration with no effect also matches `PreferNoSchedule`.

### Penalty

The first intolerable taint sets the base penalty. Each further taint adds a smaller amount. The count stops at 4 taints, so a fifth or later taint adds nothing.

| Intolerable `PreferNoSchedule` taints | Score |
|---|---|
| 0 | 0 |
| 1 | -15,000 |
| 2 | -16,200 |
| 3 | -17,400 |
| 4 or more | -18,600 |

A node with no intolerable taints is not penalized. The base value (15,000) comes from `pkg/scheduler/plugins/scores/scores.go`. The 1,200 added per extra taint and the 4-taint cap are constants in `tainttoleration.go`.

### Where the penalty sits among the other scores

Each plugin adds its score in a fixed tier. The taint penalty (15,000 to 18,600) is larger than the GPU sharing tier and smaller than the node assignment tier, so:

| Tier | Value | Compared with a taint penalty |
|---|---|---|
| Availability (`nodeavailability`) | 1,000 | Outweighed by the taint penalty |
| GPU sharing (`gpusharingorder`) | 10,000 | Outweighed by the taint penalty |
| Taint toleration (this plugin) | 15,000 to 18,600 | — |
| Node assignment (`nodeassignment`) | 30,000 | Outweighs the taint penalty |
| Topology (`topology`) | 100,000 | Outweighs the taint penalty |
| Kubernetes plugins, including pod affinity (`podaffinity`) | 1,000,000 | Outweighs the taint penalty |
| Nominated node (`nominatednode`) | 10,000,000 | Outweighs the taint penalty |

The `nodeplacement` packing score is at most 9, which is also below the taint penalty.

A tainted node therefore loses to an otherwise equal untainted node. It can still be chosen if a higher tier, such as topology or the nominated node, scores it higher.

## Limitations

- **Off by default.** Nothing is penalized until the plugin is added to `spec.plugins`.
- **A preference, not a rule.** A node with intolerable taints still passes filtering and can be chosen. Use a `NoSchedule` taint if a node must be avoided completely.
- **Capped at 4 taints.** A node with 4 or more intolerable taints gets the same penalty as a node with exactly 4.
- **Outweighed by higher tiers.** Topology, pod affinity, node assignment and the nominated node can each override the penalty.

## Implementation

Source: `pkg/scheduler/plugins/tainttoleration/tainttoleration.go`.

- `OnSessionOpen` uses the Kubernetes taint-toleration scoring from the `predicates` package and registers a node pre-order function and a node order function.
- The node order function counts the intolerable taints and returns the negative penalty from `taintPenalty`.
- Tests: `tainttoleration_test.go`.
