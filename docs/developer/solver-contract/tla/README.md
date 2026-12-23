<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Executable bounded solver contract

`SolverContract.tla` models an illustrative bounded candidate search and an
independent set of result/lifecycle invariants. This is executable TLA+, not a
proof that production Go refines the model. No production solver is changed.
Run the parent `run_tlc.py` with the pinned TLC toolchain; `suite.json` identifies
every positive, mutation and deliberately false witness invariant. A witness
passes the suite only when TLC produces a counterexample to its exact named
invariant. Parser errors, Java errors and unexpected invariants are failures.

The exact bounds are six task UIDs (`p,q,a,b,c,d`), three victim-job UIDs, six
allocation identities, three candidates (`Reject,A,B`), and budgets of one or
three attempts. Each allocation identity includes a node, device and NUMA zone:
1/4 share a node but differ in device; 2/5 share node/device but differ in NUMA.
Ordinary capacity is one per identity; resize identity 1 has capacity two and
`p` grows from one unit to two while keeping its identity. No task-count progress
is required for resize. Admission selects both p/q; elastic growth starts with p
and selects only q. Atomic victim batch `{a,b}` belongs to one job.

The original subgroup tree is recursively evaluated: root has children pair and
spare and needs one satisfied child; pair has left/right leaves and needs both;
each leaf needs one task. Left contains p, right q, spare has no available tasks.
This deliberately small tree checks original hierarchical admission and elastic
growth; it does not enumerate arbitrary subgroup trees or queue fairness.

The candidate generator proposes finite target maps, not all possible
placements. Every selected batch is evicted atomically, and placements and
restorations happen one task at a time in every feasible order. `Fit` checks
known identity, an example node restriction and operation-boundary capacity.
An independently updated ledger is checked against placement-derived accounting.
Rejected candidates and failed simulation probes undo before fallback. Accepted
maps are retained as certificates, speculative state is undone between probes,
and the chosen certificate is materialized into a caller-owned statement.
A production implementation must preserve the certificate's validity if it
replays it; replay concurrency is outside this coherent-snapshot model.

`Policy` is an explicit retained validator contract: Reject is rejected, all
Failure candidates are rejected, and Protected rejects the c-moving candidate.
ProtectedOnly also rejects A, so bypassing only protection would actually return
a forbidden result. SimulationFailure gives Reject a destination occupied by an
unselected task and exercises failed Fit followed by undo/fallback. Retained
real eligibility, queue hierarchy, fairness, topology, affinity, fractional GPU,
MIG/DRA, volume and NUMA predicates require their specialized tests; scalar Fit
and this policy table do not prove their implementations.

Running victims a/b and reservation-only c/d are distinguished. In Elastic,
a/b are both selected but b is restored to exactly its original identity, which
cancels its eviction under the retained undo contract. Main-model plans assume
exact-identity restoration also restores original running status. They exclude
same-placement restarts that remain actual evictions. `QualityOrdering.tla`
therefore checks actual eviction effects as independent sets, including an
eviction that adds no relocation. Relocation moves reservation c without pod
eviction and can chain through a's destination. Final effects alone determine
the affected task set; repeated probes do not count. Affected victims whose original
node is any selected root task's final node are direct. Resize uses the selected
root's existing node. This node association is deliberately not exact resource
flow: direct membership wins even for tasks also reachable indirectly. Every
affected non-direct task is secondary, including disconnected collateral.
Primary quality is the descending unique eviction-batch ordinal vector, minimized
lexicographically with shorter proper prefixes preferred. Batch order is the real
victim queue pop order including elastic/core interleaving, not collapsed job
rank. Primary improvement beats any secondary cost. Only secondary tasks count
toward the subsequent disrupted-job, actual-pod-eviction, relocation, descending
frozen-job-rank criteria. A job split across direct and secondary tasks counts
its secondary part normally. Removed reservations disrupt a job but are not pod
evictions; same-node device/NUMA changes remain relocations.
Frozen job ranks are taken once from the common initial state.

Normative regression checks are `BaselineCovered` and `BaselineQuality`: in the
designated scenarios with budget at least two, the fixed policy-valid baseline A
must be matched by a successful result no worse than A. Failure and ProtectedOnly
have no valid baseline and are excluded. Budget-one exhaustion returns Unknown,
never Infeasible. No completeness claim follows for arbitrary inputs.
`QualityNoWorse` is an unused extra diagnostic of this particular best-seen search,
not a normative demand that all future heuristics optimize all explored plans.

The separate two-state `QualityOrdering` fixtures isolate the four secondary
criteria and eleven structural/primary cases: primary dominance, elastic/core
batch interleaving, proper-prefix ordering, direct plus indirect membership,
shared descendants and disconnected collateral, a job spanning both layers,
cancelled effects, batch deduplication, same-node device/NUMA relocation,
existing resize-root node association, and multiple selected root nodes.
Every fixture has a winner-inversion mutation and an explicit reachability
witness. Five additional mutations model actual wrong alternatives: global
secondary-first comparison, job-rank collapse, indirect overriding direct,
omitted collateral, and node-only relocation comparison. Fixture invariants
independently assert concrete sets/vectors, rather than calling the comparator
as their expected answer. The main model retains lifecycle/validity mutations.

Ordinary successful statements transfer from Solver to Caller; caller discard
restores the original state. Successful undo is checked independently. Undo
failure ends in exceptional Recovery ownership and promises no clean rollback.
External commit applies a finite set of abstract task operations, can stop after
any proper subset, and reports RecoveryFailure. No external atomicity is claimed.

`FairProgress.cfg` checks one eventual-scheduling scenario. Its environment
assumptions are explicit in `ProgressNext`: the caller commits, speculative undo
succeeds, every external operation eventually succeeds, and resources release.
Weak fairness of this finite acyclic protocol forces enabled steps to recur;
there is only one scheduling request and no competing queue. Every permitted
nonstuttering step advances a finite phase/attempt/completed-operation measure,
so completion follows under those assumptions. This is neither general
starvation freedom nor a guarantee for failing/exhausted-budget searches.

Use the runner's final report for authoritative state counts and tool versions.
