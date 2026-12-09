// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

'use strict';

// Human-readable description of each chart, keyed by CHART_CONFIGS id.
// Source of truth for behavior: test/e2e/scale/.
(function exposeTestInfo(root, factory) {
  const api = factory();
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  root.ScaleTestInfo = api;
})(typeof globalThis !== 'undefined' ? globalThis : window, function createTestInfoApi() {
  const COMMON_SERVICES = ['scheduler', 'binder', 'pod-grouper', 'pod-group-controller', 'queue-controller'];
  const PODGROUP_SERVICES = ['scheduler', 'binder', 'pod-group-controller', 'queue-controller'];

  const SETUP = {
    title: 'About these tests',
    paragraphs: [
      'Every run installs KAI Scheduler built from the tested commit on a small real Kubernetes cluster (5 nodes) and simulates the GPU nodes with KWOK (virtual nodes) plus the fake-gpu-operator (8 GPUs per node). The scheduler, binder and controllers run for real; only the nodes and pod execution are simulated.',
      'The suite runs daily at several scales, selected by the kwok_node_count run metadata: 500, 1000 and 2000 simulated nodes. Runs with a different node count, or different service resources, are plotted as separate lines.',
      'PodGroup latency uses the scheduler\'s last-start-timestamp annotation, which has 1-second resolution, so fast PodGroups cluster at whole seconds. Runner and scheduler clocks may differ slightly; negative values are reported as 0. Fractions and research tests report their own percentiles; NCCL is temporarily disabled.',
      'Durations are observed from outside the cluster by polling every 10 seconds, so values have roughly ±10s resolution.',
    ],
    reproduce: [
      'Install KAI Scheduler on a cluster, then run ./hack/setup-scale-test-env.sh (KWOK, kwok-operator, fake-gpu-operator, Prometheus, tuned scheduler and binder config).',
      'Run: NODE_COUNT=500 ginkgo -v ./test/e2e/scale/ (use --focus to run a single test).',
      'Results are written to kwok_scale_test.json. See docs/developer/scale-tests.md for details.',
    ],
  };

  const INFO = {
    'fill-cluster': {
      checks: 'Raw scheduling and binding throughput: how long it takes to place a cluster full of single-GPU jobs.',
      services: COMMON_SERVICES,
      flow: [
        'Fill the cluster with filler jobs, then scale up the KWOK node pool (keeps fair share stable).',
        'Create one single-GPU Job per GPU (nodes × 8; 4000 at 500 nodes).',
        'Wait for every pod to exist, then wait for every pod to be scheduled.',
      ],
      variants: [
        'Scheduler disabled during job creation: the scheduler is turned off while jobs are created, and the clock starts when it is turned back on.',
        'Scheduler running while submitting jobs: the clock starts at the first job creation, so it also includes job arrival.',
      ],
      timing: 'Scheduler enabled (or first job created) until the last pod is scheduled.',
      latency: "PodGroup latency (dashed p95 and dotted p50 lines on the graph; podgroup_latency_p50/p95/max_seconds in the point tooltip): when the scheduler is disabled during submission, from scheduler enabled; when it is running, from each PodGroup's creation. The end is the scheduler's first allocation decision for the PodGroup (last-start-timestamp annotation). scheduler_startup_seconds is the part spent waiting for the scheduler to come back up.",
    },
    'fill-cluster-pending': {
      checks: 'Whether a backlog of unschedulable pods slows down scheduling of schedulable ones.',
      services: COMMON_SERVICES,
      flow: [
        'Create 400 single-GPU jobs in a queue with zero GPU quota, so they stay pending.',
        'Run the same fill-cluster flow as "Fill Cluster with Single-GPU Jobs" (scheduler disabled during creation).',
      ],
      timing: 'Scheduler enabled until the last pod is scheduled.',
      latency: "PodGroup latency (dashed p95 and dotted p50 lines on the graph; podgroup_latency_p50/p95/max_seconds in the point tooltip): scheduler enabled until each PodGroup's first allocation decision, taken from the scheduler's last-start-timestamp annotation. scheduler_startup_seconds is the part of that spent waiting for the scheduler to come back up.",
    },
    'topology-preferred': {
      checks: 'Allocation latency of one very large gang with a preferred rack-level topology constraint.',
      services: PODGROUP_SERVICES.concat('pod-grouper'),
      flow: [
        'Build a 3-level topology (zone, block, rack) on KWOK nodes; the node count is rounded up to a power of two (at least 512).',
        'Disable the scheduler and create one distributed job with 512 pods (2 GPUs each).',
        'Enable the scheduler and wait for all pods to be scheduled.',
      ],
      timing: 'Scheduler enabled until the last pod is scheduled.',
      latency: 'Not reported: only one PodGroup is scheduled, so there is no distribution to summarize.',
    },
    'topology-none': {
      checks: 'Baseline for the preferred-topology test: the same gang without any topology constraint.',
      services: PODGROUP_SERVICES.concat('pod-grouper'),
      flow: [
        'Same topology cluster and the same 512-pod job, without a topology constraint.',
        'Enable the scheduler and wait for all pods to be scheduled.',
      ],
      timing: 'Scheduler enabled until the last pod is scheduled.',
      latency: 'Not reported: only one PodGroup is scheduled, so there is no distribution to summarize.',
    },
    'unschedulable-delay': {
      checks: 'How quickly the scheduler gives up on a gang that cannot be satisfied through reclaim.',
      services: COMMON_SERVICES,
      flow: [
        'Fill the cluster, then set the test queue quota so that the last pod of a 10-pod job (8 GPUs per pod) can never be reclaimed.',
        'Create the job and wait for its PodGroup to get the UnschedulableOnNodePool condition.',
        'Repeat 10 times and average.',
      ],
      timing: 'Mean over 10 samples of (condition transition time − PodGroup creation time).',
      latency: 'Per-sample p50/p95 (dashed p95 and dotted p50 lines on the graph; sample_latency_p50/p95_seconds in the point tooltip) are computed over the same 10 samples as the mean.',
    },
    'reclaim-large-job': {
      checks: 'Reclaim of a whole large gang from running victims in another queue.',
      services: COMMON_SERVICES,
      flow: [
        'Fill the cluster with jobs from a queue that is over its quota.',
        'Submit one distributed job of full-node pods from a queue that is under quota.',
        'Wait until all of its pods are running.',
      ],
      variants: [
        'Single-GPU victims: the gang has nodes/2 pods (250 at 500 nodes).',
        'Full-node victims: the gang has one pod per node (500 at 500 nodes).',
        'Both variants report under the same name, so check the pod count in the tooltip.',
      ],
      timing: 'PodGroup creation until the latest pod PodScheduled transition.',
      latency: 'Not reported: only one PodGroup is scheduled, so there is no distribution to summarize.',
    },
    'reclaim-single-gpu': {
      checks: 'Steady-state reclaim latency for small jobs when the cluster is full.',
      services: COMMON_SERVICES,
      flow: [
        'Fill the cluster with single-GPU victims.',
        'Create one single-GPU job at a time from an under-quota queue and wait for it to be scheduled.',
        'Repeat 10 times and average.',
      ],
      timing: 'Mean over 10 samples of (job created → job scheduled). A mean hides outliers.',
      latency: 'Per-sample p50/p95 (dashed p95 and dotted p50 lines on the graph; sample_latency_p50/p95_seconds in the point tooltip) are computed over the same 10 samples as the mean.',
    },
    'reclaim-all-single-gpu': {
      checks: 'Mass reclaim throughput: every GPU in the cluster is reclaimed from one queue by another.',
      services: COMMON_SERVICES,
      flow: [
        'Fill the cluster with single-GPU jobs from the victim queue and wait for them to run.',
        'With the scheduler disabled, create one single-GPU job per GPU from the reclaimer queue.',
        'Enable the scheduler and wait for all reclaimer pods to be scheduled.',
      ],
      timing: 'Scheduler enabled until the last reclaimer pod is scheduled.',
      latency: "PodGroup latency (dashed p95 and dotted p50 lines on the graph; podgroup_latency_p50/p95/max_seconds in the point tooltip): scheduler enabled until each PodGroup's first allocation decision, taken from the scheduler's last-start-timestamp annotation. scheduler_startup_seconds is the part of that spent waiting for the scheduler to come back up.",
    },
    'reclaim-distributed': {
      checks: 'Reclaim for many multi-node gangs, where each gang needs several victims evicted at once.',
      services: COMMON_SERVICES,
      flow: [
        'Fill the cluster with single-GPU victims.',
        'Create nodes/10 distributed jobs of 10 pods each (5 GPUs per pod) from the reclaimer queue.',
        'Enable the scheduler and wait for all pods to be scheduled.',
      ],
      timing: 'Scheduler enabled until the last pod is scheduled.',
      latency: "PodGroup latency (dashed p95 and dotted p50 lines on the graph; podgroup_latency_p50/p95/max_seconds in the point tooltip): scheduler enabled until each PodGroup's first allocation decision, taken from the scheduler's last-start-timestamp annotation. scheduler_startup_seconds is the part of that spent waiting for the scheduler to come back up.",
    },
    consolidation: {
      checks: 'Consolidation: moving running pods to free whole nodes so that larger jobs fit.',
      services: COMMON_SERVICES,
      flow: [
        'Delete the victim jobs from every node, leaving the cluster fragmented.',
        'Raise max-consolidation-preemptees (consolidation is disabled in the default scale setup).',
        'Create distributed jobs of 10 pods that need one more GPU per pod than the previous test (6 GPUs).',
        'Enable the scheduler and wait for all pods to be scheduled.',
      ],
      timing: 'Scheduler enabled until the last pod is scheduled.',
      latency: "PodGroup latency (dashed p95 and dotted p50 lines on the graph; podgroup_latency_p50/p95/max_seconds in the point tooltip): scheduler enabled until each PodGroup's first allocation decision, taken from the scheduler's last-start-timestamp annotation. scheduler_startup_seconds is the part of that spent waiting for the scheduler to come back up. Measured over the new distributed jobs, not the ones that were moved.",
    },
    'nccl-empty-cluster': {
      checks: 'Sustained burst load with job churn: gangs of many sizes complete and free nodes for the next ones.',
      services: COMMON_SERVICES,
      flow: [
        'Install a KWOK stage that completes pods 20–40 seconds after they start.',
        'Submit 90 full-node gangs for each size 1, 2, 4 … 256 (about 46k pods at 500 nodes).',
        'Wait until all pods complete or nothing is pending (4 hour cap).',
      ],
      timing: 'Start of submission until completion.',
      notes: 'Temporarily disabled in the daily runs; only historical data is shown.',
    },
    'inference-allocation': {
      checks: 'Scheduling of many disaggregated-inference workloads that use subgroups and topology constraints.',
      services: PODGROUP_SERVICES,
      flow: [
        'Create nodes/8 inference PodGroups with the scheduler disabled. Each has 8 pods: 2 prefill (full node, required same rack), 4 decode (4 GPUs each, preferred same block), 2 frontend (CPU only). Each deployment must fit in one zone.',
        'Enable the scheduler and wait for all pods to be scheduled.',
        'Verify placement: one zone per deployment, one rack for prefill pods.',
      ],
      timing: 'Scheduler enabled until the last pod is scheduled.',
      latency: "PodGroup latency (dashed p95 and dotted p50 lines on the graph; podgroup_latency_p50/p95/max_seconds in the point tooltip): scheduler enabled until each PodGroup's first allocation decision, taken from the scheduler's last-start-timestamp annotation. scheduler_startup_seconds is the part of that spent waiting for the scheduler to come back up.",
      notes: 'decode_block_spread_by_deployment shows how many blocks each deployment\'s decode pods span.',
    },
    'inference-reclaim': {
      checks: 'Reclaiming topology-constrained capacity for one inference workload when the cluster is full of others.',
      services: PODGROUP_SERVICES,
      flow: [
        'Start from a cluster full of inference deployments in a victim queue.',
        'Submit one new deployment from a queue that is under quota.',
        'Wait for it to schedule, verify its placement, and verify the victims released enough GPUs.',
      ],
      timing: 'Submission until the last pod of the new deployment is scheduled.',
      latency: 'Not reported: only one PodGroup is scheduled, so there is no distribution to summarize.',
    },
    'hero-job-reclaim': {
      checks: 'Reclaim for a huge gang that must land entirely inside a single topology zone.',
      services: COMMON_SERVICES,
      flow: [
        'Fill the topology cluster with single-GPU jobs.',
        'Submit one distributed job with one full-node pod per node of a zone (half the cluster), with a required zone constraint.',
        'Verify all pods are in one zone and enough victim GPUs were reclaimed.',
      ],
      timing: 'Submission until the last pod is scheduled.',
      latency: 'Not reported: only one PodGroup is scheduled, so there is no distribution to summarize.',
    },
    'elastic-job-reclaim': {
      checks: 'Reclaim that shrinks an elastic job down to its minimum member count instead of evicting it entirely.',
      services: PODGROUP_SERVICES,
      flow: [
        'Create a victim PodGroup of one full-node pod per node, with minMember = half of them, and wait for it to run.',
        'Create the other half of the nodes as independent full-node reclaimer jobs.',
        'Wait for the reclaimers to schedule and verify the victim keeps exactly minMember pods.',
      ],
      timing: 'Reclaimer creation until the last reclaimer pod is scheduled.',
      latency: "PodGroup latency (dashed p95 and dotted p50 lines on the graph; podgroup_latency_p50/p95/max_seconds in the point tooltip): each PodGroup's creation until the scheduler's first allocation decision for it (last-start-timestamp annotation). Measured over the reclaimer jobs, not the elastic victim.",
    },
    'fractions-saturation-allocation': {
      checks: 'Scheduler decision speed when two queues pack fractional-GPU pods (1/2 and 1/8 of a GPU) until the cluster is full.',
      services: COMMON_SERVICES.concat('resource-reservation'),
      flow: [
        'Switch the GPU sharing mode to NvFractions and stamp the KWOK nodes with the GPU memory label and Ready condition the scheduler expects.',
        'Create two equal-priority queues, each owning half of the GPUs: one requests 0.5 GPU per pod, the other 0.125. With the scheduler disabled, create exactly enough pods to fill the cluster (in batches that back off if the API server throttles).',
        'Enable the scheduler and wait until every pod is either allocated (has a BindRequest) or unschedulable, and every allocated pod is bound.',
        'Verify no GPU is over-committed and that reservation pods match the GPU groups in use.',
      ],
      timing: 'Scheduler enabled until the last BindRequest is created, i.e. the last allocation decision.',
      notes: 'Simulation: a KWOK stage stands in for the reservation container. Real NvFractions needs its own operator (kai-scheduler/gpu-fractioning). Utilization below 100% is allowed and reported.',
    },
    'fractions-saturation-scheduling': {
      checks: 'How far binding lags behind allocation in the same mixed-fraction saturation run.',
      services: COMMON_SERVICES.concat('resource-reservation'),
      flow: [
        'Same run as "Mixed Fraction Saturation: Allocation Time".',
        'Binding creates reservation pods and updates GPU groups, so it can trail the scheduler\'s decisions.',
      ],
      timing: 'Last pod scheduled minus last allocation decision (never below zero). Per-pod bind lag p50/p95/max is in the tooltip.',
    },
    'research-decision-p95': {
      checks: 'How fast the scheduler reaches a first decision (allocated or unschedulable) for a heterogeneous, oversubscribed mix of research workloads.',
      services: PODGROUP_SERVICES,
      flow: [
        'Create a pool of CPU-only KWOK nodes (nodes/5, 64 CPUs each) next to the GPU nodes, and nodes/125 equal-priority queues (at least 4).',
        'With the scheduler disabled, create 36 PodGroups spread over the queues: 12 GPU experiments, 12 hierarchical RL pipelines (GPU trainer plus a rollout of GPU generators and CPU environments) and 12 CPU-only preprocessing jobs, each sized at 5–10% of the relevant capacity.',
        'Together they request about 150% of GPU and CPU capacity, so some workloads must end up unschedulable.',
        'Enable the scheduler and wait until every workload has a decision. Verify gangs are all-or-nothing and CPU pods run only on the CPU pool.',
      ],
      timing: 'Scheduler enabled until each workload\'s first decision (all pods have BindRequests, or the PodGroup becomes unschedulable); this chart shows the 95th percentile over workloads.',
      notes: 'All workloads arrive in one burst and none complete.',
    },
    'research-decision-max': {
      checks: 'The slowest first decision in the same mixed research workload run: the tail latency of the burst.',
      services: PODGROUP_SERVICES,
      flow: [
        'Same run as "Research Workloads: p95 Decision Latency".',
      ],
      timing: 'Scheduler enabled until the last workload receives its first decision (maximum over workloads).',
    },
  };

  return { SETUP, INFO };
});
