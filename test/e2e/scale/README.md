<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# KWOK scale Jobs

The scale runner starts a controller in the test process. Set
`KAI_SCALE_JOB_CONTROLLER=native` on the runner to use the Kubernetes Job
controller instead. The local controller requires the API server to retain
`Job.spec.managedBy` (enabled on the Kubernetes 1.34 scale clusters).

| Workload | Required behavior |
| --- | --- |
| Single-GPU fill, pending background and elastic reclaimers | Create one Pod per Job. Keep the queue, resource requests, KWOK placement and batch labels. |
| Distributed allocation, topology, unschedulable and reclaim tests | Create the fixed parallelism from the API-defaulted template. Real Job owners preserve the Job UID, gang size and topology metadata used by KAI's podgrouper. |
| Reclaim and consolidation | Replace deleted Pods for live Jobs. Stop after Job deletion and let Kubernetes garbage-collect dependents. |
| Direct Pods, explicit PodGroups, real-node fillers and the runner itself | Leave their existing lifecycle unchanged. |

Every run labels its Jobs and Pod templates. Two filtered watches track Job
creation and Pod deletion. A bounded worker pool creates one Pod per slot
through a separate client (200 QPS, burst 300). The runner still submits Jobs
at its original rate. The controller keeps one name per slot across
create retries. After eviction it assigns a fresh name so a surviving
BindRequest for the deleted Pod cannot be matched to its replacement.
Repeated deletion events for an older name are ignored.

This is a test workload generator for fixed-size Jobs. It does not write Job
status, add tracking finalizers, handle indexed or suspended Jobs, implement
completion or backoff policies, or change parallelism after submission.
The tests observe Pods and PodGroups directly. The optional NCCL scenario
observes Pod completion through a KWOK stage.

For comparisons, use the same base, node counts, service settings and workload
mix. The live fill includes Job submission and Pod creation. The pre-created
fill starts timing when KAI is re-enabled. Single-GPU and elastic reclaim
include Job submission, while the hero test starts at the first reclaim Pod.
