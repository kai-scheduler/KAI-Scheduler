# Configure Time-Based Fair Share

Set up time-based fair share, which uses the past usage of each queue to calculate its share. To learn how it works, see [Time-Based Fair Share](../overview/concepts/fair-share-and-reclaim.md#time-based-fair-share).

## Quick Setup

Enable prometheus in KAI operator:

```sh
kubectl patch config kai-config --type merge -p '{"spec":{"prometheus":{"enabled":true}}}'
```

It's recommended to wait for the prometheus pod to be available. Look for it in `kai-scheduler` namespace:

```sh
watch kubectl get pod -n kai-scheduler prometheus-prometheus-0
```

And configure the scheduler to connect to it by patching the scheduling shard:

```sh
kubectl patch schedulingshard default --type merge -p '{"spec":{"usageDBConfig":{"clientType":"prometheus"}}}'
```

The scheduler should now restart and attempt to connect to prometheus.

## Scheduler Configurations

You can further configure the scheduler by editing the scheduling shard:

```sh
kubectl edit schedulingshard default
```
*Replace `default` with the shard name if relevant*

Add the following section under `spec`:
```yaml
  usageDBConfig:
    clientType: prometheus
    connectionString: http://prometheus-operated.kai-scheduler.svc.cluster.local:9090 # Optional: if not configured, the kai config will populate it 
    usageParams:
      windowSize: 1w # The time period considered for fairness calculations. One week is the default
      windowType: sliding # Change to the desired value (sliding/tumbling). Sliding is the default
      halfLifePeriod: 10m # Leave empty to not use time decay. Off by default
```

### kValue

KValue is a parameter used by the proportion plugin to determine the impact of historical usage in fairness calculations - higher values mean more aggressive effects on fairness. To set it, add it to the scheduling shard spec:
```sh
kubectl edit schedulingshard default
```

```yaml
spec:
  ... # Other configurations
  kValue: 0.5
  usageDBConfig:
    ... # Other configurations
```

### Advanced: Overriding Metrics

> *This configuration should not be changed under normal conditions*

In some cases, the admin might want to configure the scheduler to query different metrics for usage and capacity of certain resources. This can be done with the following config:

```sh
kubectl edit schedulingshard default
```

```yaml
  usageDBConfig:
    extraParams:
      gpuAllocationMetric: kai_queue_allocated_gpus
      cpuAllocationMetric: kai_queue_allocated_cpu_cores
      memoryAllocationMetric: kai_queue_allocated_memory_bytes
      gpuCapacityMetric: sum(kube_node_status_capacity{resource=\"nvidia_com_gpu\"})
      cpuCapacityMetric: sum(kube_node_status_capacity{resource=\"cpu\"})
      memoryCapacityMetric: sum(kube_node_status_capacity{resource=\"memory\"})
```

## Prometheus Configurations

> Using a kai-operated prometheus assumes that the [prometheus operator](https://prometheus-operator.dev/docs/getting-started/installation/) is installed in the cluster

To enable prometheus via kai-operator, apply the following patch:
```sh
kubectl patch config kai-config --type merge -p '{"spec":{"prometheus":{"enabled":true}}}'
```

You can also customize the following configurations:

```
  externalPrometheusHealthProbe	# defines the configuration for external Prometheus connectivity validation, with defaults.
  externalPrometheusUrl	# defines the URL of an external Prometheus instance to use. When set, KAI will not deploy its own Prometheus but will configure ServiceMonitors for the external instance and validate connectivity
  retentionPeriod # defines how long to retain data (e.g., "2w", "1d", "30d")
  sampleInterval # defines the interval of sampling (e.g., "1m", "30s", "5m")
  serviceMonitor # defines ServiceMonitor configuration for KAI services
  storageClassName # defines the name of the storageClass that will be used to store the TSDB data. defaults to "standard".
  storageSize # defines the size of the storage (e.g., "20Gi", "30Gi")
```
