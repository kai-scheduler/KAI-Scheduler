# Naming the issues in multi-cluster scheduling
## Finding the optimal placement
1. Non-disruptive vs disruptive
2. Optimal workload placement
   1. Most pods
   2. Best topology
   3. Best hardware
   4. Data locality
## Guaranteeing single-cluster dispatch
When a workload is dispatched to a cluster, it is disruptive. Even if it has `preemptionDelay`, it is still not without cost: the mere placement of a workload affects placement decisions for others (topology, for example); there's also the pulling of images, the pod startup and termination overhead, etc. (admittedly, these are much less important than the preemptions).
Seeing that, it’s best if only one cluster at a time can get the actual schedulable workload (pods and all).

These require a **central planner**. Before we dive into query APIs and such, this immediately poses a new dilemma:
- A central, authoritative planner that is the only scheduler for the entire multi-cluster deployment, which allows it to make optimal decisions and prevents race conditions, but is a SPOF and will likely not be scalable; or
- A decentralized system in which a central planner consults schedulers in the worker clusters, without blocking their work, and makes decisions asynchronously. This is more scalable and less prone to failures (the components are loosely coupled), but risks inaccuracies caused by changing states of the clusters - for example, a worker cluster might have evaluated that a workload can fit without preemptions, but by the time the central planner actually dispatches the workload to it, more pods got allocated or some other state changed, which causes an unexpected preemption.

The need for an “is schedulable” query (in Kueue, the Workload object plays this role, for example), which tells the central planner whether a workload is schedulable and at what cost, seems pretty self-explanatory and agreed upon, so I won’t dive deeply into it.

### Why reservation alone is not enough
The resource reservation sounds like the solution for the race condition between the central planner and the worker scheduler, but it doesn’t fundamentally solve anything by itself - I’ll explain:
The seemingly correct flow would be something like:
1. Central planner queries worker clusters, sees a few that can schedule the workload
2. Central planner dispatches the reservation to the selected cluster (the optimal one by some measure) so it can keep the space
3. If this worked, central planner sends the actual job

But we still have a race between 1 & 2 - the same race we would have had before - so the reservation didn’t actually solve anything.

### Conditional scheduling
What we actually want to have is:
1. Central planner queries worker clusters, sees a few that can schedule the workload
2. Central planner dispatches the (reservation OR workload) **with the condition** - for example:
   1. It saw in step 1 that the workload could fit without evictions - condition its placement on that
   2. It saw that it could fit by evicting a certain set of acceptable victims - condition it on that

But this new concept (I give you this workload ONLY if you can schedule it on the agreed-upon terms) is not necessarily specific to the reservation API, at least as it’s described today.

### Optimistic vs pessimistic concurrency
This is the classic distinction in cluster scheduler design (see the Omega paper), and it gives names to the two sections above.

**Pessimistic** concurrency locks the state when it is read, so nothing else can change it until the decision is committed.
In a multi-cluster setup, that means the query itself holds the capacity: every queried cluster keeps it aside until the central planner picks one cluster and releases the rest.
Mesos resource offers work this way (offered resources are locked to one framework while it decides), and so does Admiralty across clusters (each target cluster reserves a node for a candidate pod, the source cluster picks one, and the other candidates are deleted).
It prevents the race, but capacity sits idle in every cluster that wasn't picked, and the hold must not preempt anything, or the query itself becomes disruptive.

**Optimistic** concurrency reads the state without locking and validates the decision at commit time: the commit succeeds only if the assumptions it was based on still hold, and otherwise the planner retries elsewhere.
Conditional scheduling is optimistic: the central planner decides based on a possibly stale view, and the worker's scheduler checks the condition when it actually places the workload.
Omega, Borg and Kubernetes itself work this way: Borg's master rejects assignments its scheduler made from out-of-date state, and the kubelet re-checks resources at admission and rejects a pod the scheduler placed based on stale data.
The cost is a retry whenever a conflict happens, which is cheap when conflicts are rare (across clusters a retry costs a dispatch round trip, so the conflict rate matters more than inside one cluster).

The flow in "Why reservation alone is not enough" is neither: it reads without locking (the query) and then locks without validating (the reservation), so it keeps the staleness of the optimistic approach without its validation step.
A reservation prevents the race pessimistically only if it is taken as part of the query.
Once it is taken after the decision, it needs the same condition as any other commit, and then the real workload can carry the condition just as well.
The reservation object may still be useful for other reasons (for example, not creating pods or copying the real job into the worker clusters), but those are unrelated to preventing the race.

### Why I don't think we need reservation API for now
In the context of multi-cluster scheduling, there are two justifications for the reservation API: pessimistic reservations, and serving as the "Query api" to check placements.
Using it as the query api means it won't be very useful by itself, as we need to either have third-parties render these reservation requests, or we need to do it ourselves. Doing it ourselves means we need to render the shape of workloads based on their spec which is very annoying. A much easier option exists - let the workload owners render the *real* workloads, pods and all, and just gate them at the podgroup level. Then

### References
- Schwarzkopf et al., [Omega: flexible, scalable schedulers for large compute clusters](https://research.google/pubs/omega-flexible-scalable-schedulers-for-large-compute-clusters), EuroSys 2013 - the monolithic / two-level (pessimistic) / shared-state (optimistic) taxonomy.
- Verma et al., [Large-scale cluster management at Google with Borg](https://research.google.com/pubs/archive/43438.pdf), EuroSys 2015 - optimistic scheduling with validation by the master.
- Hindman et al., Mesos: A Platform for Fine-Grained Resource Sharing in the Data Center, NSDI 2011 - resource offers.
- [Admiralty multi-cluster scheduling](https://github.com/admiraltyio/admiralty/blob/v0.15.0/docs/concepts/scheduling.md) - reserve in every target cluster, commit one.
