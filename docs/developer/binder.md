# Binder

## Overview
The Binder is a controller responsible for handling the pod binding process in Kubernetes. The binding process involves actually placing a pod on its selected node, as well as it's dependencies - volumes, resource claims, etc.

### Why a Separate Binder?

Traditional Kubernetes schedulers handle both node selection and binding within the same component. However, this approach has several limitations:

1. **Error Resilience**: The binding process can fail for various reasons (node state changes, resource contention, API server issues). When this happens in a monolithic scheduler, it might affect the scheduling of other pods.

2. **Performance**: Binding operations involve multiple API calls and can be slow, especially when handling Dynamic Resource Allocation (DRA) or other dependencies, such as volumes. Having the scheduler wait for these operations to complete reduces its throughput.

3. **Retry Management**: Failed bindings often need sophisticated retry mechanisms with exponential backoff, which adds complexity to the scheduler.

By separating the binding logic into its own controller, the scheduler can quickly move on to schedule other pods while the binder handles the potentially slow or error-prone binding process asynchronously.

### Asynchronous binding over gRPC

The scheduler and binder run in separate Deployments. Each active scheduler shard opens
one bidirectional stream to the binder Service on port 9443. The operator creates
the `kai-binding-tls` Secret and projects each role's private key, certificate and
peer certificate into `/etc/kai/binding`. Both peers authenticate with mTLS.
The scheduler accepts `--binder-address`, the binder accepts `--binding-address`,
and both accept `--binding-cert-dir`.

1. The scheduler records a deep copy of the placement in memory and returns to the
   scheduling cycle. This includes the Pod UID, target node, GPU groups, DRA claims,
   NUMA predictions and plugin annotations. The next snapshot accounts for this
   placement immediately. A full queue or invalid submission returns an error locally.
2. A background sender coalesces unsent changes per Pod UID. The protocol uses
   `kai.binding.v1.Binder/Sync` with protobuf `BytesValue` messages containing JSON.
   The shared `v1alpha2.BindRequest` type is the in-memory payload. The scheduler
   does not create a Kubernetes object for the request.
3. The binder indexes the placement by Pod UID and GPU group. Workers run in parallel
   across Pods. Each worker checks the current Pod UID, scheduler name and target
   against the API server, runs the binding plugins and calls `pods/binding` with
   UID and resource version preconditions. Kubernetes commits the selected node
   and the original scheduler timestamp in `kai.scheduler/allocated-at` together.
4. Status travels back on the same stream. Failed attempts use the request's backoff
   policy. A terminal failure releases the scheduler's assumption for another cycle.
   Success stays accounted for until the Pod watch catches up. Fractional GPU and
   DRA decisions remain available for dependent informers until the Pod terminates.

#### Replacements and failure handling

A changed decision for a pending Pod gets a new operation ID and a higher generation.
A duplicate submission keeps its identity. The binder cancels a superseded attempt
and serializes its rollback with the next attempt for that UID. Replies and retirement
messages are conditional on the operation ID. Removing a target node before binding
allows the scheduler to choose another node. A committed Pod cannot be moved by a
later decision. The Pod's actual node wins if the old bind commits during replacement.

A lost binding response triggers an uncached read. A matching Pod on the chosen node
confirms success. If the Pod is still unbound at the submitted resource version, the
binder invalidates that version before rollback. An inconclusive read or write keeps
the allocation and retries. A new Pod with the same name has a different UID.

#### Recovery and rollout

| Event | Recovery |
| --- | --- |
| Scheduler restarts | Accepted work continues in the binder. The new scheduler imports that shard's requests before scheduling. An unsent decision can be recomputed from the pending Pod. |
| Binder restarts | The scheduler replays its pending requests and outstanding removals. The binder waits for replay from the configured active shards before reservation cleanup and binding. A missing shard delays that startup step. |
| Stream disconnects | The scheduler pauses new snapshots while disconnected. Reconnection exchanges both snapshots before resuming ordered updates. |
| Both copies disappear | Kubernetes retains committed bindings. Pending Pods can be scheduled again. In-flight decisions and retry counters can be lost. |

No durable request log is maintained. Plugin side effects can be replayed after an
interruption, so plugins must tolerate repeated attempts. During an upgrade from
the CR-based transport, pause new scheduling and let the old binder finish outstanding
requests before switching the two workloads. The gRPC binder does not watch old
BindRequest objects.

## Extending the binder

### Binder Plugins

The binder uses a plugin-based architecture that allows for extending its functionality without modifying core binding logic. Plugins can participate in different stages of the binding process and implement specialized handling for various resource types or pod requirements.

#### Plugin Interface

All binder plugins must implement the following interface:

```go
type Plugin interface {
    // Name returns the name of the plugin
    Name() string
    
    // Validate checks if the pod configuration is valid for this plugin
    Validate(*v1.Pod) error
    
    // Mutate allows the plugin to modify the pod before scheduling
    Mutate(*v1.Pod) error
    
    // PreBind is called before the pod is bound to a node and can perform
    // additional setup operations required for successful binding
    PreBind(ctx context.Context, pod *v1.Pod, node *v1.Node, 
            bindRequest *v1alpha2.BindRequest, state *state.BindingState) error
    
    // PostBind is called after the pod is successfully bound to a node
    // and can perform cleanup or logging operations
    PostBind(ctx context.Context, pod *v1.Pod, node *v1.Node, 
             bindRequest *v1alpha2.BindRequest, state *state.BindingState)
}
```

Each method serves a specific purpose in the binding lifecycle:

- **Name**: Returns the unique identifier of the plugin.
- **Validate**: Verifies that pod configuration is valid for this plugin's concerns. For example, the GPU plugin validates that GPU resource requests are properly specified.
- **Mutate**: Allows the plugin to modify the pod spec before binding, such as injecting environment variables or container settings.
- **PreBind**: Executes before binding occurs and can perform prerequisite operations like volume or resource claim allocation.
- **PostBind**: Runs after successful binding for cleanup or logging purposes.

### Configuration

Binder plugins can be configured through `spec.binder.plugins` in the KAI `Config` CR or through Helm values under `binder.plugins`. The operator serializes the resolved configuration into the binder process `--plugins` argument. Binder plugin configuration is not stored in a ConfigMap.

Each plugin entry has the following fields:

```yaml
enabled: true
priority: 300
arguments:
  key: value
```

- `enabled`: Whether the plugin should run. Defaults to `true`.
- `priority`: Higher priority plugins run first. Plugins with equal priority are ordered by plugin name.
- `arguments`: String key-value arguments passed to the plugin builder.

The binder defaulting logic starts with the built-in defaults and merges user overrides:

- Omitted built-in plugins keep their default settings.
- `enabled` and `priority` are merged independently.
- If `arguments` is specified for a plugin, it replaces that plugin's default arguments.
- A configured plugin that is not part of the built-in default set defaults to `enabled: true` and priority `0`. The binder binary must register a matching plugin builder for that plugin name.

### Default Plugins

The current default binder plugins are:

| Plugin | Priority | Arguments | Purpose |
| --- | ---: | --- | --- |
| `volumebinding` | 300 | `bindTimeoutSeconds: "120"` | Handles Kubernetes persistent volume binding before pod bind. |
| `dynamicresources` | 200 | `bindTimeoutSeconds: "120"` | Handles Kubernetes Dynamic Resource Allocation claim binding before pod bind. |
| `gpusharing` | 100 | `cdiEnabled: "false"` | Handles fractional GPU pod mutation needed for GPU sharing. |
| `hamicore` | 50 |  | Optional HAMI-core GPU virtualization for fractional GPU pods. Depends on `gpusharing`. Disabled by default. |

For operator-managed deployments, the operator sets the `gpusharing` `cdiEnabled` argument from `spec.binder.cdiEnabled`. If `spec.binder.cdiEnabled` is unset, the operator attempts to auto-detect CDI from the NVIDIA GPU Operator `ClusterPolicy`. Enable `hamicore` to opt into HAMI-core GPU memory limits.

When `hamicore` is enabled in `spec.binder.plugins`, the operator also passes `--hami-core-enabled=true` to the admission service. No separate admission configuration is required. The admission `hamicore` plugin runs after `gpusharing` and injects the `CUDA_DEVICE_MEMORY_LIMIT` environment variable into fractional GPU pods; the binder `hamicore` plugin writes the limit value into the GPU sharing ConfigMap at bind time.

If admission is run outside the operator (for example, for local development), pass `--hami-core-enabled=true` to the admission binary when the binder `hamicore` plugin is enabled.

### Config Examples

Disable the GPU sharing plugin:

```yaml
apiVersion: kai.scheduler/v1
kind: Config
spec:
  binder:
    plugins:
      gpusharing:
        enabled: false
```

Change the volume binding timeout:

```yaml
apiVersion: kai.scheduler/v1
kind: Config
spec:
  binder:
    plugins:
      volumebinding:
        arguments:
          bindTimeoutSeconds: "60"
```

Change plugin ordering:

```yaml
apiVersion: kai.scheduler/v1
kind: Config
spec:
  binder:
    plugins:
      dynamicresources:
        priority: 400
      volumebinding:
        priority: 300
```

Enable HAMI-core GPU memory limits for fractional GPU pods:

```yaml
apiVersion: kai.scheduler/v1
kind: Config
spec:
  binder:
    plugins:
      hamicore:
        enabled: true
```

Helm equivalent:

```yaml
binder:
  plugins:
    hamicore:
      enabled: true
```

Equivalent Helm values:

```yaml
binder:
  plugins:
    gpusharing:
      enabled: false
    volumebinding:
      arguments:
        bindTimeoutSeconds: "60"
```

The binder binary also accepts plugin configuration directly as JSON:

```bash
--plugins='{"gpusharing":{"enabled":false}}'
```

### Built-In Plugins

#### Volume Binding Plugin

The volume binding plugin handles Kubernetes persistent volume binding work before the final pod bind. It uses the `bindTimeoutSeconds` argument to control how long it waits for binding operations.

#### Dynamic Resources Plugin

The dynamic resources plugin handles Kubernetes Dynamic Resource Allocation resources. It processes resource claim allocations from the `BindRequest` and updates the relevant resource claims before the pod is bound. It also uses the `bindTimeoutSeconds` argument.

#### GPU Sharing Plugin

The GPU sharing plugin handles fractional GPU assignments. For shared GPU allocations it creates the required GPU sharing ConfigMaps and sets the NVIDIA visible devices and GPU portion information on the target container.

#### HAMI-core Plugin

The HAMI-core plugin is disabled by default and **requires `gpusharing` to be enabled**. It is split across admission and binder:

| Component | Responsibility |
| --- | --- |
| Admission `hamicore` | Injects `CUDA_DEVICE_MEMORY_LIMIT` into the fractional GPU container (ConfigMap key reference, optional). Uses the capabilities ConfigMap name set by the `gpusharing` admission plugin. |
| Binder `hamicore` | At PreBind, writes the computed limit into that ConfigMap from node label `nvidia.com/gpu.memory` and `BindRequest.spec.receivedGPU.portion`. |

Fractional pods created while `hamicore` is disabled do not receive this environment variable. Enabling `hamicore` affects only pods admitted after the change.

Setting `CUDA_DEVICE_MEMORY_LIMIT` does not by itself enforce memory inside the container. For enforcement, deploy [KAI-resource-isolator](https://github.com/Project-HAMi/KAI-resource-isolator) alongside KAI Scheduler so HAMi-core can apply the limit at runtime. See [GPU Sharing — Enforcing GPU memory limits](../gpu-sharing/README.md#enforcing-gpu-memory-limits-optional).

### Creating Custom Plugins

To create a custom binder plugin:

1. Implement the `Plugin` interface.
2. Register a plugin builder with the binder plugin registry using the same name that users will configure.
3. Define and validate the plugin's expected string arguments.
4. Ensure the plugin handles errors gracefully and provides clear error messages.

Custom plugins can address specialized use cases such as:
- Network configuration and policy enforcement
- Custom resource binding and setup
- Integration with external systems
- Advanced validation and mutation based on organizational policies