# KAI + MultiKueue demo

Phase 1 of the KAI <> MultiKueue integration: a KAI admission check on each worker cluster.
The [placement advisor](../../docs/developer/designs/placement-advisor/README.md) runs the KAI scheduler in memory. Its Kueue frontend renders a PodGroup and pods from each pending Kueue Workload, and the advisor runs one scheduling cycle on them without writing anything to the cluster.
It sets the `kai` admission check to Ready only when KAI would place the whole gang, so MultiKueue dispatches the job to a worker that can actually run it.

## Layout

- `manager`: Kueue with MultiKueue and a pass-through ClusterQueue that dispatches to every worker.
- `worker1`, `worker2`: two nodes with 8 fake GPUs each, KAI, Kueue with a pass-through ClusterQueue, and the placement advisor (`kai-placement-advisor`).

Kueue quota never blocks admission, so every placement and eviction decision is KAI's.
Priority classes are `low` (40), `medium` (70) and `high` (1000); KAI treats 100 and above as non-preemptible.

## Admission rule

A workload is admitted when the dry run places it into free capacity.
It may be admitted with evictions only once its rendered PodGroup's preemption delay (`PREEMPTION_DELAY`, counted from the worker Workload's creation) has passed.
The verdict (`FitsFree`, `FitsWithEviction`, or `NoFit` with a reason) is shown in the admission check message.
Pending workloads are evaluated again every 5 seconds.
Each pass evaluates every pending workload in one KAI cycle, together with the workloads the advisor already admitted whose PodGroup doesn't exist yet, so a burst of workloads is never admitted onto the same free capacity.

## Running it

```sh
hack/kueue-demo/setup.sh                       # builds KAI from this checkout; KAI_VERSION=vX.Y.Z installs a release
hack/kueue-demo/demo.sh fragmentation
hack/kueue-demo/demo.sh eviction               # FREE_AFTER=never shows an admission with evictions
hack/kueue-demo/demo.sh mode baseline          # rerun a scenario without the KAI check to compare
hack/kueue-demo/demo.sh status
```

Clean up with `kind delete clusters manager worker1 worker2`.

### On existing clusters

`setup-existing.sh` targets clusters that already run KAI, Kueue, fake GPUs and a MultiKueue manager, with one `<cluster>.kubeconfig` per cluster in `KUBECONFIG_DIR`.
It builds KAI and the placement advisor from this checkout, pushes them to `IMAGE_REPO`, upgrades KAI on the workers, and deploys the advisor with the flags of each worker's own scheduler.
`demo.sh` takes the clusters' names, namespace, queues and priority classes from the environment:

```sh
export KUBECONFIG_DIR=~/multikueue MANAGER=kueue-main WORKERS="worker0 worker1" \
  NAMESPACE=default LOCAL_QUEUE=user-queue KAI_QUEUE=kueue-demo \
  LOW=train MEDIUM=build-preemptible HIGH=build GPU_NODE_SELECTOR=run.ai/simulated-gpu-node-pool=nodepool-0
IMAGE_REPO=ghcr.io/<user>/kai-scheduler hack/kueue-demo/setup-existing.sh
hack/kueue-demo/demo.sh mode kai
hack/kueue-demo/demo.sh eviction
```

Demo jobs request 100m CPU: on a ClusterQueue that covers only CPU, a workload without a CPU request gets no flavor, and Kueue then skips its admission checks, MultiKueue included.

## Scenarios

**fragmentation.**
`worker1` has 4 free GPUs on each node and `worker2` has 8 free GPUs on one node.
Kueue sees 8 free GPUs on both, but an 8-GPU pod fits only on `worker2`.
With the KAI check the job lands on `worker2`.
In baseline mode the first worker to reserve quota wins, so the job can land on `worker1` and stay Pending.

**eviction.**
`worker1` is full of `low` jobs, and `worker2` is full of non-preemptible jobs, one of which finishes after `FREE_AFTER` (30s).
With the KAI check and a 60s preemption delay, the job waits and lands on `worker2` when capacity frees up, without evicting anything.
With `FREE_AFTER=never`, it is admitted on `worker1` with evictions once the delay passes.
In baseline mode it can land on `worker1` and evict a `low` job immediately.

## Limitations

- Only batch Jobs; the gang size comes from the `kai.scheduler/batch-min-member` annotation on the pod template.
- The preemption delay applies only to the dry run; the real PodGroup is created without one.
- MultiKueue's orchestrated preemption gates have no effect here: with pass-through quota, Kueue never needs to preempt.
- Which worker takes the evictions is not chosen: the first worker whose delay passes wins.
