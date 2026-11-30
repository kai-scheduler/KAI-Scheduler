# Set Up GPU Sharing Autoscaling

> [!NOTE]
> Outline. This page is not written yet. The sections list what it will cover, and the Sources section lists the existing pages the content comes from.

Make fractional GPU requests visible to the cluster autoscaler.

## Enable the feature

- `--set "global.clusterAutoscaling=true"`.

## Tune

- The `--gpu-memory-to-fraction-ratio` flag of the node scale adjuster.

## Karpenter

- How reservation pods are protected from disruption.

## Check that it works

- TBD: the node scale adjuster is not tested yet.

## Sources

- [Cluster Autoscaling](../gpu-sharing/autoscaling/README.md)
- [Karpenter Interaction](../gpu-sharing/autoscaling/karpenter.md)

## Open

- Ecosystem (Karpenter) or here?

