# NodeAffinity Plugin

## Overview

The `nodeaffinity` plugin scores nodes by a pod's **preferred** node affinity (`preferredDuringSchedulingIgnoredDuringExecution`). A node that matches more of the pod's preferred terms, weighted by term weight, scores higher and is chosen first among otherwise equal candidates.

This is a preference, not a requirement. A pod whose preferred terms match no node still schedules; every node simply scores `0` from this plugin. **Required** node affinity (`requiredDuringSchedulingIgnoredDuringExecution`) is separate: it stays a filter, and nodes that do not match it are not candidates at all. The plugin adds nothing for a pod that only has required terms.

## Enabling the Plugin

`nodeaffinity` is not part of the default scheduler configuration. Turn it on for a shard by adding it under `spec.plugins` on the `SchedulingShard`:

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: default
spec:
  plugins:
    nodeaffinity:
      enabled: true
      priority: 1350
```

Priority `1350` places it between `podaffinity` (`1400`) and `elastic` (`1300`) in the default plugin order. When installing via Helm, the same plugin settings go under `scheduler.plugins` in your values file. See [Scheduler Configuration Customization](../operator/scheduler-config-customization.md) for details.

## Configuration

The plugin takes no arguments. Its only settings are the ones every plugin has, `enabled` and `priority`.

Pods opt in individually through their own affinity spec. For example, this pod prefers nodes in zone `a` twice as strongly as nodes with SSD disks:

```yaml
spec:
  affinity:
    nodeAffinity:
      preferredDuringSchedulingIgnoredDuringExecution:
        - weight: 100
          preference:
            matchExpressions:
              - key: topology.kubernetes.io/zone
                operator: In
                values: ["a"]
        - weight: 50
          preference:
            matchExpressions:
              - key: disktype
                operator: In
                values: ["ssd"]
```

## Behaviour

For each candidate node, the plugin sums the weights of the preferred terms the node matches and divides by the total weight of the pod's preferred terms. That fraction is scaled onto an integer tier from `0` to `9`, rounding up, so any match at all lands on at least tier `1`:

```
tier = ceil(9 * matched weight / total preferred weight)
```

Terms with weight `0`, and terms with an empty preference, are ignored in both sums, matching upstream Kubernetes scoring. If a pod has no preferred terms, the plugin skips it and every node scores `0`.

Using the example above (total weight `150`):

| Node | Matched weight | Tier |
| --- | --- | --- |
| Zone `a`, SSD | `150` | `9` |
| Zone `a` only | `100` | `6` |
| SSD only | `50` | `3` |
| Neither | `0` | `0` |

The tier is then multiplied by the `K8sPlugins` score constant (`1,000,000`) before it is added to the node's total score. That places preferred node affinity in a deliberate position among the node-order signals:

- It sits above topology, node assignment, GPU sharing, node availability and node placement in the score tiers, so even a weak preference (tier `1`) counts for more than any of those signals on its own.
- It stays below the nominated-node score (`10,000,000`). Even a full match (tier `9`) does not override a node the scheduler has already nominated for the pod.

Because the score is relative to the pod's own total weight, absolute weights do not matter, only their ratios. A single term of weight `1` and a single term of weight `100` both give a matching node the top tier.

## Limitations

- **Preferred terms only.** Required node affinity, node selectors and taints are filters handled elsewhere; this plugin never makes a node ineligible.
- **Coarse tiers.** Scores are rounded up to one of ten tiers, so small weight differences can tie. Two nodes whose matched fractions fall in the same tier are ordered by the other plugins.
- **Off by default.** Preferred node affinity has no effect on placement until the plugin is enabled on the shard, as shown above.
- **Node labels and fields only.** Matching follows the upstream Kubernetes node-affinity rules for `matchExpressions` and `matchFields` against the node.

## Implementation

Source: `pkg/scheduler/plugins/nodeaffinity/nodeaffinity.go`. The plugin registers a node pre-order function, which parses the pod's preferred terms and marks pods without any to skip, and a node order function that scores each candidate with the upstream Kubernetes node-affinity scorer and scales the result onto the tiers described above. Score constants live in `pkg/scheduler/plugins/scores/scores.go`.
