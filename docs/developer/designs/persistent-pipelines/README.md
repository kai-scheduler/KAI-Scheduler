<!--
Copyright 2026 NVIDIA CORPORATION
SPDX-License-Identifier: Apache-2.0
-->

# Design Proposal — Persistent Eviction-Driven Pipelines

A **pipeline** is a tentative placement for a pending pod. When KAI
evicts pods to make room, it selects a node for the waiting pod, but
forgets that choice at the end of the cycle. Another pod can then take
the freed resources, and the original requester has to evict again.

## Use Cases

- **Preemption within a queue.** In [issue #2828](https://github.com/kai-scheduler/KAI-Scheduler/issues/2828),
  an 8-GPU pod preempted two lower-priority 4-GPU pods in its own queue.
  Twice, another queue took the freed GPUs, even though it may have
  been ineligible to evict those pods directly.
- **Reclaim across queues.** In a [reproduction](https://github.com/kai-scheduler/KAI-Scheduler/issues/2828#issuecomment-7378118180),
  queue A evicted a pod from queue B to reclaim two GPUs. In the next
  cycle, B won a tie in allocation order. Its already pending 1-GPU pod
  left too little room for A's 2-GPU pod.

## Proposal

A new scheduler-managed resource, `PipelineRequest`, preserves a
placement across cycles. It records the pod UID, destination node and
placement details.

```go
type PipelineRequestSpec struct {
	PodName string
	// PodUID makes sure a new pod with the same name does not match.
	PodUID types.UID

	SelectedNode string

	// Placement details, with the same types as in BindRequest.
	SelectedFractionalGpuGroups     []FractionalGpuGroup
	ResourceClaimAllocations        []ResourceClaimAllocation
	ExtendedResourceClaimAllocation *ExtendedResourceClaimAllocation
}
```

Like a `BindRequest`, it is owned by the pod, so it is removed when the pod
is deleted. It also gets the same node pool labels, so that each scheduler
shard reads only its own requests. NUMA zones are not recorded, because
they are predicted again every cycle.

A new `restore` step reapplies saved placements at the start of every
cycle, before any configured action, so that every action accounts for
the resources they hold. It is not part of the configurable action list,
because it must always run first.

### Create

- When preemption, reclaim or consolidation makes room for a `PodGroup` by
  evicting pods or other pipelines, create a request for each of the
  group's pods that it places. If it moves another group's pipeline to a
  new placement, create a new request for that placement too.
- This includes pods that fit without an eviction, because `restore` needs
  them to meet the gang's minimum. The downside is that they stay on their
  saved node even if a better one frees up, and hold its resources while
  the victims terminate. Later, `restore` could look for a better node and
  fall back to the saved one.
- Ordinary allocation pipelines remain transient. So do the new
  placements of running victims that KAI moves: their replacements are
  new pods with new UIDs, so a request could not be matched to them.
  Holding room for them is out of scope, so they behave as they do today.
- If a request cannot be saved, log it and evict anyway. That pod is then
  scheduled as it is today.

### Restore

For each `PodGroup` with saved placements, by priority and then by oldest
request, so that the first ones keep the room if it shrank:

1. **Validate.** Ignore requests whose pod (matched by UID) no longer
   exists. Delete requests whose node is gone or whose pod is no longer
   pending. Then check each recorded placement, and delete requests that
   would not fit even after terminating pods leave:
   - The pod must pass the same pod, node and queue checks as in `allocate`.
   - The recorded devices must still exist, and be free or held by
     terminating pods. A pod waits for its recorded devices, even if others
     on the node are free.

   If the group's bound pods and remaining saved pods cannot meet the gang
   and required topology constraints together, delete its other requests
   too, so that `allocate` can place those pods together. Bound pods are
   not affected.
2. **Bind or wait.** If the pods that can start now meet the gang
   requirements, bind them and delete their requests. Pipeline all other
   pods on their recorded placement. This repeats every cycle until they
   can start or no longer fit.

### Evict

- Preemption, reclaim and consolidation can evict a saved pipeline, under
  their usual rules.
- Evicting a pipeline deletes its request, and the pod stays pending. It
  is not reported as an eviction. If the request cannot be deleted, the
  eviction fails.

## Alternatives

- **Keep placements in scheduler memory.** This needs no new API, but
  placements are lost on restart and are not visible to users.
- **Use `status.nominatedNodeName`.** Other clients can set it, so
  trusting it could bypass fairness. It also cannot hold the full
  placement details.
- **Reuse `BindRequest` with a field that marks it as a pipeline.** This
  avoids a new resource, but a binder or CRD that does not know the field,
  for example during an upgrade, would bind the pod before its room is
  free. Its retry limit and status also do not apply to a pipeline.
- **Prefer earlier requesters in allocation order**, as proposed in
  [#3008](https://github.com/kai-scheduler/KAI-Scheduler/pull/3008).
  This does not hold the room: a queue that still ranks higher can take it.
  Its first version also covers only reclaim, and leaves preemption for
  later.
