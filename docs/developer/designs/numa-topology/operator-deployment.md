# How the operator deploys the NUMA placement exporter

The operator manages one `numa-placement-exporter` DaemonSet for the cluster.
Enabling the `numa` plugin in a second shard does not create a second DaemonSet.

## When the exporter runs

The [operator](../../../../pkg/operator/operands/numa_placement_exporter/numa_placement_exporter.go)
checks `Config.spec.numaPlacementExporter.service.enabled` before inspecting the
`SchedulingShard` objects.

| Config value | At least one shard enables `numa` | No shard enables `numa` |
| --- | --- | --- |
| Omitted (automatic) | Deploy | Remove |
| `true` | Deploy | Deploy |
| `false` | Remove | Remove |

In automatic mode, disabling the plugin in one shard removes the DaemonSet only
if it was the last shard using the plugin. To restore automatic mode after an
override, remove the `enabled` field. Setting it to `false` keeps the exporter
off even when a shard needs it.

For Helm, the corresponding value is `numaPlacementExporter.enabled`. See
[Enable NUMA in KAI](../../../numa/README.md#enable-numa-in-kai) for the shard
configuration and an example override. Without the exporter, the scheduler
relies on predicted placements, which can differ from the kubelet's decisions.

## Deployment and access

The [operator creates the DaemonSet and its ServiceAccount](../../../../pkg/operator/operands/numa_placement_exporter/resources.go).
If the DaemonSet exists but a worker has no exporter pod, check the worker's
labels and taints against `spec.numaPlacementExporter.nodeSelector` and
`spec.numaPlacementExporter.tolerations` in the Config.

The exporter runs as root to read the kubelet PodResources socket. It mounts
the PodResources directory and the host's sysfs read-only. The Helm chart
[binds the ServiceAccount](../../../../deployments/kai-scheduler/templates/rbac/numa-placement-exporter-binding.yaml)
to a [ClusterRole](../../../../deployments/kai-scheduler/templates/rbac/numa-placement-exporter.yaml)
that allows it to get nodes and get, list, watch and patch pods. The
[exporter](../numa-placement-exporter/README.md#rbac-and-security) limits which
pods and annotations it updates in code.

The [operator tests](../../../../test/e2e/suites/numa/operand_specs_test.go)
exercise both overrides, automatic deployment and removal without requiring
NUMA hardware.
