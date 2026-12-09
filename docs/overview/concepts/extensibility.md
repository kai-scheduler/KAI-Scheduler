# Extensibility

The scheduler uses a plugin-based architecture that allows extending its functionality through various extension points. The core mechanism is built around `Session` object that maintains the scheduling context and plugin-registered callbacks.

## Actions and Plugins

An **action** is a discrete scheduling operation, such as allocate or reclaim, that runs in sequence during each cycle. See [The Scheduling Cycle](scheduling-cycle.md). A **plugin** changes how the actions decide. A plugin registers callbacks while a session is open, and the actions call them whenever they need an opinion, for example to order the jobs, score the nodes, or filter the pods that may be evicted.

Many of the features of the scheduler are built as plugins, such as fair share, priority, topology, NUMA, and elastic workloads.

## Extension Points

The session gives plugins several places to register callbacks:

| Extension point | What a plugin can do | Example from the framework |
| --- | --- | --- |
| Session open and close | Set up state when a session starts and clean up or report metrics when it ends. | |
| Job order | Define job ordering within a queue. | Job priority. |
| Task order | Define task priority within a job. | Attempt to schedule the leader pod first. |
| Queue order | Define queue priority ordering. | Fair share or strict priority. |
| Node order | Score nodes for task placement. | Binpack, node affinity. |
| Victim filters | Filter the jobs that reclaim, preempt, or consolidation may evict or move for a pending job. | Minimum runtime protection. |
| Predicates | Decide whether a pod can run on a node, before and after the main checks. | |
| Allocate and deallocate events | Track the allocations and evictions that the scheduler simulates, to keep the state of the plugin up to date. | |

## An Example

The framework documentation describes a plugin that manages spot instances. It does three things:

1. Prevents non-preemptible pods from being scheduled on spot instances.
2. Scores spot instances lower to increase their chances of being freed for scaling.
3. Uses node labels to identify spot instances.

The first is a predicate, and the second is a node order function.

## Customizing Plugins and Actions

Each scheduling shard has its own set of plugins and actions. An administrator can turn a plugin or an action on or off, change the priority that decides when it runs, and replace its arguments, per shard. A plugin with a higher priority value runs first. See [Customize the Scheduler Configuration](../../administer/customize-scheduler-configuration.md).

## Where to Go Next

- [The Scheduling Cycle](scheduling-cycle.md): when the actions run.
- [Scheduling Shards](scheduling-shards.md): the unit that has its own plugins and actions.
- [Customize the Scheduler Configuration](../../administer/customize-scheduler-configuration.md): the steps to change plugins and actions.
- [Plugin Framework](../../developer/plugin-framework.md) and [Write a Custom Plugin or Action](../../developer/write-a-custom-plugin-or-action.md): how developers build one.
