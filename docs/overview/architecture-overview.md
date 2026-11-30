# Architecture Overview

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

How the KAI Scheduler components fit together, from the operator down to a bound pod.

## Introduction

- One diagram of the components and what each one does. TBD: diagram.

## Components

- The KAI operator, which installs and manages the services from the `Config` resource.
- The scheduler, the binder, the pod grouper, the pod group controller, the queue controller, and the admission webhooks (see What the Installation Creates in [Installation](../getting-started/installation/README.md)).
- Optional components: node scale adjuster, NUMA placement exporter, Prometheus, and gpu-fractioning. TBD: when each one is deployed.

## Data flow

- From a submitted workload to a running pod: pod grouper, scheduler, binder. TBD: confirm with engineering.

## Deployment topology

- The `kai-scheduler` namespace, the scheduling shards, and the `kai-resource-reservation` namespace for GPU reservation pods.

## Related topics

- Core Concepts, Scheduler Internals (in Develop), and Installation.

## Sources

- [Binder](../developer/binder.md)
- [Pod Grouper](../developer/pod-grouper.md)
- [KAI Operator](../operator/README.md) and [operator design notes](../developer/operator.md)
- [Scheduler Core Concepts](../developer/scheduler-concepts.md)

## Open

- What do the five components with unconfirmed roles do, and is the data flow right? Needs engineering.

