# Set Up NUMA-Aware Scheduling

Prepare the nodes and enable NUMA-aware scheduling. For how NUMA-aware scheduling works, see [NUMA-Aware Scheduling](../overview/concepts/numa-aware-scheduling.md).

## Prerequisites

Enable NUMA only on worker nodes with NUMA hardware and a device plugin that reports device topology. KAI needs all of the following:

1. Kubelet Topology Manager configured with the policy you want KAI to model.
2. CPU Manager and Memory Manager when CPU and memory locality are required.
3. An NRT CRD and a node-local exporter that publishes one fresh `NodeResourceTopology` object per node.

### Configure the Kubelet

For the common case, configure the kubelet with `best-effort` topology management, static CPU allocation, and static memory allocation. This lets the kubelet try to keep Guaranteed workloads' CPU, memory, and topology-aware devices local without rejecting a pod when locality is impossible.

```yaml
# KubeletConfiguration
cpuManagerPolicy: static
memoryManagerPolicy: Static
topologyManagerPolicy: best-effort
topologyManagerScope: pod

# Static Memory Manager requires a reservation for every NUMA node. Size these
# reservations for the operating system and kubelet on your hardware.
reservedMemory:
  - numaNode: 0
    limits:
      memory: 1Gi
  - numaNode: 1
    limits:
      memory: 1Gi
```

Use `restricted` or `single-numa-node` instead of `best-effort` when the kubelet must reject placements that cannot meet its locality policy. Use `container` scope when each container should be aligned independently; use `pod` scope when the pod's containers must share one topology decision.

Changing CPU Manager or Memory Manager policy changes kubelet state. Drain the node and follow the Kubernetes migration procedure before restarting kubelet; do not change these settings in place on active nodes. The exact reservation amounts, feature gates, and supported configuration fields depend on your Kubernetes version and node image. See the Kubernetes documentation for [Topology Manager](https://kubernetes.io/docs/tasks/administer-cluster/topology-manager/), [CPU Manager](https://kubernetes.io/docs/tasks/administer-cluster/cpu-management-policies/), and [Memory Manager](https://kubernetes.io/docs/tasks/administer-cluster/memory-manager/).

> [!NOTE]
> CPU and memory locality applies to Guaranteed pods. CPU Manager `static` additionally requires integer CPU requests. Device locality depends on the device plugin publishing NUMA topology.

### Publish NodeResourceTopology Objects

Install exactly one NRT publisher for the NUMA worker nodes. KAI supports NRT objects from either [Node Feature Discovery (NFD) Topology Updater](https://kubernetes-sigs.github.io/node-feature-discovery/stable/usage/nfd-topology-updater.html) or the [Resource Topology Exporter](https://github.com/k8stopologyawareschedwg/resource-topology-exporter).

NFD is the usual choice when NFD is not already installed. Its Helm deployment can install the CRD and enable the topology updater:

```bash
helm upgrade --install nfd node-feature-discovery \
  --repo https://kubernetes-sigs.github.io/node-feature-discovery/charts \
  --set topologyUpdater.enable=true \
  --set topologyUpdater.createCRDs=true
```

Keep the exporter's event-driven updates enabled so NRT availability follows pod allocation and release promptly. Configure the exporter to run on the NUMA worker nodes and verify it reports the kubelet Topology Manager policy, scope, NUMA zones, and per-zone available resources.

```bash
kubectl get noderesourcetopologies.topology.node.k8s.io
kubectl get noderesourcetopology <node-name> -o yaml
```

The NFD [deployment notes](https://kubernetes-sigs.github.io/node-feature-discovery/stable/usage/nfd-topology-updater.html#deployment-notes) and [configuration reference](https://kubernetes-sigs.github.io/node-feature-discovery/stable/usage/nfd-topology-updater.html#topology-updater-configuration) cover supported Kubernetes versions and exporter-specific options. For Resource Topology Exporter, use its [installation and configuration documentation](https://github.com/k8stopologyawareschedwg/resource-topology-exporter/tree/master/docs).

### Managed Kubernetes

Managed Kubernetes providers expose kubelet settings differently and may limit them by node type, Kubernetes version, or provisioning mode. Use the provider documentation instead of applying the generic kubelet configuration above directly:

- [Amazon EKS / eksctl kubelet configuration](https://docs.aws.amazon.com/eks/latest/eksctl/customizing-the-kubelet.html)
- [Azure AKS kubelet configuration](https://learn.microsoft.com/en-us/azure/aks/custom-node-configuration)
- [Google Kubernetes Engine node system configuration](https://cloud.google.com/kubernetes-engine/docs/how-to/node-system-config)

## Enable NUMA in KAI

Enable the `numa` plugin in every `SchedulingShard` that schedules onto NRT-enabled nodes. The plugin is opt-in.

```yaml
apiVersion: kai.scheduler/v1
kind: SchedulingShard
metadata:
  name: gpu-shard
spec:
  plugins:
    numa:
      enabled: true
```

Or patch an existing shard:

```bash
kubectl patch schedulingshard default --type merge -p '{"spec":{"plugins":{"numa":{"enabled":true}}}}'
```

For the Helm-managed default shard, use the equivalent values:

```yaml
scheduler:
  plugins:
    numa:
      enabled: true
```

The KAI operator automatically deploys the NUMA placement exporter when any shard enables this plugin. The exporter reads the kubelet PodResources API and writes the pod's observed NUMA placement, allowing KAI to account for the placement the kubelet actually made. By default, it runs on nodes labeled `feature.node.kubernetes.io/memory-numa=true`; adjust `spec.numaPlacementExporter.nodeSelector` and tolerations in the cluster `Config` if your NUMA workers use different labels or taints.

You can explicitly disable the exporter:

```yaml
apiVersion: kai.scheduler/v1
kind: Config
metadata:
  name: kai-config
spec:
  numaPlacementExporter:
    service:
      enabled: false
```

For a Helm installation, the equivalent override is `numaPlacementExporter.enabled: false`.

> [!WARNING]
> Disabling the placement exporter makes KAI rely on predicted, rather than observed, pod placement. NUMA accounting and reclaim/preemption decisions can then be inaccurate, producing unpredictable scheduling results. Keep the exporter enabled in production unless there is a specific operational reason not to.

For the general override model, see [Scheduler Config Customization](../operator/scheduler-config-customization.md) and [Scheduling Shards](../administer/manage-scheduling-shards.md).

## Ignore Resources the Kubelet Does Not Align

If a node publishes CPU or memory per zone but its corresponding kubelet manager is not enabled, configure the plugin's `ignoreList` for that resource; otherwise KAI can conservatively reject capacity that the kubelet would permit.
