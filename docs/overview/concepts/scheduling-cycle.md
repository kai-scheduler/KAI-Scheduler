# The Scheduling Cycle

The scheduler runs in periodic cycles (configurable via `schedulePeriod`). In each cycle it takes a snapshot of the cluster state and makes scheduling decisions through a series of actions.

## The Cycle at a Glance

Each cycle follows this flow:

```mermaid
flowchart LR
    Start([Cycle Start]) --> Cache[Cache Sync]
    Cache --> Snapshot[Take Snapshot]
    Snapshot --> Session[Open Session]
    Session --> Actions[Execute Actions]
    Actions --> Close[Close Session]
    Close --> End([Cycle End])
    
    style Start fill:#f5f5f5,stroke:#333
    style End fill:#f5f5f5,stroke:#333
    style Snapshot fill:#d4f1f9,stroke:#333
    style Session fill:#d5f5e3,stroke:#333
    style Actions fill:#fcf3cf,stroke:#333
```

1. **Cache Sync**: Ensure all Kubernetes resource informers are up-to-date
2. **Snapshot**: Capture point-in-time cluster state
3. **Session**: Create scheduling context with snapshot data
4. **Actions**: Execute scheduling actions in sequence (Allocate → Consolidate → Reclaim → Preempt → StaleGangEviction)
   - Each action processes jobs individually, creating and committing/discarding statements per job
5. **Session Close**: Clean up and prepare for next cycle

All the scheduling decisions in a cycle are based on the same cluster state, and the scheduler avoids repeated API calls during scheduling.

## The Actions

Actions are discrete scheduling operations that run in sequence during each cycle.

1. **Allocate**
   - Primary action that attempts to allocate pending pods to available nodes
   - Uses scoring functions to find optimal placement for pods
   - Executed first to handle pods that can be scheduled without interference

2. **Consolidate**
   - Consolidates workloads to minimize resource fragmentation
   - Moves pods from lightly loaded nodes to better utilize cluster resources
   - Improves bin-packing and energy efficiency
   - Executed after basic allocation to optimize existing placements
   - Does not commit scenario unless all evicted pods have somewhere to re-locate to

3. **Reclaim**
   - Reclaims borrowed resources between different queues
   - Strives for fair allocation of resources in the cluster (according to the plugins restrictions)

4. **Preempt**
   - Prioritize jobs in-queues
   - Evicts lower-priority jobs in-queue in favor of higher-priority jobs (according to plugin restrictions)

5. **StaleGangEviction**
   - Evicts jobs which violate their minMember gang requirements
   - Prevents deadlocks in the cluster by enforcing gang-scheduling
   - Allows grace period for jobs to recover their gang requirements

### Action Execution Order

Actions are executed in a specific order designed to minimize disruption:

```mermaid
flowchart LR
    Start([Start]) --> A
    A[Allocate] --> B[Consolidate]
    B --> C[Reclaim]
    C --> D[Preempt]
    D --> E[StaleGangEviction]
    E --> End([End])
    End([End]) --> Start
    
    style Start fill:#f5f5f5,stroke:#333
    style End fill:#f5f5f5,stroke:#333
    style A fill:#d4f1f9,stroke:#333
    style B fill:#d5f5e3,stroke:#333
    style C fill:#fcf3cf,stroke:#333
    style D fill:#fadbd8,stroke:#333
    style E fill:#ebdef0,stroke:#333
```

This sequence ensures that disruptive actions are only performed when necessary, and the least disruptive options are tried first.

An empty action list is valid. Each cycle still snapshots the cluster and opens a session, so plugins such as snapshot can serve `/get-snapshot`. The scheduler does not update PodGroup status or delete stale BindRequests in that mode.

## How an Action Decides

The scheduler uses an action-based system to make scheduling decisions. At a high level, actions generate [scenarios](../../developer/action-framework.md#1-scenarios), which are simulated and validated ([simulation](../../developer/action-framework.md#2-simulation)) before being committed to the cluster using a [statement](../../developer/action-framework.md#3-statement). This allows for complex scheduling logic while maintaining consistency and allowing rollback of failed operations, without needlessly interrupting pods.

## Scheduling Shards

Each scheduling shard runs its own scheduling cycle. See [Scheduling Shards](scheduling-shards.md). The action set, execution order, and which actions are enabled can be customized per shard through the `actions` field on the `SchedulingShard`. See [Customize the Scheduler Configuration](../../administer/customize-scheduler-configuration.md).

## Going Deeper

- [How Scheduling Works](how-scheduling-works/README.md): a guided tour of how queues, quotas, priority, and reclaim work in the cycle.
- [Extensibility](extensibility.md): how plugins change the decisions of the actions.
- [Scheduler Core Concepts](../../developer/scheduler-concepts.md) and [Action Framework](../../developer/action-framework.md): the cache, snapshots, sessions, statements, scenarios, and BindRequests, for developers.
