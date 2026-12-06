<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Initial validation and rewrite acceptance plan

Historical record for the initial prose/scalar-checker work. The user-approved
decisions in [decisions.md](decisions.md), specification v0.2, and the executable
[TLA+ validation record](tlc-validation.md) supersede the proposed choices below.
Initial benchmark/test results remain evidence for the pinned baseline.

Baseline: `80fdef6373cedf3cec052b2942b8da82bce576db` (upstream main fetched
2026-12-05). Worktree: `/private/tmp/kai-solver-contract`, branch
`codex/solver-contract`. The user's original main checkout was not switched or
edited. No solvers, API types, CRDs or runtime behavior were intentionally changed.

## Specification checks

Two reviewers were started with `fork_turns=none`, with only the pinned checkout
and a self-contained task. The independent derivation was written before its author
read any specification draft. The adversarial reviewer first collected independent
test counterexamples, then reviewed the draft and checker. A third context-isolated
agent implemented the checker and its tests. See their checked-in reports.

Reconciled findings:

- Replace “all Pending pods” with the next legal admission batch.
- Define recursive direct-child subgroup minima and separate Used from ActiveAllocated.
- Keep victim batches intact across nodes while allowing elastic partial jobs.
- Distinguish actual evictions, restored victims, and future reservations.
- Scope rollback to scheduling state managed by statements; diagnostics can change.
- Treat failure as search Unknown, not a proof of infeasibility.
- Preserve cooperative budgets and the minimum-job floor, not a hard action deadline.
- Correct node identity wording to the current name-keyed snapshot interface.
- Limit the checker to its explicit scalar/flat-group projection. Device, hierarchy,
  policy and full operation-ledger checks remain acceptance dependencies.
- Do not infer a current defect from the stale anchor-test failure comment: both
  anchor and control tests pass on the pinned baseline.

## Result checker checks

See [checker.md](checker.md) for the executable API, supported input model,
mutation cases, bounded exhaustive comparison, live adapter and exact limitations.
The live adapter also asserts victims are Releasing before removing their load
from its projection; restored victims require a richer reservation model. The
checker is independent of search code; the fixture adapter necessarily reads
actual solver state. Explicit eligibility/allowlists/batches are trusted inputs,
so their derivation must be audited for a future general adapter.

## Existing scheduler harness checks

Passed:

```sh
go test ./pkg/scheduler/actions/common/solvers/... \
  ./pkg/scheduler/plugins/nodelocalgreedy/... \
  ./pkg/scheduler/plugins/multinodegang/... \
  ./pkg/scheduler/actions/reclaim/... \
  ./pkg/scheduler/actions/integration_tests/reclaim/...
```

The initial full run completed successfully; integration reclaim took 49.812s,
reclaim action 16.756s (packages ran concurrently). These are test durations,
not benchmark performance. Independent targeted subgroup, solver result,
anchor-victim and budget tests also passed; reviewer commands are in their reports.

## E2e harness check

E2e source was inspected as evidence. Compile-only checks passed using `go test -run '^$'`
for `test/e2e/suites/reclaim`, `allocate/...`, and `numa`; this does not run Ginkgo
cluster specs. No cluster e2e result is claimed. Before accepting a rewrite, run
those suites against a dedicated KAI installation with matching Kubernetes/DRA
capabilities, including relevant nightly releasing-affinity/host-port/DRA tests.
Do not point an e2e run at an unrelated active cluster.

## Benchmark checks

One-iteration smoke measurements, Go 1.26.10, darwin/arm64, Apple M3 Pro.
These include fixture/session construction as implemented in each benchmark.
They are reproducibility evidence, not stable performance thresholds:

| Workload | ns/op | B/op | allocs/op | Other metrics |
|---|---:|---:|---:|---|
| Action unschedulable distributed job, 10 nodes | 119776333 | 14418728 | 163851 | 16 simulated/op; 0 duplicate/op |
| Integration large-job reclaim, 10 nodes | 109219000 | 5364872 | 58866 | Successful large-job workload |
| Integration many single-GPU jobs, 10 nodes | 116034708 | 9354248 | 100109 | 1 full_cycles/op |

Commands:

```sh
go test ./pkg/scheduler/actions/reclaim -run '^$' \
  -bench '^BenchmarkReclaimUnschedulableDistributedJob_10Node$' \
  -benchtime=1x -benchmem -count=1
go test ./pkg/scheduler/actions/integration_tests/reclaim -run '^$' \
  -bench '^(BenchmarkReclaimLargeJobs_10Node|BenchmarkReclaimManySingleGPUJobsFullCycle_10Node)$' \
  -benchtime=1x -benchmem -count=1
```

Larger 50–1000-node, anti-affinity/topology, missing-PVC, runtime-protection and
500-node retained-heap families were inspected, not all measured. Their different
timing boundaries and flags are described in adversarial-review.md. In particular,
a full-cycle benchmark includes allocate, consolidation, reclaim, preempt and stale
gang eviction; it cannot establish isolated job-solver latency.

## Repository validation

Ran `make validate LOCALBIN=/Users/dlifshitz/Documents/Projects/KAI-Scheduler/bin`.
Manifest generation, license generation, mock regeneration, `go fmt ./...` and
`go vet ./...` completed. All generated tracked files match the pinned baseline.
The Docker-based `golangci-lint:v2.11.3` step failed because no Docker daemon was
available; therefore the exact `make validate` command is not reported as passing.

A first sandboxed attempt had also failed accessing the Go cache and truncated
one redirected RBAC output. The complete generation retry restored it; no generated
file was hand edited. A benchmark retry with cache access passed as well.

Local fallback lint passed with zero issues:

```sh
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.11.4 run -v -c .golangci.yaml
```

It uses cached golangci-lint v2.11.4,
a patch version newer than the Docker-pinned tool; it does not substitute a claim
that the exact Docker CI environment passed. `git diff --check` passed.

Additional full tests passed for `api/podgroup_info/...`, `plugins/proportion/reclaimable/...`,
`plugins/minruntime/...`, `actions/common/...` (including checker and live adapter),
and `framework/...`, with `-count=1`.

## Gates for a future solver rewrite

1. Pin this baseline and preserve all existing correctness tests initially. Add
   result adapters to actual JobSolver outputs for both built-in generators,
   custom registration order and their fallback combinations. Capture before
   solve and immediately after the returned statement, before later actions mutate
   the session. Validate Commit and Discard as separate lifecycle paths.
2. Generalize the certificate only with independently justified semantics. Include
   required batch UIDs, subgroup tree, protected core identities, victim batch
   membership, source/destination reservations, accepted device/claim placement,
   full node ledgers, hierarchy accounting and operation trace. Avoid constructing
   expected eligibility solely by copying the new solver's own answers.
3. For the reduced finite domain, enumerate all legal assignments and indivisible
   victim selections to classify Found/NotFound, compare quality measures, and
   check invariant soundness. Extend bounded universes with heterogeneous resource
   dimensions, existing group members and multi-node victim gangs. Report missed
   feasible cases separately from invalid returned solutions. Do not extrapolate
   a bounded check to a proof for arbitrary GPU/DRA configurations.
4. Run full action integration coverage (including allocate/preempt/consolidation
   consumers), policy tests, subgroup tests and the dedicated e2e suites. Add
   failure-injection tests for rejected validators, late failed placement,
   device/NUMA/claim rollback and partial external Commit errors. Resolve G-BOOL
   before claiming a uniform bool/statement equivalence.
5. Categorize every changed exact-node/victim fixture expectation. Required
   topology and configured priority must hold; alternative ties need an explicit
   justification and invariant check. Do not weaken expectations just to make a
   replacement pass. Search-internal probe/dedup tests can be replaced by tests of
   equivalent result/configuration contracts when their algorithm disappears.
6. Measure identical baseline/rewrite workloads and flags on the same idle host,
   alternating order, at least 10 samples per workload with `-benchmem` and a
   calibrated benchtime. Include successful/unsuccessful search, different gang
   sizes, 10/100/500/1000 nodes, protected runtime and missing-PVC early failures.
   Record solved-job/task counts, victims, moves/reservations and scenario counts
   beside runtime/bytes/allocations. Faster failure caused by reduced coverage is
   not automatically an improvement.
7. Proposed performance review trigger (G-PERF, not inherited main policy): investigate
   a repeatable >10% regression in median ns/op or B/op, or >20% at the slow tail
   of per-run samples. A benchmark ns/op sample is an aggregate, not per-job p95;
   instrument per-job latency separately for latency percentiles. Choose final
   workload-specific tolerances after stable baseline measurements. Never trade
   hard correctness or fairness protections for a performance score.
8. Run `make validate` after all new source/tests and generated outputs settle.
   A theorem proving step may later discharge selected Accept obligations, but
   the present deliverable is a finite-state mathematical contract with bounded
   executable checks, not a machine-checked proof of the production algorithm.
