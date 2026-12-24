<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Assigned-node reclaim

[Issue #2590](https://github.com/kai-scheduler/KAI-Scheduler/issues/2590) extends
[soft node assignment](https://github.com/kai-scheduler/KAI-Scheduler/pull/2508)
with an optional generator in the [reclaim portfolio](reclaim-generator-portfolio-design.md).

A queue may own two 8-GPU nodes occupied by other queues. Finding 16 suitable
victims among thousands of jobs can be expensive. Scoring helps place pods
only after the solver has found candidate victims.

## Configuration

Enable the following plugins in order alongside the existing scheduler plugins.
The assigned-node generator is off by default. The optional example budget
leaves time for the general generators when the job budget permits.

```yaml
tiers:
- plugins:
  - name: nodeassignment
    arguments:
      labelKey: kai.scheduler/assigned-queue
  - name: sg-assignednodereclaim
  - name: sg-nodelocalgreedy
  - name: sg-multinodegang
scenarioSearchBudgets:
  maxGeneratorSearchDuration:
    AssignedNodeReclaim: 100ms
```

## Search

The node assignment plugin indexes valid leaf queues during label validation
and registers a single lookup callback with the session. Without a provider,
the assigned-node pass is skipped. For a queue with assigned nodes, the first pass
discovers jobs from active pods on those nodes. The ordinary reclaim filter,
queue ordering and scenario validator still apply. Candidate discovery is
cached per pending job, with a fresh mutable queue for each probe.

The pass reuses MultiNodeGang. Eligible elastic pods on assigned nodes come
first within a pod set. Semi-preemptible jobs retain the original task order
to protect their core. Each candidate batch must touch an assigned node and
stays intact across nodes. Placement can use all feasible nodes.

Selecting a batch does not require selecting earlier batches from the same job.
For example, an 8-GPU request can skip an earlier 1-GPU victim on another node.
Before simulation, JobSolver checks the selected and previously recorded victims
together. If eviction would leave a previously healthy job below its gang
minimum, `addVictimsLeftStale` adds the remaining allocated pods to the scenario.

If the next legal batch misses the assignment, the pass stops considering that
job. This can miss choices in nested subgroups. The general generators can
still search the full cluster within the remaining budget. When most nodes
are assigned, the extra pass may provide little benefit.

## Evaluation

Compare sparse and full assignments with identical workloads and job budgets.
The benchmark times reclaim and verifies both pending pods were pipelined.

```sh
go test ./pkg/scheduler/actions/integration_tests/reclaim -run '^$' \
  -bench '^BenchmarkAssignedNodesReclaim$' -benchtime=1x -count=3
```
