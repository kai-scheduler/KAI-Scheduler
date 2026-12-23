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

## Final committed production review: 4c597ea3

Reviewed the exact production diff in commit
`4c597ea3b23c008f52645660fdb1d807a6557765` and both new Go test files. The reviewed
working-tree versions match the committed production and test files exactly.
No remaining actionable correctness or solution-quality findings were identified.

- The initial feasible-node map is aliased only until quality refinement is
  needed. Failed simulation, validator rejection, and post-update error results
  remove speculative victim-node additions before failed-plan fingerprinting.
  The eviction-error path returns before adding nodes. A scored path clones its
  original feasible-node set before simulation can retain successful additions.
  Hint success returns immediately to its caller, so its local grown map cannot
  contaminate a later scenario fingerprint. Exceptional undo failures retain
  their existing recovery semantics and are not claimed clean.
- The unit peek runs the same hierarchy traversal as the first queue pop and
  performs only pending heap reorders. Membership and victim history remain
  intact. The one-use callback is shared across the solve and disabled on a
  mutable queue request or rank preservation; normal exit restores the original
  factory and clears both callbacks. Reusing the solver resets per-solve state.
- Before frozen ranks are drained, the custom-generator case preserves an
  unrequested first mutable queue with an exact heap clone. Later requests
  receive that saved queue rather than cloning the consumed rank queue.
- The optimized candidate still requires one pending task, no recorded victims,
  a one-task original job, and retained eviction selection with no residual.
  It retains local capacity screening, fresh accumulated filters, original
  policy, final allocation acceptance, simulation, and statement ownership.
  Failed candidates resume the ordinary independent-bundle and fallback stream
  with emitted-key deduplication. No scoring criterion, elastic prerequisite,
  atomic batch rule, or rollback implementation changed in this commit.
- The tests meaningfully cover queue-order/history equivalence, rejection and
  restoration, continuation into fallback, no duplicate borrowed victim,
  callback lifetime, solver reuse, the custom-generator drain regression, and
  actual unit success without mutable-queue creation. The previously executed
  20-repeat tests and overlay controls apply to these exact committed files.

The parent reports full targeted package tests, 237 quality comparisons, and
`make validate` passing for this commit. Those broader runs are parent-provided
validation, not independently rerun here. This final source review makes no
claim about the cause of the original 54.52% result or the outcome of ongoing
same-process native cleanup-ablation controls.

## Independent history-parser correction review

Reviewed the correction to `run_linux_min_runtime_history.py` against the actual
native artifact
`/private/tmp/kai-linux-perf-20261206/native-history-first/history-profiles-round-1-main.log`.
Benchmark names can precede GC traces on one line while the numerical benchmark
result arrives later without its name. Retaining one pending benchmark identity
until its numeric result is therefore necessary; the previous single-line regex
missed legitimate repeated rows.

Independent replay of the corrected parser recovered exactly 72 rows: all twelve
registered benchmarks six times each, in the original process order. The target
six durations were 34.100226704, 33.999558959, 34.280898536, 36.913635072,
35.758494575 and 35.312171631 seconds. These are one correlated, instrumented
main-only history block, not a comparative timing result.

Normalizing a benchmark-name prefix immediately before a `gc` trace recovers
1,029 GC records, compared with 969 without normalization. An independent regex
scan of the raw log found IDs exactly 1 through 1,029, with no gaps or duplicates;
the parsed cycle IDs matched that scan exactly. The post-run diagnostic reports
`Memory.NumGC == 1029`, providing an independent runtime count check.

Seven malformed-log controls were rejected: missing final numeric result,
additional orphan numeric result, explicit FAIL combined with PASS, missing
required metric, missing benchmark name, duplicated metric unit, and invalid
numeric metric. The parser also requires all twelve expected names and exact
history order. No actionable blocker was found for the corrected history runner.
Only Python/log replay ran; no Go or benchmark workload changed in this review.

## Independent separate-stream capture review

A subsequent cleanup block exposed byte-level stdout/stderr collisions, beyond
the earlier whole-line interruption case. The updated history runner now passes
separate regular files as subprocess stdout and stderr. It parses benchmark rows
only from stdout and GC traces only from stderr, and records both file paths and
SHA256 hashes, including in the failure-finalization path. This removes the
shared descriptor causing corruption rather than attempting to reconstruct
arbitrary mixed writes. No actionable blocker was found in this capture change.

Executed a deterministic concurrent-writer plumbing smoke through the actual
updated history runner main: two Python threads use barriers to insert the
partial stderr bytes `gc ` between each benchmark's stdout name and numeric
result, then complete the stderr GC line after stdout has written its result.
Both synthetic process blocks recovered all 72 benchmark rows and all 1,029 GC
cycles with contiguous IDs, and emitted both log hashes. Running the identical
writer with the previous `stderr=STDOUT` configuration produced an intentionally
merged log that the parser rejected with `malformed benchmark result: gc 1...`.

Smoke artifacts are in `/private/tmp/kai-history-split-capture-smoke/`. The driver
mocked the host OS gate and affinity query only to exercise native subprocess
capture on this Mac; its executables were explicitly synthetic Python writers,
not Go benchmarks. The generated synthetic durations are not performance data.
No production or Go changes were made. This review does not replace the required
complete native four-way history rerun under the corrected capture method.

## Fresh capture and workflow overlay follow-up

Reviewed the corresponding separate stdout/stderr change in the fresh-process
runner. A second actual-main synthetic smoke recovered its single benchmark row,
all 1,029 stderr GC cycles, and stdout/stderr/profile hashes in both synthetic
blocks under the same deterministic concurrent partial-write pattern. The first
smoke attempt correctly rejected a synthetic row missing `full_cycles/op`; adding
that required field completed the intended plumbing check. Synthetic profile
files contain explicit placeholders and are not real CPU/heap evidence.

Reviewed the workflow's four-way history overlay wiring. Both original snapshots
receive the identical post-run diagnostic and full-size outcome audit. Cleanup
JSON merges those same two mappings while retaining its benchmark/mock-helper
substitutions. Four outcome audits run as separate untimed processes after the
profiled histories. The audit verifies all 8,000 job statuses, exactly 4,000
releasing and 4,000 pipelined tasks, original victim nodes, eight of each per node,
and the expected GPU ledger; permissive MaxTimes expectations alone cannot
substitute for these checks.

All seven workflow shell run blocks passed `bash -n`; all three embedded Python
heredocs passed AST parsing, including the overlay-merge heredoc nested inside
the shell loop. No actionable blocker was found in the current fresh capture or
workflow wiring. This was source/plumbing validation, not execution of the
native four-block experiment or its Go outcome audits.

## Elastic reclaim/preemption e2e expectation review

The parent supplied concrete failure evidence from run 47690684478: the
requesting 2-GPU pod had scheduled successfully, and the first victim-count wait
failed in each of the two elastic specs (reclaim line 90 and preempt line 100 at
the failing revision). Final state preserved both original 1-GPU pods of one
elastic job and removed the other elastic job: victim distribution 2/0. The old
checks required 1/1. GitHub CLI network access failed in this review environment;
these exact remote log observations are parent-provided, not independently
fetched by this reviewer.

The fixture creates two ordinary preemptible jobs, two pods each, minimum one.
Retained `GetTasksToEvict` first offers elastic surplus, then permits full core
eviction for ordinary preemptible jobs. Whole core removal is not prohibited:
proportion accounts core resources as a group and checks queue boundaries;
minimum-runtime validation protects only configured/protected jobs. Here taking
two GPUs leaves the victim reclaim queue at its deserved two GPUs. The accepted
quality objective prioritizes fewer disrupted jobs before pod count or frozen
victim rank: one disrupted job/two actual evictions beats two disrupted jobs/two
evictions. Which equally eligible whole job wins is not a fixed identity rule.

This is not a new borrowed-unit trigger: both original victim jobs contain two
pods, so the unit peek guard rejects them. The selected-plan ranking and elastic
batch closure already existed before the unit optimization. No production
correctness change was made in response to these two e2e failures.

With the parent's authorization, updated only
`test/e2e/suites/reclaim/reclaim_elastic_specs.go` and
`test/e2e/suites/preempt/preempt_elastic_specs.go`. Both retain the requesting
pod's Scheduled admission check. Before admission, the test records all four
original victim UIDs and nodes. One eventual list snapshot must contain exactly
two original, same-node, Running, nonterminating victims, with per-job counts
2/0 or 0/2. This requires the agreed quality improvement and rejects 1/1,
over-eviction, replacements and relocation. Neither test hardcodes the victim
job identity or adds application-readiness requirements. Test titles remain
unchanged.

Compile-only validation passed:

```sh
GOCACHE=/private/tmp/kai-contract-go-cache go test \
  ./test/e2e/suites/reclaim ./test/e2e/suites/preempt -run '^$' -count=1
```

No cluster e2e ran in this reviewer environment; the next CI run must validate
the stronger live assertions. No new runtime or regression-cause inference is
made from these e2e expectation corrections.

## Historical elastic e2e evidence

The parent additionally fetched the same two failing spec titles from the
preoptimization revision `41da86ae` (production solver `b5b33af2`), CI run
47682434741: reclaim job 146187987235 at 18:20:28 and preempt job 146187987310 at
18:22:20. This establishes the two old distribution assertions already failed
before `4c597ea3` introduced the borrowed-unit optimization. These remote log
observations are parent-provided evidence. Together with the two-task victim
guard and retained policy analysis above, they distinguish the old quality
expectation mismatch from a new fast-path correctness regression.

## Final canonical native history evidence review

Independently checked the completed artifact under
`/private/tmp/kai-linux-perf-20261206/native-history-split/`, from native run
47690684470, job 146212226255. All four process blocks report completion. Both
stdout and stderr hashes match each block's metadata. Re-parsing recovered
exactly 288 rows total (72 per block), identical to recorded samples; all target
medians recomputed exactly. GC IDs are contiguous within every stderr file and
counts equal post-run `Memory.NumGC`.

| Variant | Target median seconds | Whole-process GC cycles | Post-run goroutines |
| --- | ---: | ---: | ---: |
| main | 30.703992874 | 1048 | 4118 |
| original 357 | 30.346084924 | 941 | 4815 |
| original 357 with cleanup | 30.062792386 | 1315 | 3 |
| main with cleanup | 29.890140722 | 1415 | 3 |

The original 357/main target median comparison is -1.1657%; with cleanup the
357/main comparison is +0.5776%. These are diagnostic medians from one
instrumented process block per variant, with six correlated benchmark repeats
inside each. They are not six independent process trials, an unprofiled timing
cohort, or a significance test. Cleanup eliminates the observed excess post-run
goroutines under this benchmark configuration. GC cycle counts increase in the
cleanup variants; fewer goroutines must not be presented as fewer collections or
as proof of the original differential runtime cause.

All four separately launched full-size outcome audit logs contain explicit test
PASS and no FAIL. Each reports 4,000 solver starts, 4,000 releasing victims,
4,000 pipelined replacements, 500 nodes with eight of each, GPU ledger 0/0/16,
and original victim nodes preserved. These are cold, untimed processes. They
confirm full work for the explicit audit scenario on all four binaries, but do
not instrument or prove the outcome of every history-warmed timed iteration.

No historical 54.52% runtime regression was reproduced or causally explained by
this evidence. The production optimization's allocation savings and measured
runtime parity are separate conclusions; the evidence does not support saying
that a demonstrated 54.52% runtime cause was fixed. No further Go/workflow change
or benchmark was performed in this final independent review.
