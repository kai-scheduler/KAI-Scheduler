# Scale tests: per-PodGroup latency percentiles

Stacked on #2900 (dashboard explainability). KAI repo only.

## Intent

Scale tests report one number per test (usually "time until the last pod is scheduled"). The PodGroup, not the pod, is
KAI's unit of scheduling, so a reviewer comparing runs needs to know how long a *typical* and a *slow* PodGroup waited,
not only how long the whole batch took. Add p50 and p95 PodGroup scheduling latency to every test where more than one
PodGroup is scheduled, and explain them on the dashboard.

Scheduler-cycle (session) latency is out of scope: it is tied to vertical scaling and the session metrics are gauges.

## Goals

- `podgroups`, `podgroup_latency_p50_seconds`, `podgroup_latency_p95_seconds`, `podgroup_latency_max_seconds` written
  into `details` of every applicable test result.
- Two references so cold start does not hide real scheduling spread: `scheduler_startup_seconds` where the test
  disables and re-enables the scheduler.
- History is not split: existing lines on the dashboard stay continuous across the first run with the new fields.
- The dashboard shows the new fields (tooltip already shows all `details`) and the per-test panel explains them,
  including which tests do not have them and why.

## Non-goals / anti-goals

- No scheduler, API or runai-engine change. The result JSON passes new `details` fields through untouched.
- No Prometheus dependency in the tests.
- No throughput metric (derivable from existing fields for fixed-size tests), no synthetic failure counts.
- No change to existing result fields or test names. Anything that changes an existing value or splits a chart line is
  a failure even if the new fields are correct.
- Fractions and research tests already report their own p50/p95 and are not touched.

## What exists (verified)

- The scheduler's allocate action stamps the PodGroup annotation `kai.scheduler/last-start-timestamp` (RFC3339, 1s
  resolution, constant `LastStartTimeStamp` in `kai-scheduler/api`) when a PodGroup is allocated and it was not
  already running. The annotation is overwritten on a later restart of the same PodGroup.
- The pod grouper creates the PodGroups for plain Jobs; tests that build PodGroups directly already hold them.
- `percentile()` exists in `test/e2e/scale/kwok_fraction_scenarios.go`.
- Tests that disable the scheduler already take `startTime := time.Now()` right before `EnableScheduler`.
  `EnableScheduler` returns when the scheduler pod emits its Running event, so `startTime` includes operator
  reconcile, pod start and cache sync.
- The scheduler also exports histogram `pod_group_time_to_first_allocation_seconds` (per queue, exponential buckets
  from 1s, first allocation only). Not used here; see follow-ups.

## Design

One small file, `test/e2e/scale/podgroup_latency.go`:

- `podGroupLatencyDetails(podGroups []v2alpha2.PodGroup, reference func(pg) time.Time) map[string]interface{}`:
  for each PodGroup with a parseable `last-start-timestamp`, latency = max(stamp - reference, 0). Returns the four
  fields above (see "Calls made after review" for when the stamps are complete).
- Reference is chosen per test:
  - Scheduler disabled during creation: the `startTime` the test already takes (same for every PodGroup).
  - Scheduler running during submission: each PodGroup's own `creationTimestamp` (its own wait).
- Tests that disable the scheduler also take `schedulerReadyAt` right after `EnableScheduler` returns and report
  `scheduler_startup_seconds = schedulerReadyAt - startTime`. Percentiles stay measured from `startTime`, so they are
  continuous with existing total durations; startup is reported next to them.
- PodGroups are listed by namespace of the test queue and the queue label (plain Jobs) or the batch label (tests that
  create PodGroups directly), with a single List call at the end of the existing wait.
- Merge the fields into the existing `details` map before `writeTestResults`, so there is still one result per test.

Per test:

| Test (result name) | Measured | Reference |
|---|---|---|
| Fill Cluster with single GPU Jobs; with 400 pending tasks | yes | `startTime` (scheduler disabled) |
| Fill Cluster ... scheduler is running while submitting jobs | yes | each PodGroup `creationTimestamp` |
| Reclaim N single GPU Jobs | yes | `startTime` |
| Multi Node Reclaim for distributed jobs | yes | `startTime` |
| Consolidation to run multiple distributed jobs | yes | `startTime` |
| Disaggregated inference allocation | yes | `startTime` |
| Elastic distributed job reclaim | yes | each PodGroup `creationTimestamp` (reclaimers created while scheduler runs) |
| Measuring reclaim time for single GPU, Average time to unschedulable | already samples (10) | report p50/p95 of the samples next to the existing mean |
| Allocate with / without preferred topology, Reclaim time for one very large job (both variants), Disaggregated inference reclaim, Zone-constrained hero job reclaim | n/a, one PodGroup | not reported; the per-test panel says so |
| Mixed fractions saturation, Research workloads | already have p50/p95 | unchanged |
| NCCL | temporarily disabled | unchanged |

Dashboard (`docs/scale-tests`):

- Add the new fields to `ignoredSeriesFields` of every applicable test case (shared constant, like
  `SATURATION_DERIVED_FIELDS`) so run-to-run changes do not create new lines.
- Add `podgroup_latency_*` and `scheduler_startup_seconds` explanations to `test-info.js` for the applicable tests, a
  line for the n/a tests, and a note that the annotation has 1s resolution and that clocks of the runner and scheduler
  pods may differ slightly (negatives clamp to 0).
- Tests: extend `test-info.test.js`/`metrics-data.test.js` and add the fields to `example-results.json` so grouping
  across runs with and without them is covered (same line, not split). Go unit test for the helper (percentiles,
  clamping, missing annotation).

## Approaches considered

1. **Read the PodGroup annotation (chosen).** Exact, scheduler-side decision time, no pod lookups, no extra
   infrastructure, one List per test.
2. Group pods by `pod-group-name` and take the last `PodScheduled` time. Works without the annotation but measures
   bind time, duplicates the pod grouper's grouping and gives 1s-resolution times already; rejected.
3. Query `pod_group_time_to_first_allocation_seconds` from Prometheus. Real histogram but coarse buckets, first
   allocation only (misses reclaimers that were previously running), and needs query access from the runner; kept as a
   follow-up, not a replacement.
4. Add a "scheduled at" condition to the PodGroup API. Heavier (separate API module, scheduler change) and the
   annotation already carries the information.

## Constraints and risks

- Annotation overwritten on restart: only PodGroups of the measured queue are read, after they first run, so
  victims' restarts are not included. Builder should confirm no measured PodGroup is allocated twice during a test.
- 1s timestamp resolution makes fast PodGroups cluster at whole seconds.
- 2000-node runs list tens of thousands of PodGroups once per test; fine for a single List, but do not poll it.
- If most PodGroups lack the annotation (older scheduler), the fields are omitted rather than written as zero.

## Calls made after review (marked as author's calls)

- **Stamp may lag the pod wait.** The annotation is written asynchronously by the scheduler's status updater, so a
  single List right after the pod wait could miss the slowest PodGroups and bias p95/max low. Instead, wait (bounded,
  2 minutes) until every PodGroup of the measured queue/batch is stamped, then List once. If it times out, log it and
  omit the latency fields for that test; never write numbers computed from a partial set. `podgroups` is the number of
  measured PodGroups and equals the expected count whenever the fields are written.
- **Meaning is "time to first allocation decision".** For gangs (`minMember` = parallelism, all distributed jobs here)
  that is full allocation. The measured PodGroups are always the new workloads, never victims: the elastic test
  measures its 250 independent reclaimer jobs (not the elastic victim), and consolidation measures the new distributed
  jobs, not the moved ones. The panel states this definition. No measured PodGroup is allocated twice.
- **Sample-based tests use their own names.** "Measuring reclaim time for single GPU" and "Average time to
  unschedulable for distributed job" keep their per-sample durations (the existing mean is computed from the same
  values and does not change) and add `samples`, `sample_latency_p50_seconds`, `sample_latency_p95_seconds`. They do
  not reuse `podgroup_latency_*`, because their values are submit-to-scheduled / PodGroup-to-unschedulable, not the
  annotation latency. Add the new names to their `ignoredSeriesFields` too.
- **Reference `startTime`** is the value the shared fill helper already returns (the one taken before
  `EnableScheduler` when the scheduler is disabled during creation, or at first creation when it is not). Victim
  PodGroups are excluded because only the measured queue's PodGroups are listed; the 400 background pending jobs live
  in a different queue and are excluded too.
- **Clock skew:** negatives clamp to 0 in the result; the helper logs the unclamped minimum so a skewed run is
  diagnosable. No separate result field.

## Left to the builder

Exact PodGroup list selectors per test, helper signature details, the shape of the shared Go test constants, and the
wording of the dashboard text.

## Follow-ups (not this PR)

- runai-engine: query `pod_group_time_to_first_allocation_seconds` and resource peaks at the end of a run and add
  them to the wrapped metadata; scheduler-cycle histogram (scheduler change) once vertical scaling is in scope.
- Overlay p95 as a second line on the duration charts.
