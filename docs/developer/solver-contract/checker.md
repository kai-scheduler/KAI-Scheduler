<!-- Copyright 2026 NVIDIA CORPORATION -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Executable scalar certificate checker

For the agreed direct-batch-first regression score, actual solver captures, baseline
replay and performance review helpers, see [comparison.md](comparison.md). For
executable TLA+ and TLC evidence, see [tlc-validation.md](tlc-validation.md).
This document describes the deliberately narrower scalar `Check` API. Direct
batches protect later queue positions before all secondary disruption costs;
node association classifies direct tasks. Those comparisons belong to the separate
comparison API, not this scalar feasibility checker.

`pkg/scheduler/actions/common/solvers/contractcheck` is a developer/test oracle
for **explicit normalized proposals**. It imports only the Go standard library.
It does not invoke solver search, resource-vector accounting, predicates, or
plugins. No production solver calls it.

The executable entry point is:

```go
err := contractcheck.Check(problem, candidate)
```

Construct `Problem` from a snapshot **before** simulation. Include every resident
whose consumption matters, node capacities in consistent integral units, task
requests, flat gang minima, the pending group, explicit placement allowlists,
and independently established victim eligibility. Supply `RequiredTasks` as the
exact selected admission batch: successful certificates must place every member
and may not place another task. Supply `AtomicVictimBatches` for indivisible
victim units; a batch may span nodes and groups, and must be removed all or none.
`Evictable: false` protects a task even when it appears in a batch. Omitted resource dimensions
have zero capacity/demand. An empty placement allowlist permits no placement.
`Task.Node == ""` denotes a pending task. Existing residents of the pending group
count toward its minimum. Do not round fractional requests into whole units;
choose exact integral units for the dimensions being tested.

`Candidate` contains the actual proposed placements and victim task IDs, not
search history or attempted victims. For a successful reclaim projection, listed
victims are removed and proposed placements are added to the initial assignment.
This models eventual capacity after those victims depart, including pipelined
placements. It does not establish simultaneous immediate availability.

## Checked invariants

- Input node, group and task identities are nonempty and unique; all referenced
  groups/nodes exist. Resource names are nonempty; demands/capacities and gang
  minima are nonnegative. Initial scalar occupancy fits the supplied capacity.
- Every placed task is an initially pending member of the target group, occurs
  once, belongs to the explicit required admission batch, and is placed on a
  node in its explicit allowlist. Every required task is placed, even when the
  gang minimum could already be satisfied by a smaller selection.
- Every victim occurs once, is initially resident, belongs to another group,
  and has the supplied `Evictable` authorization. Explicit atomic victim batches
  are selected all or none, including batches that span nodes or flat groups.
- Successful proposals add at least one task and satisfy the target flat gang
  minimum. Other groups may become empty, but may not retain a positive number
  of tasks below their declared flat minimum.
- Final per-node consumption fits every scalar dimension, including dimensions
  missing from node capacities. Comparison followed by subtraction avoids
  signed-integer addition overflow.
- Unsuccessful proposals have no placements or victims. Their validity says
  nothing about the existence of a successful proposal.

Malformed inputs are checked even for unsuccessful proposals. Initial gang
satisfaction is not required: an existing undersized gang can be represented,
but a successful final certificate must meet the declared final minima.

## Coverage and independence boundary

`checker_test.go` includes a positive reclaim control, an existing-member gang
control, mutation negatives for identity/authorization/eligibility/capacity/gang
violations and missing required tasks even when the flat minimum is satisfied,
a cross-node/cross-group atomic batch control, and an integer-overflow boundary test. It exhaustively visits 1,296
certificates across a two-node universe: capacities 1–3, two required pending demands
1–2, all four subsets of two resident victims, and all nine placements including
omission. The reference verdict uses direct arithmetic over enumeration indices,
without calling checker helpers or scheduler code. This establishes agreement
for that bounded scalar model, not general solver completeness.

`contractcheck_adapter_test.go` is deliberately a same-package solver test: the
actual `solutionResult` and its victim slice are private; `SearchResult` exposes
termination reasons, not a public placement certificate. The test captures the
existing one-node, one-whole-GPU reclaim fixture before simulation and projects
actual pending-task node assignments and returned victim IDs after simulation.
The projection asserts every listed victim is Releasing; a restored victim would
need its destination reservation modeled instead of being treated as freed load.
Its required admission batch is `sn.PendingTasks()`.
It accepts that live certificate and rejects a mutation that drops its victim.
The validator-rejection control checks no returned statement/victims and an empty
shared feasible-node map. Rejection and successful `Statement.Discard` also check
restoration of task node, status and virtual-status fields. These are narrow
state observations, not a complete session-state rollback oracle.

Victim authorization and node allowlists are **trusted explicit inputs**. The
checker does not derive queue entitlement, priority, fair share, victim order,
plugin approvals, node affinity, pod affinity, topology domains, NUMA placement,
subgroup hierarchy or elasticity. It does not verify fractional GPU identity,
memory/compute sharing, MIG, DRA claim/device allocation or consumable capacity,
reservations and recursive pipeline dependencies. Modeling whole GPUs as a
scalar in the live fixture does not verify those GPU/device semantics. It also
does not verify result reason/budget metadata, statement operation fidelity,
commit/bind behavior, optimality, deadlines, exhaustive search, or absence of
side effects in unobserved scheduler fields. Those require dedicated adapters,
policy predicates and tests; do not infer them from `Check` returning nil.

## Run

```sh
go test ./pkg/scheduler/actions/common/solvers/contractcheck -count=1
go test ./pkg/scheduler/actions/common/solvers -run TestContractCheckLiveReclaimCertificate -count=1
```

Set `GOCACHE` to a writable directory when the default Go cache is sandboxed.
The standalone checker has no cluster or envtest dependency. The adapter uses
existing in-memory scheduler fixtures and also needs no cluster.
