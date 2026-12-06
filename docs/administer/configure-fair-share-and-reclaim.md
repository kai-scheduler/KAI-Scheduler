# Configure Fair Share and Reclaim

The settings that control how resources are divided and reclaimed. To learn how fair share and reclaim work, see [Fair Share and Reclaim](../overview/concepts/fair-share-and-reclaim.md).

## Reclaim Sensitivity
Adjust reclaim aggressiveness using `reclaimerUtilizationMultiplier`:

```yaml
pluginArguments:
  proportion:
    reclaimerUtilizationMultiplier: "1.2"  # 20% more conservative
```

| Value | Behavior |
|-------|----------|
| `1.0` | Standard comparison (default) |
| `> 1.0` | More conservative reclaim |
| `< 1.0` | Not allowed (prevents infinite cycles) |

## Priority-Based In-Quota Reclaim

Opt in to letting a strictly higher priority queue reclaim in-quota resources from a strictly lower priority queue, using `queuePriorityInQuotaReclaim`. This is a `proportion` plugin argument, set on the `SchedulingShard` this applies to (see [Scheduler Config Customization](../operator/scheduler-config-customization.md)):

```yaml
# SchedulingShard
spec:
  plugins:
    proportion:
      arguments:
        queuePriorityInQuotaReclaim: "true"
```

```yaml
# Helm values — templated into the default SchedulingShard's spec.plugins
scheduler:
  plugins:
    proportion:
      arguments:
        queuePriorityInQuotaReclaim: "true"
```

| Value | Behavior |
|-------|----------|
| `false` (default) | Only over-quota resources are ever reclaimed — the quota protection guarantee holds for every queue |
| `true` | A queue can additionally reclaim in-quota resources from any strictly lower priority queue, provided the reclaimer stays within its own deserved quota |

This is alpha functionality, and the exact behavior of this feature might change in future releases. 
Enable `queuePriorityInQuotaReclaim` per scheduling shard only when queue `Priority` should outrank quota protection for lower-priority queues.
