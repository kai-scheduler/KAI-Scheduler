<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Job solver and reclaim result contract, version 0.1

Baseline: upstream `main`, commit `80fdef6373cedf3cec052b2942b8da82bce576db`, fetched 2026-12-05.
Status: reviewable acceptance contract for a future rewrite; no solver implementation change.

Read alongside [evidence](evidence.md), [checker](checker.md),
[independent derivation](independent-derivation.md), [adversarial review](adversarial-review.md),
and [validation and rewrite gates](validation.md). Repository paths and symbols below refer to the pinned commit.

## 1. Meaning and strength of this specification

Use first-order predicates over finite snapshots and state transitions. This fits a
result checker and bounded exhaustive reference enumeration without requiring a
second implementation of the search heuristics. The mathematical contract below
is broader than the executable checker. Unimplemented predicates are explicitly
listed in checker.md; a passing checker is not a proof of the entire scheduler.

Labels:

- **H**: hard result correctness requirement supported by source/tests.
- **P**: configured policy or externally visible behavior to preserve unless explicitly changed.
- **I**: implementation observation, not a requirement on a replacement's search strategy.
- **G**: gap, ambiguity, or proposed acceptance criterion; not an established guarantee.

A test establishes only its assertions for its fixture and configuration. Neither
a benchmark's name nor a code comment establishes a universal theorem. This
specification does not assert global optimality, search completeness, starvation
freedom, or atomic Kubernetes commits.

## 2. Objects, state and assumptions

Let `S` contain task identities and status, task-to-node assignments, requested and
accepted resource/device allocations, node resource ledgers, queue hierarchy and
accounting, subgroup trees, plugin state relevant to scheduling, and reservations.
Let `C` contain enabled plugins, comparators, consolidation permission, search
budgets, queue depth, feature gates, and the clock. Task identity is UID, not a
reusable namespace/name; formatted victim names are diagnostic output only.

`j` is the reclaimer/preemptor job. `Nodes` is the cluster node set. `F0` is the
initial feasible-node input; it is a search filter, not the complete predicate for
allowed placement. Recorded and newly selected victims can extend the simulation's
node set. Every resulting placement must still satisfy the enabled predicates.

Assume a coherent single-session snapshot, valid subgroup trees and queue references,
known nodes for allocated tasks, and callbacks honoring their framework contracts.
The rollback claims assume undo operations succeed. `Discard` ignores undo errors;
this specification does not turn that implementation limitation into an unconditional
recovery guarantee.

Define the following semantic functions independently of search:

- `Batch(S,j,C)`: the next ordered admission batch, selected using simulated
  allocation semantics, readiness, subgroup order, and task order.
- `Used(S,p)`: status is Allocated, Pipelined, Binding, Bound, Running, Releasing,
  or StuckInReleasing.
- `ActiveAllocated(S,p)`: Allocated, Pipelined, Binding, Bound, or Running.
- `Fit(S,p,n,C)`: all enabled placement predicates and device/NUMA allocation
  requirements succeed in the appropriate immediate or future-release view.
- `Eligible(S,j,v,C)`: reclaim job-level filter and active/preemptible checks allow
  `v`, and the victim job is in a different leaf queue from `j`.
- `Validate(S,scenario,C)`: conjunction of all enabled reclaim scenario validators,
  using their documented simulation-time accounting and victim classification.
- `Core(S,v,C)`: the minimal satisfying task set used by semi-preemptible policy.

`Batch` is **not all Pending tasks**. In an unsatisfied PodSet it selects the
remaining minimum as one batch (and simulated admission requires that enough
eligible tasks exist). Once satisfied, it selects at most one extra task from that
PodSet. A SubGroupSet below its minimum collects needed unsatisfied ready children;
once satisfied it grows one prioritized child. See `allocation_info.go` and its
mode-specific tests. Victim restoration uses `VictimReallocation`, with different
admission rules; internal probes use `PartialTaskAllocation`.

## 3. Hierarchical gang semantics

For a PodSet `g`:

`Gang(S,g) := |{p in g : Used(S,p)}| >= minAvailable(g)`.

For a SubGroupSet `g` with direct children `children(g)`:

`K(g) := minSubGroup(g)` when specified, otherwise `|children(g)|`.

`Gang(S,g) := |{h in children(g) : Gang(S,h)}| >= K(g)`.

**H-GANG:** a successful ordinary pending-job result must satisfy the original
root tree, not merely a reduced probe tree. Readiness and gang satisfaction are
different predicates. The implementation's gang predicate counts Releasing tasks;
therefore `Gang` does not imply that all required pods currently execute work.
Admission/elastic phase selection also uses active-allocated member counts, which
must not be conflated with `Used`.

**I-PROBE:** internal prefix probes clone the job and lower PodSet minima and
recursive minSubGroup counts to what the clone contains. Their statements are
discarded. Success of such a relaxed probe is not an admissible public result.
A rewrite can use different probes, or none, while preserving final admission.

## 4. Solver input/output and state transition

Actual interface: `SolveWithResult(S,j)` returns
`(solved, statement, victimTaskNames, searchResult)`. The search result contains a
reason and reduced-budget flag; its solution internals are private. A successful
statement already holds speculative changes in the session. The caller owns its
lifecycle and must eventually Commit or Discard it.

A normalized result witness is `(reason, A, E, R, O, S1)`:

- `A`: placements of the selected reclaimer batch;
- `E`: tasks left Releasing by the simulation;
- `R`: victim tasks restored/pipelined, including source and destination nodes;
- `O`: ordered statement operations, with cancelled operations distinguished;
- `S1`: session state after simulation, before commit.

Do not infer `E` from formatted victim names: names can also describe pipelined
victims, and failure returns can contain recorded probe hints.

### 4.1 Successful ordinary pending-job result

**H-ADMIT:** let `B = Batch(S0,j,C)`. Require `B != empty`, the full final selected
batch has been placed, `Gang(S1,root(j))`, and
`|{p in j : Used(S1,p)}| > |{p in j : Used(S0,p)}|`.
This is one admission/growth step, not completion of every pending pod in the job.

**H-FIT:** every placement in `A` or `R` passes `Fit` at its operation boundary.
For each resource dimension `r` and node `n`, future reservations cannot exceed
capacity after the dependencies they rely on release. In a normalized additive
view: `sum demand_r(p) for future occupants on n <= capacity_r(n)`. Each remaining
occupant and reservation is charged once. This scalar inequality is necessary,
not sufficient: per-device fractional memory/compute mode, MIG profiles, DRA claim
sharing and exclusivity, CPU/memory, NUMA zones, host ports, volumes, affinity,
anti-affinity and subgroup topology can independently invalidate it.

**H-RELEASE:** pipelining against terminating tasks reserves future resources;
it does not imply those resources are currently free or pods are bound. Release
sensitive predicates and placements must use the same view. StuckInReleasing must
not be credited as a reliable future release merely because it counts as Used.

**H-IDENTITY:** assignments reference known task UIDs and node names in the coherent snapshot,
have no duplicate task
placements or double resource charges, and cannot silently mutate unrelated jobs.
Victim restoration may change the nodes and statuses of participating victim jobs.

**H-VICTIM:** every newly selected victim is eligible, selected in a permitted
batch (section 5), and the accepted scenario passes `Validate`. Simulation must
successfully place the reclaimer before returning a usable eviction statement.
There is no general requirement that every victim be on a reclaimer destination:
a gang can span nodes, and a restored victim can reserve another victim's source.

**H-VALIDATE:** validator rejection discards all speculative operations for that
scenario and cannot supply a successful statement. Consolidation configuration
changes which restored victims count against policy, as described in section 5.

### 4.2 Formal acceptance predicate and checker refinement

For ordinary pending admission, define a witness's acceptance independently of
how it was found:

`Accept(S0,j,C,W) := BatchNonempty AND FullBatchPlaced AND OriginalGangSatisfied
 AND StrictUsedProgress AND TraceFit AND EligibleVictimBatches
 AND ScenarioValidatorsAccept AND AccountingConserved AND StatementOwned`.

`TraceFit` requires Fit at each placement in the evolving speculative trace;
checking every task against the initial snapshot alone is insufficient for
anti-affinity, shared devices and reservations. `AccountingConserved` requires
that the difference between S0 and S1 is explained by uncancelled statement
operations, including both ends of a moved victim's reservation. Final aggregate
capacity alone cannot establish that property.

The reduced checker is a *projection*, not a proof of Accept: the supplied input
fixes eligibility, node allowlists, scalar demands, a required task set and flat
groups. It proves its certificate predicates only for that input. The caller must
justify the projection and independently validate all omitted predicates. A
passing certificate without those obligations discharged is not evidence of full
scheduler correctness.

### 4.3 Unsuccessful search and statement lifecycle

**H-ROLLBACK:** when the solver returns no statement, assignments, statuses and
resource/reservation accounting modified through speculative statements must equal
their entry values. Internal successful probes must likewise leave that projection
unchanged after discard. This is observational equality of scheduling state, not
byte-for-byte equality of the entire Session: diagnostics, metrics, lazy caches,
fit errors and attempt hooks may change.

**H-DISCARD:** discarding a returned speculative statement restores the same
scheduling-state projection. Checking snapshots must include device/claim/NUMA
ledgers for those features; checking task statuses alone is insufficient.

**P-REASON:** terminal reasons are `solved`, `deadline_exhausted`,
`generators_exhausted`, `no_generator`, `not_attempted`. None of the unsuccessful
reasons means mathematically infeasible. Exhaustion refers to the configured
heuristic portfolio. No selected tasks produces `generators_exhausted` while its
metric is `not_attempted`; a nil victim-queue callback produces `no_generator`.
Configured registrations whose factories return nil can produce
`generators_exhausted` rather than `no_generator`.

**G-BOOL:** the wrapper computes `solved` from original-job gang satisfaction and
strict progress *after* obtaining a successful scenario. It returns that scenario's
statement even if this boolean is false. Therefore do not assert the universal
interface equivalence `!solved <=> statement == nil`. Ordinary reclaim commits only
when `solved` is true, whereas deferred resize consumes the statement directly.
A replacement must explicitly define/resolve this corner and establish lifecycle
ownership; it must never leak a live unsuccessful statement. No production fix is
made here.

**H-COMMIT-BOUNDARY:** proof of speculative success is not proof of external success.
`Statement.Commit` issues operations sequentially, can encounter cache/API errors,
and is not an atomic transaction across Kubernetes objects. Reclaim logs commit
errors. Do not require rollback of already-issued external operations as an
existing guarantee. Future failure-injection tests must specify recovery behavior.

## 5. Reclaim policy and victim semantics

**P-ORDER:** reclaimers are consumed through `JobsOrderByQueues` with pending,
readiness, preemption-delay and configured queue-depth filtering (with a deferred
resize exception). Queue hierarchy ordering precedes the configured job ordering.
Victim ordering uses queue ordering and victim job comparison, not globally sorted
numeric PodGroup priority. A candidate queue is cached per reclaimer, but dynamic
active/preemptible checks are applied when generating its working queues.

**P-CROSS-QUEUE:** reclaim is cross-queue. Intra-queue priority displacement belongs
to preempt. Exclude the same queue even if a priority comparison would allow it.

**P-FAIR:** with proportion enabled, initial CanReclaim requires the reclaimer
queue's allocation plus requested share not to exceed fair share; a
non-preemptible reclaimer additionally stays within deserved non-preemptible share.
Scenario validation operates at corresponding queue-hierarchy levels and applies
the configured reclaim strategy to victim resource batches. It subtracts victim
shares along ancestor paths and validates per-resource saturation boundaries and
non-preemptible deserved limits. Checking only a leaf GPU quota does not implement
this policy. Exact strategy predicates live in `plugins/proportion/reclaimable/strategies`;
they and their fixtures remain acceptance dependencies, not replaceable scalar
approximations. A rewrite changes search, not these enabled policy functions.

The default proportion strategy can be written more precisely. Let `q` and `v`
be the corresponding reclaimer/victim queues at their first differing hierarchy
level; `a`, `d`, `f`, and `l` are allocated, deserved, fair and allocatable share
vectors under that policy, with unlimited values handled symbolically. Let `b`
be the requested batch share and `vrem` the victim queue share before subtracting
the current indivisible resource batch. A victim batch passes the strategy gate
when at least one enabled alternative holds:

- Maintain fair share: `NOT(vrem <= l(v))`.
- Guarantee deserved quota: `a(q) + b <= d(q) AND NOT(vrem <= d(v))`.
- Optional in-quota queue priority: `priority(q) > priority(v) AND a(q)+b <= d(q)`.

All vector inequalities are componentwise; a negated inequality means at least
one component exceeds its boundary. `l` includes the policy's allocatable-share
semantics; do not substitute fair share without accounting for limits. Strategy
eligibility is checked per batch *before* its resource subtraction, permitting a
whole gang to cross a boundary that an individual-pod model would misclassify.
The initial victim filter is an optimization and is not the complete strategy.

After subtracting chosen victim shares along ancestors and adding reclaimer
request share, apply the saturation validator. For each involved CPU/memory/GPU
resource and affected sibling pair, define `rho(a,f) = a/f`; use zero for unlimited
fair share, zero for zero/zero, and positive infinity for positive/zero. Reject
when `rho(reclaimer)>1 AND f(sibling)>0 AND
rho(reclaimer)*saturationMultiplier >= rho(sibling)`. Skip a resource where both
fair shares are unlimited. Non-preemptible reclaimer allocation plus request must
also stay within deserved share at each ancestor. These equations describe the
current policy's checks, not a general fairness theorem; preserve the underlying
policy tests for quantity/sentinel behavior.

**P-BATCH:** victim collection first removes elastic surplus recursively, then an
excess direct member, then (for ordinary preemptible jobs) the remaining gang.
Victim task/subgroup order is reversed relative to allocation order. Batches can
be one elastic task, an entire subgroup, or a whole job. Preserve batch atomicity
across node projections; selecting one node of a gang is not permission to evict
only that node's part. Requeue remaining elastic work when appropriate; a job
producing no victims must not create an endless queue loop.

**P-CORE:** semi-preemptible jobs offer stale non-core members and elastic surplus;
no selected task may belong to `Core`. They do not use the full-gang fallback.
This is stronger than merely leaving a global count of tasks above a minimum.

**P-RUNTIME:** with minimum-runtime enabled, protected ordinary gangs are excluded;
elastic candidates are admitted for scenario-level checking. Removing elastic
surplus can be legal during protection provided affected PodSets retain their
minimum under that policy's count. Do not ban every task of a protected elastic job.
Queue/LCA runtime resolution and clock boundary belong to the input policy.

**P-RESTORE:** virtual allocation considers the reclaimer and victim jobs in the
configured allocation order. A victim successfully restored can remain Pipelined,
possibly on another node. With consolidating reclaim disabled, pipelined victims
participate in validator accounting. With it enabled, validation can exclude those
restored victims, but returned victim summaries still include them. Preserve the
distinction between actual evictions, restoration reservations and candidates.

**G-LOCALITY:** relevance is an operation/dependency property, not the rule
`node(victim) in nodes(reclaimer)`. No universal minimum-victim or shortest-dependency
claim is established here. Only properties evidenced at this pinned SHA are asserted here.

## 6. Reclaim action, resize and budgets

**H-ACTION:** for each considered job, enforce CanReclaim, then invariant
pre-predicate checks before victim simulation. Invoke OnJobSolutionStart before
constructing the solver. Commit only a successful ordinary pending-job result;
failed attempts cannot commit victims. Signatures can skip equivalent/harder jobs
within the action; such a skip is not an infeasibility certificate.

**P-RESIZE:** when deferred-resize preemption is enabled, process pending admission
before that job's deferred resize. Only a secured gang may reclaim for growth.
The stand-in checks room on the resizing task's current node; it never evicts,
rebinds or moves the real resizing task. Restrict victim candidate jobs to those
with active allocations on that node, while respecting whole victim batches that
can span nodes. Already sufficient future room prevents repeated eviction while
victims terminate. Resize success need not increase the real job's active task count.

**P-BUDGET:** searches are cooperatively bounded, not preempted mid-callback.
For finite budgets, at job start use
`jobAllowance = max(minJobSearch, min(actionRemaining, maxJobSearch))`, with zero
maximum meaning unlimited. Generator allowance is the lesser of job remaining
and its nonzero configured cap. The minimum job floor can allow work after action
expiry. Reclaim stops for `deadline_exhausted` or `not_attempted`; it does not stop
solely for `no_generator`. A negative duration or invalid minimum/maximum relation
rejects budget configuration before action work.

**I-SEARCH:** current default portfolio prefers MultiNodeGang for jobs with more
than one total pod and NodeLocalGreedy for a single pod; an explicitly customized
registration order is preserved. Each generator runs its prefix probes and final
probe before fallback. Prefix search uses doubling/binary search and failed-scenario
deduplication; greedy feasibility is not proved monotone. These are compatibility
tests of the current search, not a theorem of optimality or completeness.

NodeLocalGreedy generates node-focused candidates while preserving whole victim
representatives; MultiNodeGang emits expanding subsets of accumulated victim
batches. Both feed the same simulation/validation path. Their internals may be
replaced, but custom plugin registration, enabled policy, result lifecycle and
configuration compatibility must remain deliberate acceptance decisions.

## 7. Comparing valid results and temporal claims

There is no demonstrated universal scalar objective minimized by these solvers.
Do not claim maximum placed jobs, minimum evictions, minimum wasted GPUs, globally
optimal priority, or a constant approximation factor. Report these measurements
separately when comparing a replacement:

`(admitted selected tasks/jobs, evicted tasks/jobs/core tasks, restored tasks,
 reserved resources, cross-node moves, topology preference satisfaction,
 simulations, elapsed time, allocations, bytes)`.

Hard-invalid results lose regardless of score. Enabled fairness/protection policy
is a constraint, not a penalty a fast solver may trade away. Preference order
comes from configured comparators; a proposed lexicographic quality ranking needs
explicit approval before becoming a new policy requirement.

Different valid nodes, device identities, victim sets and operation sequences may
be acceptable when hard invariants and enabled policies hold. Existing fixtures
with exact node/status expectations must be classified: required placement,
configured preference, or incidental tie. Until that audit is complete, retain
those tests as compatibility gates and flag proposed relaxations explicitly.

E2e eventual Running assertions assume recurring scheduler cycles, successful
external operations, actual termination/release, ready nodes, sufficient budget,
and stable eligible demand. A single successful solve promises a speculative
admission/reservation, not a bound on wall-clock startup time. The tests do not
prove unconditional liveness under continuous competing arrivals.

## 8. Unresolved acceptance decisions

1. **G-COMPLETE:** preserve heuristic coverage only, or require completeness for a
   specified finite problem class? The reference checker proves only its explicit
   reduced model. Failure in real search stays Unknown, never Infeasible.
2. **G-QUALITY:** choose tolerances for eviction counts, reservations and admitted
   jobs across fixtures with multiple valid answers. No global optimum guarantee
   is inherited from main.
3. **G-BOOL:** decide the successful-scenario/false-wrapper case and ownership of
   any returned statement. Deferred resize needs its distinct progress criterion.
4. **G-PERF:** proposed repeated-run performance gates are in validation.md;
   benchmark sources establish workloads and metrics, not universal thresholds.
5. **G-PLUGIN:** complete independently checkable models for hierarchy fairness,
   core identity, fractional GPU/MIG/DRA/NUMA, volumes/ports, and simulation hooks
   before calling this a complete executable oracle for all scheduler features.
6. **G-RECOVERY:** specify external commit failure recovery and undo failure
   behavior separately from ordinary speculative rollback.

These gaps constrain what can be claimed about a rewrite; they do not prevent
using the current contract and tests to reject concrete invalid results.
