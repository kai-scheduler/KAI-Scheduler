# Set Up Topology-Aware Scheduling

Create the Topology that tells KAI Scheduler how the nodes are laid out. For how topology-aware scheduling works, see [Topology-Aware Scheduling](../overview/concepts/topology-aware-scheduling.md).

## Create the Topology

Topology information is derived from both Kubernetes node labels and the KAI Topology CRD:
```yaml
apiVersion: kai.scheduler/v1alpha1
kind: Topology
metadata:
  name: "cluster-topology"
spec:
  levels:
  - nodeLabel: "cloud.provider.com/topology-block"
  - nodeLabel: "cloud.provider.com/topology-rack"
  - nodeLabel: "kubernetes.io/hostname"
```
A topology definition must include at least one level with a label selector. Based on this configuration, KAI Scheduler organizes nodes into hierarchical domains aligned with the specified labels. 

> [!NOTE]
> TBD. The existing topology pages do not say how the nodes get the labels, or who creates the Topology. Check with engineering.
