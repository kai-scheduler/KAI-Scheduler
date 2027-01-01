<!--
Copyright 2027 NVIDIA CORPORATION
SPDX-License-Identifier: Apache-2.0
-->

# Late Gang Members

*Status: Proposed*

Related issues: [#1209](https://github.com/kai-scheduler/KAI-Scheduler/issues/1209), [#2271](https://github.com/kai-scheduler/KAI-Scheduler/issues/2271)

## Table of Contents

- [Summary](#summary)
- [Motivation](#motivation)
- [Goals](#goals)
- [Non-Goals](#non-goals)
- [Design](#design)
- [Example](#example)
- [Backward Compatibility](#backward-compatibility)
- [Alternatives Considered](#alternatives-considered)
- [Measurements](#measurements)
- [Risks and Known Limitations](#risks-and-known-limitations)
- [Test Plan](#test-plan)
- [Open Questions](#open-questions)
- [References](#references)

## Summary

Some gangs get a part of their pods only after the other part runs, for example the launcher of a JobSet with `dependsOn`. The scheduler cannot see the launcher when it places the gang. Two such gangs in the same queue can start and then wait for each other, in the case of JobSets for ever, with all their GPUs allocated.

Proposal: the PodGroup says what the launcher needs, and the scheduler puts a virtual pod in its place until the real one exists. The gang starts only when the launcher fits too, and from then on KAI keeps its room until it is created. [Risks](#risks-and-known-limitations) lists the cases where this room can still be lost.

## Motivation

[#2303](https://github.com/kai-scheduler/KAI-Scheduler/pull/2303) made JobSets with `dependsOn` schedulable. The root `minSubGroup` is the number of replicatedJobs without `dependsOn`, unless `kai.scheduler/batch-min-member` overrides it, so workers start and a gated launcher is not counted. `docs/batch/README.md` lists workers plus a gated launcher under "What works", and says that the later pods have no all-or-nothing guarantee.

One such JobSet works. Two can block each other:

1. Each gang is workers plus a launcher. The workers of both fit on the node, and one whole gang fits. The workers of both and a launcher do not fit.
2. KAI starts the workers of both gangs, because no launcher pod exists. This needs the workers of the second gang to start before the launcher of the first one is created, so it is more likely the longer the workers need to become ready.
3. JobSet creates both launchers. Neither fits. Both wait for room that only the other gang can free.

Nothing ends this. Both gangs are in the same queue with the same priority, so preemption and reclaim find no victim. Stale gang eviction does not act, because `minSubGroup: 1` is satisfied.

The launcher can be as big as a worker. The DeepSpeed runtime that Kubeflow Trainer ships sets [`runLauncherAsNode: true`](https://github.com/kubeflow/trainer/blob/2b0499cf0627943a1d21a2aa0e405cf69e27036a/manifests/base/runtimes/deepspeed_distributed.yaml), so its launcher is one of the training nodes, and it depends on `node` being `Ready`.

A Kubeflow MPIJob with `launcherCreationPolicy: WaitForWorkersReady` has the same shape outside JobSet. KAI leaves its launcher out of the gang minimum until the launcher pod exists. Two such MPIJobs block each other too. When the launcher is created the minimum rises, so with the default grace period they are not blocked for ever: stale gang eviction removes the workers of both. With a negative grace period, which turns this eviction off, they stay blocked. See [Measurements](#measurements).

Kubernetes has an open issue about the same workload for its own gang scheduling, [kubernetes/kubernetes#142855](https://github.com/kubernetes/kubernetes/issues/142855). It says that workers can hold GPUs while the launcher stays pending, because the capacity of the launcher is not reserved. See [Alternatives Considered](#alternatives-considered).

RayJob has the same shape in its default submission mode, K8sJobMode: the submitter pod is created when the RayCluster is ready. KubeRay refuses this mode when KAI is its batch scheduler, [for this reason](https://github.com/kuberay-project/kuberay/pull/4418).

## Goals

- A JobSet in scope starts only when its launcher, as its template describes it, fits too.
- While all workers run and the launcher is not created yet, KAI does not start another job of the same queue and the same or a lower priority in the launcher's room.
- Stale gang eviction does not remove running workers because their launcher is missing or does not fit.

## Non-Goals

The first version is for the shape of an MPI or DeepSpeed job: workers, and one launcher pod that is created when they are ready. A workload is in scope when all of this is true:

- It is a JobSet. Kubeflow Trainer makes one for a TrainJob.
- Exactly one replicatedJob has `dependsOn`, and it makes one pod (`replicas` and `parallelism` are 1, `completions` is 1 or not set).
- Its `dependsOn` has `status: Ready` and names only replicatedJobs without `dependsOn`.
- `kai.scheduler/batch-min-member` is set nowhere: not on the TrainJob, the JobSet or a replicatedJob.
- The launcher uses no ResourceClaimTemplate.
- The gang is not semi-preemptible, and its PodGroup has SubGroups.

All other JobSets are scheduled as today. Some of them can block in the same way: several late pods, chains, `status: Complete`, and the startup policy `InOrder`.

Also not covered: MPIJob, whose PodGroup has no SubGroups, RayJob, where KubeRay has to change as well, and room for a workload that is not submitted yet, which is the subject of the [Reservation API](https://github.com/kai-scheduler/KAI-Scheduler/pull/2416).

## Design

One optional field on a leaf `SubGroup`, in `github.com/kai-scheduler/api`:

```go
// LatePodTemplate says that the one pod of this SubGroup is created only after other pods of the gang are ready,
// and describes it. Only what matters for scheduling is used.
// +optional
LatePodTemplate *corev1.PodTemplateSpec `json:"latePodTemplate,omitempty"`
```

Rules:

1. The podgrouper sets the field on the SubGroup of the launcher, for a JobSet in scope. `minSubGroup` stays as it is today.
2. In each cycle the snapshot gets a virtual pod for the launcher, as long as the gang has a worker that is pending or active and no launcher pod exists. The scheduler does not see failed pods, so a failed launcher pod does not count as existing. A terminating one does not count either, a succeeded one does. A virtual pod is a pending task made from the template, with the API defaults of a pod, for example requests from limits. It is not checked for ConfigMaps, because the workers may create them.
3. A gang misses a worker when one of its SubGroups other than the launcher has fewer than `minMember` workers that are allocated, binding, bound, running or succeeded. A gang has started when one of its pods, except terminating ones, is allocated, binding, bound or running. Before that, a launcher that has not succeeded, real or virtual, is required in addition to `minSubGroup`, so it is chosen together with the workers or nothing is. After that, `minSubGroup` decides as today and the gang rules ignore the virtual pod.
4. Allocate first places the launchers, real or virtual, of started gangs that miss no worker, the oldest gang first. If a gang misses a worker, its launcher gets no precedence, and the worker is scheduled in the normal order. A launcher that does not fit does not stop the other pods of its gang.
5. The virtual pod itself is never bound and never evicted alone. When the last worker of its gang is evicted, it goes in the same step. No pod event is written for it. If it does not fit, an event on the PodGroup says so.

A placed virtual pod takes room on its node and counts for the queue within the cycle. This is how the room is kept.

Nothing is stored. The virtual pod is made again in each cycle, so a restart needs no recovery.

| Component | Change |
|---|---|
| podgrouper, JobSet plugin and the handler that writes the PodGroup | Rule 1. Copies only the fields of the template that matter for scheduling |
| scheduler, snapshot | Rules 2 and 3, and the resource names that only the template has |
| scheduler, allocate and the choice of victims | Rules 3 to 5 |
| scheduler, statement and status updater | Rule 5 |
| webhook | `latePodTemplate` only on one leaf with `minMember: 1`, and only when the root `minSubGroup` can be met by the other children of the root |

## Example

The PodGroup of a JobSet with two workers and a gated launcher, without the fields that do not change:

```yaml
spec:
  minSubGroup: 1 # as today
  subGroups:
  - name: node
    minSubGroup: 1
  - name: node-replica-0
    parent: node
    minMember: 2
  - name: launcher
    minSubGroup: 1
  - name: launcher-replica-0
    parent: launcher
    minMember: 1
    latePodTemplate: # from the JobSet
      spec:
        containers:
        - name: launcher
          resources:
            requests:
              cpu: "2"
```

## Backward Compatibility

- A JobSet in scope that starts today with room for its workers only will stay pending until its launcher fits too. A JobSet created with `kai.scheduler/batch-min-member`, set to the number of replicatedJobs without `dependsOn`, starts as today.
- Other jobs can wait behind room that is held for a running gang.
- The podgrouper updates existing PodGroups, so for a JobSet in scope that runs during the upgrade, room is held too if its launcher does not exist yet and fits. If it does not fit, running pods of other jobs can be evicted or moved for it. Gangs that already block each other stay blocked.
- The PodGroup CRD has to be upgraded before the podgrouper. An old CRD drops the field, and the podgrouper would then see a difference in each pass and write the PodGroup again. An old scheduler ignores the field. In both cases the gang is scheduled as today.

## Alternatives Considered

- Raise `minSubGroup` from the start. Before the launcher exists, the gang could never start ([#2271](https://github.com/kai-scheduler/KAI-Scheduler/issues/2271)).
- Raise `minSubGroup` when the launcher is created, the stage-aware minimum that `docs/batch/README.md` mentions. KAI raises the gang minimum in this way for MPIJob. It is the smaller change, and with retries the gangs can finish in the end. But it ends a block and does not prevent it: the GPUs are idle for the grace period and the work of the evicted workers is lost. It was tested on two gangs that were already stuck, on v0.22.0, with `kai.scheduler/batch-min-member: "2"` on the JobSets and a new label on their pods, because the podgrouper watches pods. Stale gang eviction removed the workers of both after about a minute, and both JobSets failed (`backoffLimit: 0`).
- Wait for Kubernetes. In [kubernetes/kubernetes#142855](https://github.com/kubernetes/kubernetes/issues/142855), one direction is to declare the members that come later with a pod template and to reserve room for them. A [comment](https://github.com/kubernetes/kubernetes/issues/142855#issuecomment-7874135848) there goes further, with a field `deferredMembers`, virtual pods in the scheduler, and reservations stored in the status. There is no agreed API yet, and it would be for the PodGroup of Kubernetes. This proposal is for the PodGroup of KAI. It has the same idea in a smaller form: one pod, and nothing stored. If Kubernetes agrees on a field, KAI can fill its own from it, as the [Workload API design](../k8s-workload-api/README.md) proposes for gangs. See [Open Questions](#open-questions).
- Check once: use the virtual pod only to start the gang, without the hold and without rule 4. Another job can take the room before the launcher is created. See [Measurements](#measurements).
- A number of resources in the PodGroup, for example `minimumResources`. A maintainer has [argued against it](https://github.com/kuberay-project/kuberay/pull/4418#issuecomment-3847309778): KAI cannot reserve resources for pods that do not exist, and a number would not be enough, because node affinity or fragmentation can still keep the pod from its place. So KAI prefers pods as the way to declare what is needed. This proposal departs from that: it does reserve room for a pod that does not exist. Its answer to the two reasons is the virtual pod, which is made from a pod template and gets a real place on a node, with the same checks for resources, affinity and taints as a pod.
- Real placeholder pods. Apache YuniKorn [does this](https://github.com/apache/yunikorn-site/blob/master/docs/design/gang_scheduling.md): it creates placeholder pods for the members of a gang from its task groups, and real pods replace them later. An autoscaler, ResourceQuota, the queue status and other schedulers would see them, but something has to create and delete them, and the room is open for a moment when the real pod replaces one.
- Reservation objects ([#2416](https://github.com/kai-scheduler/KAI-Scheduler/pull/2416), proposed). In that design the consumer is always in another PodGroup than the holder, and "a hold that counts toward the consuming gang" is out of scope for now. See [Open Questions](#open-questions).
- An annotation instead of a field. It needs no new version of the API module, but the CRD schema cannot check it. The prototype does this.
- Remove `dependsOn` and let the launcher wait for its workers. This works today, but users have to change runtimes that others ship.

## Measurements

"Prototype" is main at 3a68e6b08ea080a0a6a4d95c4c94e163f31a1c97 with a simpler form of these rules. It reads the template from an annotation and applies no defaults to it. After the start the gang rules treat a placed virtual pod like a real one, and a launcher can go before a missing worker. It counts a terminating launcher pod as existing, and checks the virtual pod for ConfigMaps like any pod. It makes a virtual pod when the gang has any pod, also a finished one, and writes no event on the PodGroup. Terminating pods count as started. It also covers more JobSets than the first version would, and needs an environment variable to be on. In the runs below no launcher failed, and no worker had to be replaced in a gang that went on. "Check once" is the same prototype without virtual pods after the start and without rule 4. Its run on kind used an earlier build of the prototype.

On kind with the default settings of the chart, JobSet v0.13.1 and one schedulable worker node with 14 CPUs, about 13 of them free. There was no real GPU: 4 GPUs were patched into the status of the node. Each JobSet has 2 workers (3 CPU, 1 GPU) and a launcher (2 CPU). The issue that the pull request of this document links has the steps and the manifest of the JobSets with a 10 s delay. The workers are ready at once where the table does not say otherwise, and the two jobs of a pair were created right after each other. In the rows about main and the prototype, only the scheduler and the podgrouper were replaced on a v0.22.0 install.

| Case | Result |
|---|---|
| v0.22.0, one JobSet, workers ready after 10 s | done after 35 s |
| v0.22.0, two JobSets without `dependsOn`, workers ready after 10 s | both done after 31 s |
| v0.22.0, two JobSets with `dependsOn` | both stuck, 4 GPUs allocated, watched for 6 minutes. With workers ready after 10 s the same, watched for 2 minutes |
| Main at 3a68e6b08ea080a0a6a4d95c4c94e163f31a1c97 with the prototype built in but switched off, two JobSets with `dependsOn`, workers ready after 10 s | both stuck, 4 GPUs allocated, watched for 3 minutes |
| v0.22.0, two MPIJobs with `WaitForWorkersReady`, workers ready after 10 s | both stuck for about a minute, then the workers of both evicted, both done after 108 s |
| Prototype, check once, two JobSets with `dependsOn` | both done after 33 s |
| Prototype, two JobSets with `dependsOn` | both done after 38 s |
| Prototype, one JobSet whose workers need 40 s to become ready, ten other jobs | launcher runs in the same second that it is created |
| Prototype, workers that need 40 s to become ready, a job with a higher priority needs their room before the launcher is created | both workers evicted in the same second, the JobSet failed (`backoffLimit: 0`) |
| Prototype, the same, but the job needs only the held room | the same |

A simulation ran the real actions of the scheduler, without consolidation, on a simulated clock: one queue, two nodes with 16 CPU and 4 GPUs, 2, 4 or 8 gangs of 2 to 4 workers, launchers created 5 to 59 seconds after the workers run, and one of three loads: no other jobs, short jobs, or jobs that never end. A worker needs 3 CPUs and 1 GPU. A launcher needs 1 CPU in half of the runs, and as much as a worker in the other half. The other jobs need 2 CPUs and no GPU. 180 runs for each version, with the same seeds. All jobs had the same priority, so no evictions are in these numbers.

| | Today | Check once | Prototype |
|---|---|---|---|
| Runs with a gang that starts and never ends | 17 | 2 | 0 |
| The same, where the launcher needs a GPU (90 runs) | 15 | 1 | 0 |
| Gangs that did not finish, of 840 | 79 | 12 | 0 |
| GPU-seconds allocated while a launcher waited for room, mean for each run, only gangs that finished | 1730 | 1086 | 0 |
| Other jobs that never started, of 3960 | 11 | 2 | 0 |
| Wait of the other jobs that started, mean of the 120 runs that had any | 479 s | 385 s | 358 s |

The load is made up. The simulation shows what can happen, not how often it happens in a real cluster. Consolidation was off because the simulation cannot move a running pod.

The hold is not free. Between the start of the workers and the creation of the launcher, room is kept empty. In the simulation workers are ready as soon as they are placed. In a cluster the room is also held while they start. The cost is the delay times the size of the launchers: on average 162 CPU-seconds in a run where the launchers need only CPU, and 486 CPU-seconds and 162 GPU-seconds where they are as big as a worker. In the 120 runs with other jobs, these waited longer with the prototype than today in 23 runs, and less in 57. In 2 of the 12 kinds of load they waited longer on average, 171 s against 90 s, and 13 s against 6 s. In 33 of the 163 runs where all gangs finished today, the last gang ended later, by up to 1004 s.

## Risks and Known Limitations

- If the launcher is never created, its room stays empty as long as the workers run. The same happens when its pod is deleted after it has succeeded.
- Held room can cost the workers. A job with a higher priority in the same queue, or a queue below its fair share, can evict a whole preemptible gang to get only the held room. Today such a job starts beside the gang. Consolidation can also move a worker, because held room is not free.
- Rule 4 goes before the order of queues, their fair share and the priority of other jobs, also for a real launcher pod.
- A launcher pod that is created with scheduling gates ends the virtual pod, and its room is not held until the gates are removed.
- While a worker is being replaced, the new worker goes before the launcher and the launcher's room is not protected.
- The place of a virtual pod is chosen again in each cycle. With several launchers of different sizes or node constraints, one can take the only place where another one fits.
- If the held room is lost, for example with a node, the launcher waits as today, and two such gangs can block each other again.
- A virtual pod that does not fit counts like a pending pod for preemption, reclaim and consolidation. Running pods of other jobs can be evicted or moved for a launcher that does not exist yet.
- Admission can change the real pod, for example with a LimitRange, a RuntimeClass, added tolerations or a webhook. If the virtual pod needs less than the real one, the gang can start and block as today. If it fits on no node, the gang stays pending.
- ResourceQuota and the cluster autoscaler do not see a virtual pod, and a pod of another scheduler can take its room. A gang whose launcher needs a new node can stay pending, where today the pending launcher can bring one.
- Held room does not show in the queue status or its metrics, so time-based fair share does not charge for it.
- Not tested with the prototype: reclaim, consolidation, several queues, topology constraints, DRA, and the replacement of a worker or a launcher.

## Test Plan

- Podgrouper unit tests: the shape in scope, and each one under [Non-Goals](#non-goals).
- Scheduler integration tests: two gangs with room for one and a half, a job that arrives between the start of the workers and the launcher, queue limits, the replacement of a worker or a failed launcher, and the eviction of a gang with a virtual pod.
- One e2e test with two JobSets on one node.

## Open Questions

1. Should the hold be a virtual pod made from the PodGroup, as proposed here, or a Reservation from [#2416](https://github.com/kai-scheduler/KAI-Scheduler/pull/2416)?
2. Should the launcher of a running gang go before jobs with a higher priority (rule 4)?
3. Is the `api` module the right place for the field, and should it be a full pod template or a small type with only the scheduling fields? A full template makes the CRD larger and the CRD must be generated so that the labels and annotations inside the template are kept.
4. Should KAI add its own field now, or wait for the result of [kubernetes/kubernetes#142855](https://github.com/kubernetes/kubernetes/issues/142855)?
5. Which shape should come next: MPIJob, several late pods, `status: Complete`, or `InOrder`?

## References

- [docs/batch/README.md](../../../batch/README.md)
- [Reservation API design](https://github.com/kai-scheduler/KAI-Scheduler/pull/2416)
- [Kubernetes issue on gangs whose pods are created in order](https://github.com/kubernetes/kubernetes/issues/142855)
- [YuniKorn gang scheduling design](https://github.com/apache/yunikorn-site/blob/master/docs/design/gang_scheduling.md)
