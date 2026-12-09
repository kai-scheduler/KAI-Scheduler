# Configure Queues, Quota, and Limits

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

How an administrator creates and configures queues.

## Before you begin

- The queue concepts, in Queues and Hierarchy.

## Create a queue

- Write a file such as `queues.yaml` that defines the queues, and run `kubectl apply -f queues.yaml`. For the fields, see Queues and Hierarchy. For an example, see `default-queues.yaml` in the Quickstart folder (moved from the Quickstart section "Creating Additional Queues"). Then workloads can use the new queue.
- Creating more queues or changing the default ones is optional: a fresh install already creates `default-parent-queue` and `default-queue`.
- The queue fields: parent queue, priority, quota, over-quota weight, and limit.
- A queue with no `resources` is rejected: "resources must be specified" (tested 2026-12-01).

## Configure resources

- Quota and limit values and units.

## Change a queue

- Edit the file and apply it again.
- Lowering a limit does not evict running workloads. New workloads stay pending with `OverLimit` (tested: limit lowered below the running amount, running pods kept running).

## Delete a queue

- Deleting a parent queue that has children is NOT blocked. The children become orphans, and their workloads stay pending with `QueueDoesNotExist` (tested). The webhook is registered for create and update only, so the delete check in the code never runs.
- Deleting a leaf queue does not stop its running workloads. Pending workloads on it get `QueueDoesNotExist` until the queue is created again (tested).
- Link to Troubleshoot Pending Workloads for the conditions.

## Install settings

- `defaultQueue.createDefaultQueue` (default `true`): whether the install creates the default queues.
- `global.queueLabelKey` (default `kai.scheduler/queue`): the label workloads use to choose a queue.
- TBD: neither setting is documented anywhere today. Found in `deployments/kai-scheduler/values.yaml`. Not tested.

## Examples

- Example queue hierarchies.

## Sources

- [Queues and Hierarchy](../overview/concepts/queues-and-hierarchy.md) (Queue Attributes, API Reference, Resource Configuration, Examples; this was the Scheduling Queues page)
- [Quick Start Setup](../getting-started/quickstart/README.md) (Creating Additional Queues)
- Cluster tests on 2026-12-01 (nvdsx-gpu, CPU pods) and the queue validation webhook code.

## Open

- The queue section of the Quickstart is TBD and may point here.
- Optional quota check (child quota above parent quota, warning only) is NOT documented on purpose: the flag `--enable-quota-validation` is off by default and not exposed as a Helm value or passed by the operator. Ask engineering whether administrators should be able to turn it on.
- Ask engineering: should deleting a parent queue with children be blocked?
- Lowering the quota (not only the limit) with running workloads is not tested.

