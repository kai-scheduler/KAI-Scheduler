# Configure Time-Based Fair Share

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

Set up time-based fair share, which uses the past usage of each queue to calculate its share.

## Prerequisites

- Prometheus: the Prometheus Operator and kube-state-metrics for a Prometheus that KAI Scheduler deploys, or an external Prometheus.

## Enable the feature

- TBD: the feature page patches the KAI configuration, while the chart has a `prometheus.enabled` value. Confirm which to document.

## Configure

- The time-based fair share parameters.

## Check that it works

- TBD.

## Sources

- [Time-Based Fairshare](../time-based-fairshare/README.md) (Setup and Configurations)

## Open

- How it works moves to Fair Share and Reclaim in Core Concepts.
- Troubleshooting moves to the Troubleshooting section.
- Whether an external Prometheus also needs the Prometheus Operator.

