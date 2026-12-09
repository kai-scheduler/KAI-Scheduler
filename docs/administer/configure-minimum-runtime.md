# Configure Minimum Runtime

Protect running workloads from preemption, reclaim, and consolidation until they have run for a minimum time. To learn how it works, see [Minimum Runtime](../overview/concepts/priority-and-preemption.md#minimum-runtime).

## Usage

The minruntime plugin is configured in two ways:

1. **Queue Definition**: Set minimum runtime values in Queue configurations
2. **Plugin Arguments**: Configure default values and resolution methods in the scheduler configuration

### Queue Configuration

Queues can specify the following minimum runtime parameters:

- `preemptMinRuntime`: Minimum runtime before a job in this queue can be preempted
- `reclaimMinRuntime`: Minimum runtime before a job in this queue can have resources reclaimed
- `consolidationMinRuntime`: Minimum runtime before a job in this queue can be moved by consolidation

Example Queue definition:

```yaml
apiVersion: scheduling.run.ai/v2
kind: Queue
metadata:
  name: production
spec:
  preemptMinRuntime: "20s"
  reclaimMinRuntime: "30s"
  consolidationMinRuntime: "5m"
```

### Plugin Configuration

In the scheduler configuration (`scheduler-config` ConfigMap), add the minruntime plugin with its arguments:

```yaml
tiers:
- plugins:
  # other plugins...
  - name: minruntime
    arguments:
      defaultPreemptMinRuntime: "10m"
      defaultReclaimMinRuntime: "10m"
      defaultConsolidationMinRuntime: "5m"
      reclaimResolveMethod: "lca"  # or "queue"
```

### Configuration Parameters

| Parameter | Description | Default |
|-----------|-------------|---------|
| `defaultPreemptMinRuntime` | Default minimum runtime before preemption if not specified in queue | "0s" |
| `defaultReclaimMinRuntime` | Default minimum runtime before resource reclamation if not specified in queue | "0s" |
| `defaultConsolidationMinRuntime` | Shard minimum runtime before consolidation if not specified in the victim's queue hierarchy | Unset (use the larger resolved preempt or reclaim runtime) |
| `reclaimResolveMethod` | Method to resolve reclaim minimum runtime ("lca" or "queue") | "lca" |

0s means workloads are instantly reclaimable/preemptible.

## How the Value Is Chosen

**Preemption.** The scheduler starts at the queue of the victim and walks up the queue hierarchy until it finds a `preemptMinRuntime` value. If none is found, it uses the default of the plugin.

**Reclaim.** `reclaimResolveMethod` has two settings:

- **`queue`**: it looks at the queue of the victim and walks up the hierarchy until it finds a `reclaimMinRuntime` value. If none is found, it uses the default.
- **`lca`** (the default): it finds the lowest common ancestor of the queues of the reclaimer and the victim, steps one level down toward the victim, and uses the `reclaimMinRuntime` of that queue. If there is none, it moves up toward the root until it finds one, and then falls back to the default. This lets the users of a sub-queue set a minimum runtime that their sibling queues respect, without affecting cousin queues.

**Consolidation.**

Starting from the victim's queue, consolidation uses the first `consolidationMinRuntime` defined on that queue or its ancestors. If the whole hierarchy leaves it unset, consolidation uses `defaultConsolidationMinRuntime` when configured. An explicit `0s` at either level takes precedence over the fallback.

If neither setting is defined, consolidation uses the larger of the resolved preemption and reclamation minimum runtimes. Both use their existing resolution rules and defaults. With `reclaimResolveMethod: "lca"`, the fallback can depend on the pending job's queue.

The shard-wide default can also be configured through `SchedulingShard.spec.minRuntime.consolidationMinRuntime`:

```yaml
spec:
  minRuntime:
    consolidationMinRuntime: "5m"
```

Protection is measured from the victim's `LastStartTimestamp`, as for preemption and reclamation. Jobs with no start timestamp are unprotected. If both resolved runtimes are `0s`, the fallback adds no protection.

Consolidation filters out protected elastic jobs entirely, because moving a job can interrupt its minimum members as well as its extra pods.
