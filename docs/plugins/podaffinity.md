# Pod Affinity Plugin

## Overview

The `podaffinity` plugin scores nodes by the *preferred* pod affinity and anti-affinity rules (`preferredDuringSchedulingIgnoredDuringExecution`). It runs the upstream Kubernetes `InterPodAffinity` scorer and adds its result to the node score: nodes near pods the pod prefers to be with score higher, and nodes near pods it prefers to avoid score lower.

The plugin does not filter nodes. *Required* pod affinity and anti-affinity rules (`requiredDuringSchedulingIgnoredDuringExecution`) are enforced by the `predicates` plugin, which runs the same upstream plugin's filter.

## Enabling the Plugin

The plugin is **enabled by default**, with priority 1400 in the operator's default plugin list (see [Scheduler configuration customization](../operator/scheduler-config-customization.md)). It is registered in [`factory.go`](../../pkg/scheduler/plugins/factory.go). It is **not** in the scheduler's built-in fallback configuration in [`scheduler_conf_util.go`](../../pkg/scheduler/conf_util/scheduler_conf_util.go), so a scheduler that starts without an operator-generated configuration does not load it.

To turn it off, set `enabled: false` under `spec.plugins` on the `SchedulingShard`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    podaffinity:
      enabled: false
```

When installing via Helm, the same settings go under `scheduler.plugins` in your values file.

## Configuration

The plugin takes no arguments. Any arguments you set are ignored.

## Behaviour

For each pod, the scheduler first runs the plugin's pre-scoring step, then scores every candidate node.

### Pre-scoring

The plugin calls the upstream `PreScore`. It walks the nodes in the scheduler's snapshot of the cluster (all of them if the pod has preferred terms, otherwise only nodes running pods with affinity rules) and builds a weight for each topology domain (each value of a term's `topologyKey`). For every existing pod, it adds:

- the weight of each preferred affinity term of the incoming pod that the existing pod matches;
- minus the weight of each preferred anti-affinity term of the incoming pod that the existing pod matches;
- the weight of each preferred affinity term of the existing pod that the incoming pod matches;
- minus the weight of each preferred anti-affinity term of the existing pod that the incoming pod matches.

The weight goes to the domain of the existing pod's node. Required affinity terms of existing pods add nothing, because the plugin creates the upstream scorer with `hardPodAffinityWeight` 0.

If no existing pod contributes anything, `PreScore` returns `Skip`. The plugin then gives the pod 0 on every node for the rest of the scheduling session.

### Scoring

For each node, the upstream `Score` sums the weights of the domains the node belongs to, by the node's labels. The plugin multiplies that sum by `scores.K8sPlugins` (1,000,000):

```
score = 1,000,000 * (sum of matching weights for the node's domains)
```

Unlike the default Kubernetes scheduler, KAI does not normalize this score to 0–100. The raw sum is used, so:

- The score is positive on nodes the pod is attracted to and negative on nodes it should avoid.
- The score grows with the number of matching pods. For example, a term with weight 10 matched by two pods in the node's domain gives 20,000,000.

If the upstream `Score` returns an error for a node, the scheduler drops that node for this pod.

### Where the score sits among the other scores

Node scores are built in tiers, with values from [`scores.go`](../../pkg/scheduler/plugins/scores/scores.go):

| Constant in `scores.go` | Value | Used by | On by default |
|---|---|---|---|
| `MaxHighDensity` | 9 | `nodeplacement` (highest `binpack` score) | Yes |
| `ResourceType` | 10 | `resourcetype` | Yes |
| `Numa` | 100 | `numa` | No |
| `Availability` | 1,000 | `nodeavailability` | Yes |
| `GpuSharing` | 10,000 | `gpusharingorder` | Yes, with `gpu: binpack` |
| `PreferNoSchedule` | 15,000 (subtracted) | `tainttoleration` | No |
| `NodeAssignment` | 30,000 | `nodeassignment` | No |
| `Topology` | 100,000 | `topology` | Yes |
| `K8sPlugins` | 1,000,000 | `podaffinity`, `nodeaffinity` | `podaffinity` yes, `nodeaffinity` no |
| `NominatedNode` | 10,000,000 | `nominatednode` | Yes |

Each value is a tier's unit, not its maximum. A matching weight of 1 (1,000,000) outweighs every tier below `topology`, and equals the highest `topology` score (10 times its unit). The `nodeaffinity` plugin caps its score at 9 times the unit so that it stays below `nominatednode`; `podaffinity` has no cap, so a matching weight of 10 or more equals or outweighs the nominated node.

## Limitations

- **Preferred rules only.** Required rules are checked by the `predicates` plugin, not here.
- **Not normalized.** Many matching pods, or high weights, give scores far above the other tiers.
- **Whole-cluster scan.** `PreScore` can walk every node and pod in the snapshot on each placement attempt, which can be slow on large clusters during `reclaim`, `preempt` and `consolidation` simulations. See [#2925](https://github.com/kai-scheduler/KAI-Scheduler/issues/2925).
- **Skip is sticky.** Once `PreScore` returns `Skip` for a pod, the plugin ignores that pod for the rest of the session, even if a later attempt would not skip ([#2925](https://github.com/kai-scheduler/KAI-Scheduler/issues/2925)).
- **Terminating pods count.** A terminating pod that matches a preferred affinity term can attract a pod to its node, so the pod waits for it to go while another node is free. See [#2841](https://github.com/kai-scheduler/KAI-Scheduler/issues/2841).

## Implementation

Source: [`pkg/scheduler/plugins/podaffinity/podaffinity.go`](../../pkg/scheduler/plugins/podaffinity/podaffinity.go).

- `OnSessionOpen` gets the upstream scorer from `NewSessionScorePredicates` in [`k8s_internal/predicates/predicates.go`](../../pkg/scheduler/k8s_internal/predicates/predicates.go), then registers `nodePreOrderFn` with `AddNodePreOrderFn` and `nodeOrderFn` with `AddNodeOrderFn`.
- The upstream `InterPodAffinity` plugin is created with empty arguments in [`k8s_internal/plugins/plugins.go`](../../pkg/scheduler/k8s_internal/plugins/plugins.go).
- `Session.OrderedNodesByTask` in [`session.go`](../../pkg/scheduler/framework/session.go) runs the pre-order functions, then scores each node; a node whose scoring fails is dropped. The scores of all node order functions are added in `NodeOrderFn` in [`session_plugins.go`](../../pkg/scheduler/framework/session_plugins.go).
- Tests: [`podaffinity_test.go`](../../pkg/scheduler/plugins/podaffinity/podaffinity_test.go).
