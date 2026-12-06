# Configure Minimum Runtime

Protect running workloads from preemption and reclaim until they have run for a minimum time. To learn how it works, see [Minimum Runtime](../overview/concepts/priority-and-preemption.md#minimum-runtime).

## Usage

The minruntime plugin is configured in two ways:

1. **Queue Definition**: Set minimum runtime values in Queue configurations
2. **Plugin Arguments**: Configure default values and resolution methods in the scheduler configuration

### Queue Configuration

Queues can specify the following minimum runtime parameters:

- `preemptMinRuntime`: Minimum runtime before a job in this queue can be preempted
- `reclaimMinRuntime`: Minimum runtime before a job in this queue can have resources reclaimed

Example Queue definition:

```yaml
apiVersion: scheduling.run.ai/v2
kind: Queue
metadata:
  name: production
spec:
  preemptMinRuntime: "20s"
  reclaimMinRuntime: "30s"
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
      reclaimResolveMethod: "lca"  # or "queue"
```

### Configuration Parameters

| Parameter | Description | Default |
|-----------|-------------|---------|
| `defaultPreemptMinRuntime` | Default minimum runtime before preemption if not specified in queue | "0s" |
| `defaultReclaimMinRuntime` | Default minimum runtime before resource reclamation if not specified in queue | "0s" |
| `reclaimResolveMethod` | Method to resolve reclaim minimum runtime ("lca" or "queue") | "lca" |

0s means workloads are instantly reclaimable/preemptible.

## How the Value Is Chosen

**Preemption.** The scheduler starts at the queue of the victim and walks up the queue hierarchy until it finds a `preemptMinRuntime` value. If none is found, it uses the default of the plugin.

**Reclaim.** `reclaimResolveMethod` has two settings:

- **`queue`**: it looks at the queue of the victim and walks up the hierarchy until it finds a `reclaimMinRuntime` value. If none is found, it uses the default.
- **`lca`** (the default): it finds the lowest common ancestor of the queues of the reclaimer and the victim, steps one level down toward the victim, and uses the `reclaimMinRuntime` of that queue. If there is none, it moves up toward the root until it finds one, and then falls back to the default. This lets the users of a sub-queue set a minimum runtime that their sibling queues respect, without affecting cousin queues.
