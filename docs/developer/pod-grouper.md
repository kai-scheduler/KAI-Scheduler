# Pod Grouper

## Overview
The Pod Grouper is a component responsible for automatically creating and managing PodGroup resources based on incoming pods. It implements a plugin-based architecture to support different grouping strategies for various workload types. The core function of the Pod Grouper is to ensure that pods belonging to the same logical workload are properly grouped together for gang-scheduling purposes.

### Background: Gang Scheduling
Gang scheduling is a scheduling strategy where a group of related pods must either be scheduled together or not at all. This is crucial for distributed workloads like:

- Machine learning training jobs that require multiple workers to start simultaneously
- Distributed data processing tasks that need all components to be available
- HPC applications that require synchronized startup of all processes

Without gang scheduling, individual pods might be scheduled at different times, leading to resource inefficiency, deadlocks, or application failures.

## PodGroup CRD
The Pod Grouper uses the PodGroup Custom Resource Definition (CRD) to represent a group of related pods that should be scheduled together. This CRD includes:

- `MinMember`: The minimum number of pods that must be scheduled together
- `Queue`: The queue to which the workload belongs
- Scheduling and resource status information
- Phase and condition tracking for the group's lifecycle

While users or third-party tools can manually create PodGroup resources, the Pod Grouper automates this process by analyzing incoming pods and applying appropriate grouping logic based on the pod's characteristics and ownership.

### External PodGroups

Podgrouper can also be told to leave PodGroup membership unchanged. When a pod or any readable object in its owner chain has `kai.scheduler/skip-podgrouper: "true"`, podgrouper does not create or update a PodGroup for that pod and does not patch `pod-group-name` or `kai.scheduler/subgroup-name`.

This is the supported path for externally-created PodGroups. External controllers or manifests still need to:

- Create the `PodGroup` resource explicitly.
- Set `pod-group-name` on the pod template annotations.
- Set `kai.scheduler/subgroup-name` on the pod template labels when using non-default subgroups.

## Plugin Architecture
The Pod Grouper uses a plugin-based architecture similar to the scheduler's plugin framework. Each plugin implements specific grouping logic for different types of workloads:

```mermaid
flowchart TD
    Pod[Incoming Pod] --> FindTopOwner[Find Top Owner]
    FindTopOwner --> Plugins
    
    subgraph Plugins
        DeploymentPlugin[Deployment Plugin]
        JobPlugin[Job Plugin]
        PyTorchJob[PyTorchJob Plugin]
        CustomPlugin[Other Plugins ...]
    end
    
    DeploymentPlugin --> Reconcile
    JobPlugin --> Reconcile
    PyTorchJob --> Reconcile
    CustomPlugin --> Reconcile
    
    subgraph Reconcile
        CreatePG[Create PodGroup if needed]
        UpdatePG[Update PodGroup]
    end
    
    style Pod fill:#f9f9f9,stroke:#333,stroke-width:2px
    style FindTopOwner fill:#ffe6cc,stroke:#333,stroke-width:2px
    style DeploymentPlugin fill:#d5e8d4,stroke:#333,stroke-width:2px
    style JobPlugin fill:#d5e8d4,stroke:#333,stroke-width:2px
    style PyTorchJob fill:#d5e8d4,stroke:#333,stroke-width:2px
    style CustomPlugin fill:#d5e8d4,stroke:#333,stroke-width:2px
    style CreatePG fill:#fff2cc,stroke:#333,stroke-width:2px
    style UpdatePG fill:#fff2cc,stroke:#333,stroke-width:2px
```

### Top Owner Identification
The Pod Grouper identifies the topmost owner of each pod by traversing its owner references. This allows the system to:

1. Group pods that belong to the same parent workload
2. Apply consistent grouping logic based on the parent workload type
3. Handle complex ownership hierarchies (e.g., ReplicaSets owned by Deployments)

For example, a pod created by a ReplicaSet that's part of a Deployment would be grouped based on the Deployment's characteristics rather than the ReplicaSet's.

#### Skipping Top Owner
In some cases, the top owner might not be the appropriate level for grouping. The Pod Grouper supports a "skip top owner" pattern where the second-highest owner is used for grouping instead. This is useful for:
* Multi-tiered deployments
* Custom controllers that delegate to standard Kubernetes resources
* Cases where the topmost owner doesn't contain the relevant scheduling information  

For example, with Argo Workflows, the pod-grouper does not use the topmost Argo Workflow as the grouping key. If an Argo Workflow creates a PyTorch job, the pod-grouper will group the pods according to the PyTorch job specifications rather than the Argo Workflow. This ensures that specialized workloads maintain their appropriate gang-scheduling characteristics even when launched through workflow orchestration systems.
This ability to "look through" orchestration layers allows the pod-grouper to maintain consistent grouping logic across deployment methods, whether a job is created directly or through automation tools.

#### Stopping Owner Traversal (`kai.scheduler/pod-group-root`)
Workflow orchestrators that nest standard Kubernetes objects (for example a `batch/v1 Job` whose `Pod` launches child `batch/v1 Job`s via `ownerReferences` for cascading garbage collection) cannot be distinguished by GVK alone. Adding `kai.scheduler/pod-group-root: "true"` to a `Pod` or any object in its owner chain tells `pod-grouper` to stop walking `ownerReferences` at that object and treat it as the top owner for `PodGroup` creation.

- Kubernetes `ownerReferences` and cascading deletion stay intact.
- `pod-grouper` still creates and manages the `PodGroup` natively using the plugin for that object's GVK (unlike `kai.scheduler/skip-podgrouper: "true"`, which delegates `PodGroup` creation to an external controller).
- Any value other than `"true"` has no effect and normal owner traversal continues.


## Grouping Logic Examples

### Job/BatchJob Grouping
For Job resources, the Pod Grouper:
- Creates a PodGroup matching the Job's identity
- Sets MinMember to 1 by default - native k8s batch jobs usually do not require gang scheduling
- Sets the priority class of the PodGroup to "Train", to allow it to go over-quota

### Deployment Grouping
For Deployment resources, the Pod Grouper:
- Creates a single PodGroup per deployment, named `pg-<deployment-name>-<deployment-uid>`, with MinMember 1
- Overrides MinMember from the `kai.scheduler/batch-min-member` annotation on the deployment
- Sets the default priority class to "Inference", as that's the usual use case for them

Setting `--deployment-gang-schedule=false` (`podGrouper.args.gangScheduleDeployment` in the KAI config) restores the
legacy behavior of a PodGroup per pod. Deployments whose pods already belong to a PodGroup per pod keep that layout even
when the flag is enabled, so that running pods aren't re-parented during an upgrade.

### MPI Job Grouping
For MPI workloads:
- Infer gang scheduling requirements from  schedulingPolicy.minAvailable, otherwise use all the replicas
- Use "Train" priority class by default

### JobSet Grouping
For JobSet workloads, a single PodGroup is created per JobSet with a two-level SubGroup hierarchy: one parent SubGroup per replicatedJob and one leaf SubGroup per replica. Pods are routed to their leaf via the standard JobSet labels `jobset.sigs.k8s.io/replicatedjob-name` and `jobset.sigs.k8s.io/job-index`.

- PodGroup name: `pg-<jobset-name>-<jobset-uid>`
- Root `minSubGroup`:
  - The number of replicatedJobs without `dependsOn` (the initial wave), and at least 1, when any replicatedJob has a non-empty `dependsOn`. JobSet treats `dependsOn` and `startupPolicy` as mutually exclusive. This value is taken from the JobSet spec and does not rise when a later wave starts, so a dependent replicatedJob that begins running joins the PodGroup as elastic capacity above the root threshold. See [JobSet dependsOn](../batch/README.md#jobset-dependson).
  - `1` when `spec.startupPolicy.startupPolicyOrder` is `InOrder` (the JobSet controller creates one replicatedJob at a time; the scheduler must not block waiting on pods that don't exist yet).
  - `len(spec.replicatedJobs)` otherwise (AnyOrder default).
  - Overridable via the `kai.scheduler/batch-min-member` annotation on the JobSet. The annotation is applied first, so it wins over the `dependsOn` and `startupPolicy` rules.
- Per-replicatedJob parent SubGroup name: `<replicatedJob-name>`, with `minSubGroup = replicas`.
- Per-replica leaf SubGroup name: `<replicatedJob-name>-replica-<job-index>`, with `minMember` defaulting to `template.spec.parallelism`. Override per replicatedJob by setting `kai.scheduler/batch-min-member` on `replicatedJobs[].template.metadata.annotations`; values exceeding `parallelism` are accepted and logged.
- Topology constraints are read from two scopes:
  - On the JobSet's own `metadata.annotations` — `kai.scheduler/topology`, `kai.scheduler/topology-required-placement`, `kai.scheduler/topology-preferred-placement` — populate the root PodGroup's `topologyConstraint` (handled by the default grouper).
  - On `replicatedJobs[].template.metadata.annotations` — the same three keys — populate every leaf SubGroup's `topologyConstraint` for that replicatedJob. Parent SubGroups never carry topology. The two scopes are independent: a JobSet can constrain the workload to one topology level while constraining each replica's gang to a tighter level.
- Uses default priority class from DefaultGrouper.

### Pod Grouping
For pods with no owner, a "Train"-priority PodGroup with MinMember=1 is created.

### Overriding default priority class
While priority class is inferred from the workload types, this default can usually be overridden by using labels: adding the `priorityClassName` on the Top Owner, or the Pod itself, will override whatever default is used for the workload.

## PodGroup CRD Documentation

The PodGroup CRD includes the following key fields:

### Spec Fields
- `minMember`: Minimum number of pods required for scheduling. Mutually exclusive with `minSubGroup`
- `minSubGroup`: Minimum number of direct child SubGroups required for hierarchical elastic gang scheduling. Mutually exclusive with `minMember`
- `queue`: Queue name for resource allocation
- `priorityClassName`: Priority of the PodGroup
- `subGroups`: Logical subsets of pods. Leaf SubGroups use `minMember`; mid-level SubGroups can use `minSubGroup`
- `markUnschedulable`: Whether to mark pods as unschedulable after failed scheduling attempts
- `schedulingBackoff`: Number of cycles before marking the podgroup as unschedulable. Currently supports only 1 or -1 (no backoff)

### Unschedulable Explanations
The PodGroup CRD includes detailed explanations when jobs cannot be scheduled, including:
- Resource quota details
- Queue limits and usage
- Requested vs. available resources
- Preemptible vs. non-preemptible resource information

This structured information helps users and automation systems understand and respond to scheduling failures.
 ## Example Plugin

``` Go
// CustomJobPodGroupPlugin implements grouping logic for custom job resources

type CustomJobPodGrouper struct {
	*defaultgrouper.DefaultGrouper
}

func NewCustomJobGrouper(defaultGrouper *defaultgrouper.DefaultGrouper) *CustomJobPodGrouper {
	return &CustomJobPodGrouper{
		defaultGrouper,
	}
}

func (cjg *CustomJobPodGrouper) Name() string {
	return "Custom Job Grouper"
}

func (cjg *CustomJobPodGrouper) CustomJobPodGroupMetadata(
	topOwner *unstructured.Unstructured, pod *v1.Pod, otherOwners ...*metav1.PartialObjectMetadata,
) (*podgroup.Metadata, error) {
	// It's useful to use the default implementation to get the default metadata,
	// and then override the fields that are specific to custom jobs.
	podGroupMetadata, err := cjg.DefaultGrouper.GetPodGroupMetadata(topOwner, pod)
	if err != nil {
		return nil, err
	}

	// Extract minAvailable from the spec if it exists
	minAvailable, found, err := unstructured.NestedInt64(topOwner.Object, "spec", "minAvailable")
	if err != nil {
		return nil, fmt.Errorf("error extracting minAvailable from spec: %w", err)
	}

	// Override the minMember if minAvailable was found
	if found && minAvailable > 0 {
		podGroupMetadata.MinAvailable = int32(minAvailable)
		return podGroupMetadata, nil
	}

	// Fallback to replicas field if minAvailable is not set
	replicas, found, err := unstructured.NestedInt64(topOwner.Object, "spec", "replicas")
	if err != nil {
		return nil, fmt.Errorf("error extracting replicas from spec: %w", err)
	}

	if found && replicas > 0 {
		podGroupMetadata.MinAvailable = int32(replicas)
		return podGroupMetadata, nil
	}

	// Otherwise keep the default minMember from the default implementation
	return podGroupMetadata, nil
}
```

To register your plugin, edit `pkg/podgrouper/podgrouper/hub/hub.go` and add the following entry to the supportedTypes slice:
``` Go 
defaultGrouper := defaultgrouper.NewDefaultGrouper(queueLabelKey)
table := supportedTypes{
    {
        Group:   "example.com",
        Version: "v1",
        Kind:    "CustomJob",
    }: customjob.NewCustomJobGrouper(defaultGrouper),
    ...
}
```

### Things that are easy to miss
- Embed or reuse `defaultgrouper` and `minmember` instead of reimplementing min-member and priority logic.
- Add RBAC markers (`+kubebuilder:rbac`) for the new kind in `hub/hub.go`, including `/finalizers` with `patch;update;create`, then run `make manifests`. Without them the podgrouper cannot read the owner at runtime.
- `plugins/skiptopowner` lets a workload stop owner traversal at a given kind; check it before special-casing in a new plugin.
- Unit tests go next to the plugin. For workloads from a third-party operator, add an e2e under `test/e2e/suites/integrations` (setup scripts in `hack/third_party_integrations`). The controller's Ginkgo + envtest suite is `pod_controller_test.go` / `suite_test.go`.
