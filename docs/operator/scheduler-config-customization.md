# Scheduler Config Customization

Each shard's scheduler is configured with a set of **plugins** (scoring, filtering, and ordering logic) and **actions** (scheduling operations like allocate, preempt, reclaim). You can customize both per-shard using the `plugins` and `actions` fields on the `SchedulingShard` spec.

User overrides are merged with defaults:
- Omitted plugins/actions keep their default settings.
- `enabled` and `priority` are merged individually (only overwritten if specified).
- `arguments` fully replaces the default arguments when specified.
- New plugins/actions added by future KAI upgrades are automatically included.

## Scheduler arguments

The default `SchedulingShard` also accepts scheduler command-line arguments through its `args` field. When using Helm, configure the same arguments under `scheduler.args`.

### Pod and PodGroup update retries

`max-status-update-retries` limits retries after the initial attempt to write pod
labels, pod scheduling conditions, or PodGroup updates. The default is `5` (at
most six attempts per update). Set it to `0` to disable retries. Negative values
are rejected. NotFound, Conflict, and Forbidden errors are never retried.

```yaml
# SchedulingShard
spec:
  args:
    max-status-update-retries: "3"
```

```yaml
# Helm values
scheduler:
  args:
    max-status-update-retries: "3"
```

Retries use the existing update queue without a delay. When the limit is reached,
the failed update is removed from the in-flight map. A later scheduling event or
cycle can enqueue a fresh update if it is still needed; a new update gets its own
retry budget.

### Detailed fit errors

Set `detailed-fit-errors` to `"true"` to include node-by-node fit diagnostics in unschedulable pod status and events. Detailed PodGroup errors can also include job-level diagnostics, such as topology-domain constraints.

```yaml
# SchedulingShard
spec:
  args:
    detailed-fit-errors: "true"
```

```yaml
# Helm values
scheduler:
  args:
    detailed-fit-errors: "true"
```

This option is disabled by default. Enable it when investigating unschedulable workloads, then disable it after collecting the needed diagnostics. Generating detailed errors re-evaluates failed tasks against candidate nodes during status reporting. On large clusters with many pending unschedulable tasks, this adds scheduler CPU work and can increase scheduling-cycle latency.

### Deferred resize preemption

Set `deferred-resize-preemption` to `"true"` to let the preempt and reclaim actions evict pods on a node so that an in-place resize the kubelet marked as `Deferred` can be enacted. See [Deferred resize preemption](../in-place-resize/README.md#deferred-resize-preemption-opt-in).

```yaml
# SchedulingShard
spec:
  args:
    deferred-resize-preemption: "true"
```

This option is disabled by default.

## Default Plugins

| Plugin | Priority | Description |
|--------|----------|-------------|
| predicates | 1900 | Node filtering |
| proportion | 1800 | Fair-share quota allocation |
| priority | 1700 | Job priority scoring |
| nodeavailability | 1600 | Node availability filtering |
| [resourcetype](../plugins/resourcetype.md) | 1500 | Resource type matching |
| podaffinity | 1400 | Pod affinity/anti-affinity |
| elastic | 1300 | Elastic job support |
| kubeflow | 1200 | Kubeflow job support |
| ray | 1100 | Ray job support |
| subgrouporder | 1000 | Subgroup ordering |
| taskorder | 900 | Task ordering |
| nominatednode | 800 | Nominated node preference |
| dynamicresources | 700 | DRA resource handling |
| minruntime | 600 | Minimum runtime protection |
| topology | 500 | Topology-aware placement |
| snapshot | 400 | Cluster state snapshot |
| gpupack / gpuspread | 300 | GPU device packing or spreading (based on `placementStrategy.gpu`) |
| nodeplacement | 200 | Node-level placement strategy |
| gpusharingorder | 100 | GPU sharing order (binpack only) |

## Optional Plugins

These plugins are off by default. Turn one on by adding it under `spec.plugins`.

| Plugin | Description |
|--------|-------------|
| tainttoleration | Scores nodes lower when they have `PreferNoSchedule` taints the pod does not tolerate. Having any such taint outweighs GPU sharing, node availability and packing. Each extra taint adds a smaller penalty, up to a cap. Topology, pod affinity and node assignment still outweigh it. |
| [nodeaffinity](../plugins/nodeaffinity.md) | Scores nodes by a pod's preferred node affinity, scaled by matched term weight. A match outweighs topology and node placement but stays below the nominated-node score. Required node affinity remains a filter. |

```yaml
spec:
  plugins:
    tainttoleration: {}
```

## Default Actions

| Action | Priority | Description |
|--------|----------|-------------|
| allocate | 500 | Schedule pending jobs |
| consolidation | 400 | Consolidate fragmented workloads (disabled when any placement strategy is spread) |
| reclaim | 300 | Reclaim over-quota resources |
| preempt | 200 | Preempt lower-priority jobs |
| stalegangeviction | 100 | Evict stale gang-scheduled pods |

Higher priority values run first.

An empty action list runs no actions. The scheduler still starts, keeps its informer cache, opens a session every cycle, and serves `/get-snapshot`. It does not update PodGroup status or delete stale BindRequests. Leave `actions` unset to keep the defaults above. Disable every action on the shard, or set `actions: ""` in the scheduler config file, to run none.

```yaml
spec:
  actions:
    allocate:
      enabled: false
    consolidation:
      enabled: false
    reclaim:
      enabled: false
    preempt:
      enabled: false
    stalegangeviction:
      enabled: false
```

## Examples

### Disable a built-in plugin

```yaml
spec:
  plugins:
    elastic:
      enabled: false
```

### Change plugin priority (reordering)

Move `predicates` to run after most other plugins:

```yaml
spec:
  plugins:
    predicates:
      priority: 50
```

### Override plugin arguments

```yaml
spec:
  plugins:
    proportion:
      arguments:
        kValue: "2.0"
```

When `arguments` is specified, it fully replaces the default arguments for that plugin.

### Add a custom plugin

```yaml
spec:
  plugins:
    mycustomplugin:
      priority: 1050
      arguments:
        key: value
```

Custom plugins default to `enabled: true` and `priority: 0` if not specified.

For NUMA-aware scheduling, see [NUMA-Aware Scheduling](../numa/README.md).

### Disable an action

```yaml
spec:
  actions:
    consolidation:
      enabled: false
```

### Fully disable consolidation

Disabling the `consolidation` action does not stop the scheduler from relocating running workloads.
The `reclaim` action can also move running pods to other nodes to make room for a pending workload, controlled by the scheduler flag `allow-consolidating-reclaim` (default `true`).
When enabled, pods that reclaim relocates (evicted and re-placed on another node within the same simulation) are not counted as resources reclaimed from their queue, so reclaim may move workloads from any queue, including queues within their quota.
When disabled, relocated pods count as reclaimed resources, so reclaim can only move pods that it would also be allowed to evict.

To fully disable consolidation, disable the action and set the flag to `false` through the shard `args`:

```yaml
spec:
  actions:
    consolidation:
      enabled: false
  args:
    allow-consolidating-reclaim: "false"
```

### Independent node-level and device-level placement

Spread across nodes but pack within each node's GPUs:

```yaml
spec:
  placementStrategy:
    gpu: spread  # Node-level: spread across nodes
  plugins:
    gpuspread:
      enabled: false
    gpupack:
      enabled: true  # Device-level: pack within a node
```

The `placementStrategy` controls the `nodeplacement` plugin arguments (node-level), while `gpupack`/`gpuspread` control device-level placement within a node.
