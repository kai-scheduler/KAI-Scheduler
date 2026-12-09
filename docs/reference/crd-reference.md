# CRD Reference

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

The custom resources of KAI Scheduler.

## Resources

| Resource | API group and version | Scope | Explained in |
|----------|-----------------------|-------|--------------|
| `Queue` | `scheduling.run.ai/v2` | Cluster | [Queues and Hierarchy](../overview/concepts/queues-and-hierarchy.md) |
| `PodGroup` | `scheduling.run.ai/v2alpha2` | Namespaced | [Workloads, PodGroups and SubGroups](../overview/concepts/workloads-podgroups-and-subgroups.md) |
| `SchedulingShard` | `kai.scheduler/v1` | Cluster | [Scheduling Shards](../overview/concepts/scheduling-shards.md) |
| `Topology` | `kai.scheduler/v1alpha1` | Cluster | [Topology-Aware Scheduling](../overview/concepts/topology-aware-scheduling.md) |
| `BindRequest` | `scheduling.run.ai/v1alpha2` | Namespaced | [Binder](../developer/binder.md). The scheduler and the binder use it to communicate, and users do not create it. |
| `Config` | `kai.scheduler/v1` | Cluster | TBD. It configures the components of KAI Scheduler, and no concept page covers it. |

## For each resource

- Fields, types, and defaults.

## API groups

- `scheduling.run.ai` and `kai.scheduler`. TBD: the `scheduling.run.ai/v2` group on Queue is an open question.

## Sources

- [Queue CRD](../../deployments/kai-scheduler/crds/scheduling.run.ai_queues.yaml)
- [PodGroup CRD](../../deployments/kai-scheduler/crds/scheduling.run.ai_podgroups.yaml)
- [BindRequest CRD](../../deployments/kai-scheduler/crds/scheduling.run.ai_bindrequests.yaml)
- [Topology CRD](../../deployments/kai-scheduler/crds/kai.scheduler_topologies.yaml)
- [Config CRD](../../deployments/kai-scheduler/crds/kai.scheduler_configs.yaml)
- [SchedulingShard CRD](../../deployments/kai-scheduler/crds/kai.scheduler_schedulingshards.yaml)

## Open

- Generated from the Go types or hand-written? Go and no-go decision is open.

