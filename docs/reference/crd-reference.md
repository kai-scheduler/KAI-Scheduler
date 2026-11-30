# CRD Reference

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

The custom resources of KAI Scheduler.

## Resources

- Queue, PodGroup, BindRequest, Topology, Config, and SchedulingShard.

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

