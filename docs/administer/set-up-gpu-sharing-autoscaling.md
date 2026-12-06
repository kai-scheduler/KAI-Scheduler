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

## Moved from the GPU Sharing concept page (unchanged)

- "GPU sharing autoscaling is off by default."
- Karpenter exceptions: "In most voluntary disruption flows, this stops Karpenter from disrupting a node that hosts those pods. The exceptions are a NodePool `terminationGracePeriod`, forceful disruption paths such as some interruption or node repair cases, and a node that is already being terminated."
- "Karpenter ... models whether capacity can exist, and it can cause pods to move by disrupting nodes and creating replacement capacity. KAI Scheduler chooses the node, and the KAI binder creates and binds the reservation pods and then binds the workload pod. For the Karpenter behavior in detail, see the Karpenter documentation."
- Not checked against the Karpenter documentation.

## Sources

- [Cluster Autoscaling](../gpu-sharing/autoscaling/README.md)
- [Karpenter Interaction](../gpu-sharing/autoscaling/karpenter.md)

## Open

- Ecosystem (Karpenter) or here?

