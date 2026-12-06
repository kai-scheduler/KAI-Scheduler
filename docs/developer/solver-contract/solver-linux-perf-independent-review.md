<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Independent Linux performance source review

Reviewed source: `b5b33af2` on `codex/solver-performance-uncapped`.
This review is independent source inspection; no benchmark or CPU/GC trace was
run by this reviewer. The reported Linux amd64 regression remains a live issue;
source inspection alone cannot attribute its magnitude.

## Common-path costs

The 500-node min-runtime fixture contains 4,000 running and 4,000 pending
single-GPU jobs. These costs can recur for each eligible pending solve:

- `JobSolver.SolveWithResult` constructs the initial victim queue and eagerly
  clones its entire heap/tree before any scenario. `JobsOrderByQueues.Clone`
  preserves exact heap layout and isolates bookkeeping correctly, but copies all
  eligible leaf items and creates queue nodes, heaps, and ordering closures even
  if the first one-task victim succeeds and quality scoring never starts.
- `evaluateScenarios` eagerly clones its feasible-node map into
  `refinementNodes`, including on the same first-success unit path. Fingerprints
  are already deferred until failures, and quality scoring until multi-victim
  plans; the node-map snapshot could follow those consumers. It must be taken
  before successful simulation grows the shared feasible-node map. Failure paths
  restore added map entries in `byPodSolver.solve`.
- `VictimBundleGenerator.fillPool` constructs and scans a `remaining` slice even
  with no recorded victims. Its `selected` map is needed only when `more` is true.
  Moving that work into the branches that use it preserves batch selection.
- The unit fast path still constructs canonical emitted-scenario keys and
  initializes fresh accumulated filters. The filter constructor scans cluster
  nodes; this is retained validation, and must not be deleted based on a scalar
  capacity check alone.

These are candidates for CPU/allocation attribution, not measured root causes.
The original queue construction and many retained simulation costs also exist
on main; compare differential profiles rather than total profile percentages.

## Correctness boundaries for optimization

1. Preserve the initial heap layout, eligibility, ancestor `needsReorder` flags,
   parent links, and victim pop history. Rebuilding from a map can change tied
   victim order; a fresh factory is not automatically an exact frozen reference.
2. Keep search queue membership and bookkeeping independent of the frozen rank
   queue. Shared live job/session pointers are safe only while ranks are consumed
   in restored pre-search state, before the scored simulation.
3. A unit fast candidate may fail predicates or policy. Preserve its residual
   queue and resume bounded alternatives, then retained fallback coverage.
4. Recorded victims and peeled elastic residuals must retain task identities,
   original atomic partitions, and prerequisite closure. Avoiding copies must
   not let a residual gang core bypass previously removed surplus batches.
5. Keep independent accumulated-filter instances for independent bundles. Their
   caches assume monotonically increasing victims within one scenario family.
6. Node maps used by fingerprints and replay must represent the original
   feasible set plus recorded victims, before speculative victim nodes are added.
7. Preserve original admission/resize acceptance, final-effect scoring,
   lexicographic rank quality, budget minimum allowance, and statement ownership
   and rollback. Performance is not permission to weaken those checks.

## Validation status

No production source changed and no heavy tests ran during the parent's Linux
benchmark collection. A final proposed fix still requires independent diff
review, targeted adversarial checks, and interleaved Linux measurements. The
current source review does not certify a future patch or performance outcome.

## Proposed deferred-clone unit peek design

The proposed optimization retains the frozen initial queue but offers its next
job through `PeekNextJob`, implemented with the same `traverseToLeaf` as
`PopNextJob` followed by leaf `Peek`. This is a sound way to avoid a full mutable
clone when the very first valid one-task victim succeeds. Traversal may normalize
`needsReorder` heaps; it does not remove leaf membership, append pop history, or
alter policy inputs. A later clone copies that normalized layout and still pops
the same first job. Retained `GetTasksToEvict`, unit capacity, independent filters,
policy validation and simulation must all remain in the path.

Required implementation conditions:

- The peek callback is one-use for the entire `SolveWithResult` invocation, shared
  by every context/probe/generator, reset on the next solve.
- Disable peek after any mutable queue request as well as after frozen-rank
  consumption. It replaces only the first queue request, never a later request
  that previously constructed a fresh policy queue.
- Require one pending task, no recorded victims, exactly one task in the peeked
  job, and retained eviction selection of one task with no residual batch.
- Normal initialization after rejected simulation preserves already-emitted
  keys. Its existing fast-candidate branch checks those keys and resumes pool
  construction when that candidate is a duplicate. Returning nil for the
  duplicate would incorrectly terminate the generator and lose fallback.
- Failed simulation restores live policy state before subsequent traversal.
  Custom generators continue to receive independent mutable queues.

Useful adversarial checks include peek-then-clone order versus direct-pop order
in hierarchical victim queues with reorder flags and pop history; rejected unit
simulation followed by a successful later bundle/fallback; ineligible first
peek (elastic/multiple tasks); multi-probe/generator reuse; and a second solve on
the same solver. This is a design review, pending review of the actual patch.

## Actual patch source review

Reviewed the uncommitted production peek patch, including the subsequent
`preserveVictimsQueue` correction. The initial patch could drain the frozen
queue for a custom complex scenario before the first mutable queue request;
that later request would then clone an empty queue. The correction snapshots
that first mutable queue before rank consumption, preserving its exact heap
layout, and disables peek. A dedicated adversarial regression test covers a
custom generator emitting a multi-victim plan without requesting a queue,
policy rejection, and a later generator requesting the complete initial stream.

The deferred feasible-node clone is safe on ordinary failed simulations because
`byPodSolver.solve` removes the newly added victim nodes before post-failure
fingerprinting. The quality path clones before a successful simulation can keep
its added nodes. This review assumes successful ordinary rollback, as required
by the existing contract; it does not reinterpret exceptional undo failure.

New reviewer-owned tests are in
`actions/utils/job_order_by_queue_peek_adversarial_test.go` and
`actions/common/solvers/unit_victim_adversarial_test.go` under `pkg/scheduler`.
They cover hierarchical tied queue order and history, rejected-unit continuation,
fallback and deduplication, one-use callback/reset, and custom-generator rank
drain. The execution results below were collected after isolated benchmark timings ended.

## Executed adversarial checks and negative controls

After the parent finished the six interleaved local timing pairs, the reviewer
ran the new tests. Both packages passed, including 20 repetitions:

```sh
GOCACHE=/private/tmp/kai-contract-go-cache go test \
  ./pkg/scheduler/actions/utils ./pkg/scheduler/actions/common/solvers \
  -run 'TestPeekVictimPreserves|TestBorrowedUnit' -count=20
```

The repeated run reported utils 0.967s and solvers 1.181s. The common-success
check performs a real successful solve, checks zero mutable queue requests, one
original discovery, no quality snapshot, and an unconsumed frozen queue, then
discards and verifies restored pending/victim status.

Four independently applied Go overlays produced the intended assertion failures;
none changed the production working-tree files:

| Overlay | Expected observed failure |
| --- | --- |
| Consuming `PeekNextJob` using `PopNextJob` | Hierarchical repeated peek/traversal mismatch |
| Disable `peekUnitVictim` | Successful unit requests one mutable queue instead of zero |
| Skip `preserveVictimsQueue` before rank drain | Later custom generator receives queue length zero instead of two |
| Exact `b5b33af2` version of `victim_search.go` | Successful unit requests one mutable queue instead of zero |

The last control overlays only the prepatch generator component while retaining
the new callback plumbing so the new tests compile. It demonstrates the common
success regression check distinguishes the original ordinary generator path; it
is not a full prepatch-tree test run. The rank-preservation control demonstrates
the actual correctness defect identified during patch review.

Overlay JSON, substituted sources, and full failure logs are in
`/private/tmp/kai-unit-peek-review-controls/`. Run any overlay with:

```sh
GOCACHE=/private/tmp/kai-contract-go-cache go test \
  -overlay /private/tmp/kai-unit-peek-review-controls/OVERLAY.json \
  ./pkg/scheduler/actions/common/solvers -run TEST_NAME -count=1
```

For `consuming-peek.json`, select the utils package and
`TestPeekVictimPreserves`. For `no-unit-peek.json` and
`prepatch-victim-search.json`, select
`TestBorrowedUnitSuccessfulSolveNeverRequestsMutableQueue`. For
`no-rank-preservation.json`, select
`TestBorrowedUnitCustomComplexPlanPreservesFirstMutableQueue`.

An earlier default-cache retry encountered a sandbox denial writing the user's
Go build cache; it was rerun successfully with the writable cache above. That
setup error was not counted as a negative control. No benchmark result is
asserted by this reviewer; runtime/GC attribution remains with the parent run.

## Benchmark process-history review

Fresh-process interleaving does not reproduce the full CI execution context.
`make benchmark` invokes `go test -bench=. -benchmem -count=6 -run=^$` across
action packages. Within the reclaim integration package, the target comes after
all LargeJobs sizes and the earlier ManySingleGPU full-cycle benchmarks.

Concrete source findings:

- `test_utils/test_utils_builder.go:83` initializes an ants scoring pool for every
  built session. `reclaim_benchmark_test.go:121-145` and `:204-212` create sessions
  inside their benchmark loops but only call `ctrl.Finish`, without closing the
  session or releasing that pool. `framework/session.go:499-514` shows explicit
  `Release` is normally responsible for shutdown.
- The pinned ants v2.12.0 `newPool` starts `purgeStaleWorkers` and `ticktock`.
  Their loops terminate on pool release/cancellation, not merely when idle
  workers expire. Each abandoned pool therefore leaves two maintenance
  goroutines and their tickers for the remaining process lifetime. This can
  accumulate across preceding functions and `-count=6` repeats.
- `test_utils/test_utils.go:429-437` starts three resource informers using
  `context.Background().Done()`, a nil stop channel. No cancellation exists in
  this helper. These informer/reflector/processor goroutines also outlive their
  benchmark iteration; session pool release alone would not stop them.
- gomock v0.6.0 `NewController(b)` registers a benchmark cleanup closure that
  retains its controller until the benchmark invocation ends. `Finish` marks it
  finished and checks expectations; it does not clear the expected/exhausted
  call sets. This adds within-invocation retention when `b.Loop` performs more
  than one iteration. It does not by itself prove cross-function retention.

The relevant framework, fixture builder, mock helper, benchmark loop, and module
version files are identical in `git diff f02caaa0 b5b33af2`. These are existing
harness lifetime issues shared by main and the candidate, not evidence of a new
solver leak or a demonstrated explanation for the reported 54.52% regression.
They make process history a material dimension that fresh-process samples leave
untested, including the possibility of different earlier iteration counts.

No new JobSolver-to-global retention root was identified. Reclaim creates a
solver locally in `attemptToReclaimForSpecificJob`; its extra rank/quality state
points to the session, but the session and statement have no identified reverse
pointer to that solver. The scoring task submitted to ants captures
session/task/nodes/scores, not JobSolver, generator, rank queue, or quality state.
The new solution-validator closure references the solver only through the local
`byPodSolver`, not a registered session callback. Therefore keeping a session or
pool alive is not alone evidence that every solver snapshot remains live.

No additional timing or heavyweight test was run for this process-history
review. Attribution requires measurements under the actual same-process cohort
or explicit lifetime diagnostics; the existing source findings do not quantify
CPU, GC or heap impact and do not establish why the candidate would regress
relative to main.

## Temporary cleanup-ablation generator

`make_linux_cleanup_overlay.py` generates the same teardown-only substitutions
for a main or PR snapshot. It validates exact original snippets, emits Go
replacement files and overlay JSON, and maps an identical supplied post-run
`TestMain` diagnostic into the package. SHA256 metadata records original source,
replacement text, and the post-run diagnostic. No source checkout is edited.

The overlay uses real `framework.CloseSession` outside benchmark timers before
the unchanged timed `ctrl.Finish`. Only the exact teardown expectations are
added: one status call per job when actions are configured and one worker wait.
Existing bind/evict/pipeline expectations, fixtures, action order, and workload
assertions remain unchanged. Informer stop and `Shutdown` run through reporter
cleanup per benchmark invocation. The generator uses a `Cleanup` type assertion
because gomock's static `TestHelper` interface does not expose that method.

Exact source transformations against `f02caaa0` and `3574634c` produced identical
replacement text. Missing `Finish`, unexpected additional context use, and an
already-applied overlay were rejected. Python syntax and generation were checked;
Go compile/run validation is deferred until the parent's active timings finish.

This ablation closes scoring pools per iteration and the three owned informers
per invocation. Fake-session plugin initialization does not populate the
framework's plugin-close registry, so `CloseSession` cannot invoke every plugin's
`OnSessionClose` in this fixture. A separately owned DRA resource-slice tracker
has its own `Stop` API and is not closed by stopping the shared informer factory;
the package's default DRA flag is false. Thus the experiment tests the named
lifetime paths, without claiming every possible test-fixture root is eliminated.
