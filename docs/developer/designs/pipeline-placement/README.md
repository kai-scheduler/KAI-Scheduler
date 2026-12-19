# Keeping a reclaimed placement across scheduling cycles

*Status: Proposed for discussion*

[Issue #2828](https://github.com/kai-scheduler/KAI-Scheduler/issues/2828) reports that a job
can evict several sets of victims before it binds. [Issue #2063](https://github.com/kai-scheduler/KAI-Scheduler/issues/2063)
asks how long the scheduler should hold the resources it frees.

**Proposal.** After a successful reclaim, remember which pending pods the scheduler
placed on which nodes. Give that placement a bounded preference in the next
allocation cycles. A queue with a stronger claim under the rules below still goes
first. Every placement must pass the current allocation checks.

The first implementation would cover reclaim for pending pods, behind an opt-in
scheduler flag. This document proposes no changes to workload APIs.

## Two ways to lose a placement

In [the example on #2828](https://github.com/kai-scheduler/KAI-Scheduler/issues/2828#issuecomment-7378118180),
both jobs are pending before reclaim. Once the victim disappears, the smaller
queue wins a tie and takes part of the freed capacity.

A second case reproduces on `8d9ef6e3` even **before** the victim disappears.
Start with two nodes, each with one GPU occupied by a separate preemptible job
from a borrowing queue. Queues A and B each have one GPU of deserved quota.

| Step | Without competition | With a new half-GPU request in B |
| --- | --- | --- |
| Cycle 1, reclaim | A needs one GPU. Evict the borrower on node 1 and pipeline A there. | Same |
| Cycle 2, allocate | The victim is still releasing. A pipelines on node 1 again. | B pipelines on node 1. The remaining half GPU cannot fit A. |
| Cycle 2, reclaim | No eviction | A evicts the borrower on node 2. |

The second request has a preemption delay so only A can initiate the second
eviction. The difference between the two runs is a single pending pod.

[`Statement.commitPipeline`](../../../../pkg/scheduler/framework/statement.go)
reports the placement through the cache. The [status updater](../../../../pkg/scheduler/cache/status_updater/default_status_updater.go)
emits an event. On the next snapshot the unbound pod is pending again.
[PR #2583](https://github.com/kai-scheduler/KAI-Scheduler/pull/2583) lets the
scheduler check whether a pod fits once terminating pods leave. It cannot decide
which of two pending jobs gets to use that capacity first.

## Who gets the next turn?

The main policy choice is how much weight to give a decision that has already
cost an eviction. A global pass over previous reclaimers would let them jump
ahead of a queue that has since fallen below its share. A tie-break after every
existing comparison would rarely run and would miss both examples.

Use the existing allocation queue tree. In the default
[`proportion` ordering](../../../../pkg/scheduler/plugins/proportion/queue_order/queue_order.go),
compare the best candidate from each sibling subtree as follows.

1. Keep all checks through `penalizeZeroShareWithJob` in their current order.
   This preserves the optional in-quota priority rule, the over-fair-share
   check, whether each candidate stays within deserved quota, queue priority
   and the zero-share penalty.
2. If those checks tie, prefer the candidate with a valid placement. If both
   or neither have one, continue with today's projected and current dominant
   shares, allocatable share and creation time.
3. Within one leaf, keep the job-order plugins, including priority. Apply the
   preference only before the creation-time and UID fallback.

This deliberately lets an eligible whole-GPU request beat a smaller projected
share **within the same class**. In the example, A gets first use of node 1.
If A moves above fair share and B stays below, B wins. If a higher-priority
job becomes the head of A's leaf, it goes first. A placement belongs to the
specific candidate at the head of a subtree. A sibling job cannot inherit it.

Apply this rule only to allocation. Keep queue depth, readiness, victim
ordering and the order of other actions unchanged. Use an allocation-specific
ordering context so a preference cannot leak into the inverted victim
comparator. Custom ordering plugins keep their existing semantics unless
they explicitly support this rule.

## From eviction to binding

### Record a committed decision

Keep a table owned by one scheduler instance. Key each entry by the Kubernetes
PodGroup UID and the set of requesting pod UIDs for one allocation step.
Store the queue identity, the target node name and UID for each pod, the victim
UIDs, a fingerprint of the allocation step, and a fixed expiry.
Session objects and simulated resource vectors become stale at the end of a
cycle. Keep them out of the table.

Capture the final operations after solver rollback and before the statement
clears them. Publish a plan only if the requester's pipeline and the required
eviction submissions succeeded. Track individual submission results so a later
success cannot mask an earlier failure. A cache submission can still fail
asynchronously. A failed eviction must invalidate the corresponding plan.
Never create an entry for a speculative branch, a relocated victim, or a
pipeline that required no eviction.

### Revalidate in allocate

At session start, discard expired entries and entries whose requester, queue
or target node has disappeared or changed identity. A missing victim means
its release is complete. Match the current allocation step by pod UID, including subgroup
membership. Check current readiness, queue membership and reclaim eligibility.
Compare a fingerprint of resource requests, scheduling constraints and gang
membership. Drop the entry if the fingerprint changes. Compute each candidate's
preference once before ordering. Avoid running predicates or mutating the
table inside heap comparisons.

If any recorded victim still appears to be running, follow the cache-lag rule
below before trying the placement. Otherwise, when the job reaches the head
of the queue, try its saved placement in a fresh statement.
Check each pod against **its own** target. Passing the union of target
nodes to the allocator would let an early pod take the only node that fits a
later member. Reuse the ordinary capacity, topology, affinity, device and gang
checks, including the existing checks for terminating pods.

| Outcome | Action |
| --- | --- |
| The pods can bind | Commit through the normal bind path and remove bound targets. |
| The pods fit only after release | Pipeline through the normal statement. Retain the still-pipelined targets with the original expiry. |
| The placement no longer fits | Discard the whole trial. Drop the preference and return the job to its ordinary position before trying other nodes. |
| A bind submission fails | Use ordinary failure cleanup. Do not submit a second bind for that pod in the same session. |

A failed preferred attempt must not give the job an early turn on unrelated
nodes. Reinsert it once without preference and restore heap order along the
queue path. A stronger candidate may already have taken the target. Never
evict that candidate merely to restore the old plan.

A valid pipeline consumes capacity through the usual session accounting.
The table itself charges no resources. The original pending step therefore
cannot trigger another reclaim while it is pipelined. If eviction submission
has succeeded but the snapshot still shows the victim running, allow ordinary
allocation and defer another eviction for that step for at most one additional
cycle. After that, invalidate an unobserved release. This bounds the effect of
a missing failure notification. During this grace cycle, remove the preference
from allocation ordering and retain only the eviction guard.

### Lifetime and recovery

- Start with a proposed 30-second maximum from the original commit. Retries
  never renew it. Expiry, cancellation, queue removal, a lost target or an
  invalid placement returns the job to normal scheduling. A released victim
  alone is no reason to drop the entry before the first bind attempt.
- For a gang, preserve all-or-nothing admission. For elastic expansion, track
  the additional pipelined pods even if the job already meets `minAvailable`.
  Check each target's actual status. `ShouldPipelineJob` only decides whether
  to pipeline the entire gang.
- Discard state on leadership loss or restart. The next leader can make a
  fresh decision. A restart can therefore allow repeated eviction.
- A plan grants no durable reservation. Bound storage by the active planned
  pods and their victims. Index by UID and prune once per session. With no
  plans, skip the extra work.

## Scope and alternatives

Start with reclaim because it exercises competition between queues. For
preempt, use the same lifecycle and keep strict intra-queue priority ahead
of placement preference. For consolidation, first distinguish the requesting
gang from victims that the solver intends to move. Extending the table to
those moves could amplify a relocation loop. Defer both actions and deferred
resize until their own multi-cycle tests pass.

A fixed cooldown alone leaves the freed GPU available to another job.
Persisting `status.nominatedNodeName` would require API writes, ownership rules
and gang cleanup. The current [nominated-node plugin](../../../../pkg/scheduler/plugins/nominatednode/nominatednode.go)
scores nodes for a job that has already won its turn. A score cannot stop
another queue from going first. A scheduler-local table also avoids trusting
a user-supplied nomination.

## Validation and rollout

Use fresh snapshots for each cycle in the action integration tests. Assert
the requesting and victim UIDs, pipeline targets, bind count and queue usage.

- Run both examples with the victim releasing and gone. Expect one eviction
  for A and one eventual bind. Include a control without B.
- Change queue entitlement or priority between cycles. Check that a stronger
  competitor wins and that unrelated jobs keep their ordering. Exercise a
  nested queue, two valid plans and a queue depth limit.
- Reverse the node scores of two gang members. Test an elastic expansion
  above its minimum, a replaced pod, a lost node and a failed gang trial.
  Verify rollback leaves no partial charge.
- Cover delayed cache observation, partial eviction failure, bind failure,
  expiry with a fake clock and leader restart. With the feature disabled,
  compare the same snapshots against existing decisions.

Count placement outcomes by action and a bounded reason such as bound,
pipelined, displaced, invalid or expired. Keep pod and queue identifiers
out of metric labels. Compare repeat evictions per requesting step in replay,
time to first allocation by queue, GPU idle time and scheduling-cycle latency
with the flag on and off. Include a sustained stream of small jobs to detect
starvation in either direction. Disabling the feature clears local state.

## Questions for reviewers

1. Should an existing placement take precedence over projected dominant share
   when the earlier checks tie, or should the preference apply only after
   both dominant-share comparisons? The latter leaves the half-GPU case open.
2. Is a fixed upper bound appropriate, or should the bound also depend on
   victim termination grace periods?
3. Should the first implementation cover preempt alongside reclaim?
