// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package dynamicresources

import (
	"context"
	"fmt"
	"maps"
	"strings"

	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/component-helpers/scheduling/corev1/nodeaffinity"
	"k8s.io/dynamic-resource-allocation/cel"
	"k8s.io/dynamic-resource-allocation/deviceclass/extendedresourcecache"
	"k8s.io/dynamic-resource-allocation/structured"
	ksf "k8s.io/kube-scheduler/framework"
	k8splfeature "k8s.io/kubernetes/pkg/scheduler/framework/plugins/feature"

	featuregates "github.com/kai-scheduler/KAI-scheduler/pkg/common/feature_gates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/k8s_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/api/constants"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
	"github.com/kai-scheduler/api/utilities/resources"
)

const (
	defaultMaxCelCacheEntries = 10
	maxCelCacheEntriesKey     = "maxCelCacheEntries"
)

// draPlugin keeps claim reservations in a session-local view; BindRequests carry
// the desired allocations to the binder. Cache assumptions here are speculative
// scheduling state and do not imply that an API write has already completed.
//
// Ordinary claims already have API objects and use the session assume cache.
// Extended resources share one Pod-owned implicit claim, which the binder may
// not have created yet. Only a missing implicit claim needs a synthetic placeholder
// tracked in flight; an existing implicit claim uses the same cache as ordinary claims.
// Rollback data stays in task metadata, BindRequests and the immutable session snapshot.
type draPlugin struct {
	manager                     ksf.SharedDRAManager
	celCache                    *cel.Cache
	allocatorFeatures           structured.Features
	queueLabelKey               string
	deviceClassByResource       *extendedresourcecache.ExtendedResourceCache
	existingExtendedClaimsByPod map[types.UID]types.NamespacedName
	// isTaskAllocationOnNodeOverCapacity checks a pod's queue capacity for a placement on a node.
	isTaskAllocationOnNodeOverCapacity api.IsTaskAllocationOverCapacityFn

	// allocator was built for allocatorTask at claim tracker generation allocatorGeneration.
	// Building one clones the allocated state and lists every slice, so it is reused across nodes
	// until the task or a claim changes. Not safe for concurrent use.
	allocator           structured.Allocator
	allocatorTask       common_info.PodID
	allocatorGeneration uint64
}

// generationTracker is a ResourceClaimTracker that reports when its allocated state changes.
type generationTracker interface {
	Generation() uint64
}

// +kubebuilder:rbac:groups="resource.k8s.io",resources=deviceclasses;resourceslices;resourceclaims,verbs=get;list;watch

// allocatorFeatures maps the upstream scheduler feature gates to the
// structured allocator's Features, mirroring
// k8s.io/kubernetes/pkg/scheduler/framework/plugins/dynamicresources.AllocatorFeatures.
func allocatorFeatures(features k8splfeature.Features) structured.Features {
	return structured.Features{
		AdminAccess:            features.EnableDRAAdminAccess,
		PrioritizedList:        features.EnableDRAPrioritizedList,
		PartitionableDevices:   features.EnableDRAPartitionableDevices,
		DeviceTaints:           features.EnableDRADeviceTaints,
		DeviceBindingAndStatus: features.EnableDRADeviceBindingConditions && features.EnableDRAResourceClaimDeviceStatus,
		ConsumableCapacity:     features.EnableDRAConsumableCapacity,
	}
}

func New(pluginArgs framework.PluginArguments) framework.Plugin {
	maxCelCacheEntries, err := pluginArgs.GetInt(maxCelCacheEntriesKey, defaultMaxCelCacheEntries)
	if err != nil {
		log.InfraLogger.Warningf("Failed to parse %s as int: %v, err: %v.\n Using default value of: %d",
			maxCelCacheEntriesKey, err, defaultMaxCelCacheEntries)
	}

	features := k8s_utils.GetK8sFeatures()
	return &draPlugin{
		celCache:          cel.NewCache(maxCelCacheEntries, cel.Features{EnableConsumableCapacity: features.EnableDRAConsumableCapacity}),
		allocatorFeatures: allocatorFeatures(features),
	}
}

func (drap *draPlugin) Name() string {
	return "dynamicresources"
}

func (drap *draPlugin) OnSessionOpen(ssn *framework.Session) {
	drap.queueLabelKey = ssn.SchedulerParams.QueueLabelKey
	drap.deviceClassByResource = ssn.ClusterInfo.DeviceClassByResource
	drap.isTaskAllocationOnNodeOverCapacity = ssn.IsTaskAllocationOnNodeOverCapacityFn

	k8sPlugins := ssn.InternalK8sPlugins()
	if k8sPlugins != nil && k8sPlugins.ResourceSliceTracker != nil {
		drap.manager = k8s_utils.NewSessionDRAManager(
			ssn.ClusterInfo.ResourceClaims,
			k8sPlugins.ResourceSliceTracker,
			k8sPlugins.InformerFactory,
		)
		k8sPlugins.SessionDRAManager = drap.manager
	}

	ssn.AddEventHandler(&framework.EventHandler{
		AllocateFunc:   drap.allocateHandlerFn(ssn),
		DeallocateFunc: drap.deallocateHandlerFn(ssn),
	})

	drap.assumePendingClaims(ssn)

	ssn.AddPrePredicateFn(drap.preFilter)
	ssn.AddPredicateFn(drap.filter)
}

func (drap *draPlugin) assumePendingClaims(ssn *framework.Session) {
	extendedResourceClaims := indexExtendedClaimsByPod(ssn.ClusterInfo.ResourceClaims)
	drap.mapExtendedClaims(extendedResourceClaims)

	for _, podGroup := range ssn.ClusterInfo.PodGroupInfos {
		for _, pod := range podGroup.GetAllPodsMap() {
			// Link persisted implicit claims to tasks even without a BindRequest,
			// so speculative eviction can release their reservations.
			if claim := extendedResourceClaims[pod.Pod.UID]; claim != nil && claim.Status.Allocation != nil {
				drap.setExtendedClaimInfo(pod, claim)
			}
			if pod.BindRequest == nil {
				continue
			}
			if pod.Pod.Status.Phase == v1.PodSucceeded || pod.Pod.Status.Phase == v1.PodFailed {
				// If the pod has already succeeded or failed, the resources are freed and we can skip assuming pending claims
				continue
			}
			spec := &pod.BindRequest.BindRequest.Spec
			for _, claim := range spec.ResourceClaimAllocations {
				err := drap.assumePendingClaim(&claim, pod.Pod)
				if err != nil {
					log.InfraLogger.Errorf("Failed to assume pending claim %s for pod %s/%s: %v", claim.Name, pod.Namespace, pod.Name, err)
				}
			}
			err := drap.assumePendingExtendedResourceClaim(pod, spec.ExtendedResourceClaimAllocation, extendedResourceClaims[pod.Pod.UID])
			if err != nil {
				log.InfraLogger.Errorf("Failed to assume pending extended resource claim for pod %s/%s: %v", pod.Namespace, pod.Name, err)
			}
		}
	}
}

func (drap *draPlugin) mapExtendedClaims(extendedResourceClaims map[types.UID]*resourceapi.ResourceClaim) {
	drap.existingExtendedClaimsByPod = make(map[types.UID]types.NamespacedName, len(extendedResourceClaims))
	for uid, claim := range extendedResourceClaims {
		drap.existingExtendedClaimsByPod[uid] = types.NamespacedName{Namespace: claim.Namespace, Name: claim.Name}
	}
}

func (drap *draPlugin) assumePendingClaim(claim *schedulingv1alpha2.ResourceClaimAllocation, pod *v1.Pod) error {
	claimName := ""
	for _, podClaim := range pod.Spec.ResourceClaims {
		if podClaim.Name == claim.Name {
			var err error
			claimName, err = resources.GetResourceClaimName(pod, &podClaim)
			if err != nil {
				return fmt.Errorf("failed to get claim name for pod %s/%s: %v", pod.Namespace, pod.Name, err)
			}
			break
		}
	}

	if claimName == "" {
		return fmt.Errorf("claim reference %s from bind request not found in pod %s/%s, pod's claims: %v",
			claim.Name, pod.Namespace, pod.Name, pod.Spec.ResourceClaims)
	}

	claimObject, err := drap.manager.ResourceClaims().Get(pod.Namespace, claimName)
	if err != nil {
		return fmt.Errorf("failed to get resource claim %s/%s: %v", pod.Namespace, claim.Name, err)
	}

	updatedClaim := claimObject.DeepCopy()
	// An existing allocation can have another pending consumer. Record every
	// consumer so evicting one does not release a claim still needed by others.
	resources.UpsertReservedFor(updatedClaim, pod)
	// The current session allocation wins over an older BindRequest payload.
	if updatedClaim.Status.Allocation == nil {
		updatedClaim.Status.Allocation = claim.Allocation.DeepCopy()
	}

	return drap.manager.ResourceClaims().AssumeClaimAfterAPICall(updatedClaim)
}

func (drap *draPlugin) assumePendingExtendedResourceClaim(
	task *pod_info.PodInfo, claimAllocation *schedulingv1alpha2.ExtendedResourceClaimAllocation, claim *resourceapi.ResourceClaim,
) error {
	pod := task.Pod
	if claimAllocation == nil || claimAllocation.Allocation == nil {
		return nil
	}
	if drap.manager == nil {
		return fmt.Errorf("DRA manager is unavailable")
	}
	// The binder can be before claim creation, between creation and allocation,
	// or already finished. Only the first case needs a synthetic claim.
	if claim == nil {
		claim = buildSpecialClaim(pod)
		claim.Spec.Devices.Requests = claimAllocation.DeviceRequests
	} else {
		claim = claim.DeepCopy()
	}

	if claim.Status.Allocation == nil {
		claim.Status.Allocation = claimAllocation.Allocation.DeepCopy()
	}
	resources.UpsertReservedFor(claim, pod)
	if err := drap.assumeExtendedClaim(pod, claim); err != nil {
		return err
	}
	drap.setExtendedClaimInfo(task, claim)
	return nil
}

func (drap *draPlugin) preFilter(task *pod_info.PodInfo, job *podgroup_info.PodGroupInfo) error {
	// Resource slices come from a live tracker; refresh them once per task, as kube-scheduler does.
	drap.allocator = nil

	pod := task.Pod

	hasStandardClaims := len(pod.Spec.ResourceClaims) > 0
	hasDRAExtResources := hasDeviceClassMappedExtendedResources(pod, drap.deviceClassByResource)

	if !hasStandardClaims && !hasDRAExtResources {
		return nil
	}

	if !featuregates.DynamicResourcesEnabled() {
		var resourceClaimNames []string
		for _, claim := range pod.Spec.ResourceClaims {
			resourceClaimNames = append(resourceClaimNames, claim.Name)
		}
		return fmt.Errorf("pod %s/%s cannot be scheduled, it references resource claims <%v> "+
			"while dynamic resource allocation is not available in the cluster",
			task.Namespace, task.Name, strings.Join(resourceClaimNames, ", "))
	}

	if drap.manager == nil {
		return fmt.Errorf("pod %s/%s requires DRA (resource claims or DRA-backed extended resources) but DRA manager is not initialized",
			task.Namespace, task.Name)
	}

	for _, podClaim := range pod.Spec.ResourceClaims {
		claimName, err := resources.GetResourceClaimName(pod, &podClaim)
		if err != nil {
			return err
		}

		claim, err := drap.manager.ResourceClaims().Get(pod.Namespace, claimName)
		if err != nil {
			return fmt.Errorf("failed to get resource claim %s/%s: %v",
				pod.Namespace, claimName, err)
		}

		if len(claim.Status.ReservedFor) >= resourceapi.ResourceClaimReservedForMaxSize {
			return fmt.Errorf("resource claim %s/%s has reached its maximum number of consumers (%d)",
				pod.Namespace, claimName, resourceapi.ResourceClaimReservedForMaxSize)
		}

		if err := drap.validateSharedGpuClaimQueueLabel(job, &podClaim, claim); err != nil {
			return fmt.Errorf("pod %s/%s cannot be scheduled: %v", task.Namespace, task.Name, err)
		}

		if claim.Status.Allocation != nil {
			continue
		}

		for _, request := range claim.Spec.Devices.Requests {
			if request.Exactly == nil {
				continue
			}
			if _, err := drap.manager.DeviceClasses().Get(request.Exactly.DeviceClassName); err != nil {
				return fmt.Errorf("device class %s does not exist for claim %s/%s request %s",
					request.Exactly.DeviceClassName, pod.Namespace, claimName, request.Name)
			}
		}
	}

	if hasDRAExtResources && task.ExtendedResourceClaim == nil {
		task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{}
	}

	return nil
}

func (drap *draPlugin) filter(task *pod_info.PodInfo, job *podgroup_info.PodGroupInfo, nodeInfo *node_info.NodeInfo) error {
	pod := task.Pod

	hasDRAExtResources := task.ExtendedResourceClaim != nil
	if !hasDRAExtResources && (len(pod.Spec.ResourceClaims) == 0 || drap.manager == nil) {
		return nil
	}

	// claimsOnNode are the pod's claims as they are or would be allocated on the node.
	var claimsToAllocate, claimsOnNode []*resourceapi.ResourceClaim
	for _, podClaim := range pod.Spec.ResourceClaims {
		claimName, err := resources.GetResourceClaimName(pod, &podClaim)
		if err != nil {
			return err
		}

		claim, err := drap.manager.ResourceClaims().Get(pod.Namespace, claimName)
		if err != nil {
			return fmt.Errorf("failed to get resource claim %s/%s: %v", pod.Namespace, claimName, err)
		}

		if claim.Status.Allocation != nil {
			if claim.Status.Allocation.NodeSelector != nil {
				ns, err := nodeaffinity.NewNodeSelector(claim.Status.Allocation.NodeSelector)
				if err != nil {
					return fmt.Errorf("failed to parse node selector for claim %s/%s: %v",
						pod.Namespace, claimName, err)
				}
				if !ns.Match(nodeInfo.Node) {
					return fmt.Errorf("claim %s/%s node selector does not match node %s",
						claim.Namespace, claim.Name, nodeInfo.Name)
				}
			}
			claimsOnNode = append(claimsOnNode, claim)
			continue
		}

		claimsToAllocate = append(claimsToAllocate, claim)
	}

	if hasDRAExtResources {
		extResources := podExtendedResourcesNeedingDRA(task, nodeInfo, drap.deviceClassByResource)
		if len(extResources) > 0 {
			// containerMappings are not needed for fit-checking; they are recomputed in allocateExtendedResourceClaim.
			deviceRequests, _ := createRequestsAndMappings(pod, extResources, drap.deviceClassByResource)
			specialClaim := buildSpecialClaim(pod)
			specialClaim.Spec.Devices.Requests = deviceRequests
			claimsToAllocate = append(claimsToAllocate, specialClaim)
		}
	}

	if len(claimsToAllocate) == 0 {
		return drap.checkDraGpusOnNode(task, job, nodeInfo, claimsOnNode)
	}

	allocator, err := drap.sessionAllocator(task.UID)
	if err != nil {
		return err
	}

	results, err := allocator.Allocate(context.Background(), nodeInfo.Node, claimsToAllocate)
	if err != nil {
		return fmt.Errorf("cannot allocate DRA claims on node %s: %v", nodeInfo.Name, err)
	}
	if len(results) != len(claimsToAllocate) {
		return fmt.Errorf("cannot allocate all DRA claims on node %s", nodeInfo.Name)
	}

	for i, claim := range claimsToAllocate {
		claimOnNode := *claim
		claimOnNode.Status.Allocation = &results[i]
		claimsOnNode = append(claimsOnNode, &claimOnNode)
	}
	return drap.checkDraGpusOnNode(task, job, nodeInfo, claimsOnNode)
}

// checkDraGpusOnNode records on the pod the DRA GPU devices it gets on the node, counted from
// claimsOnNode, its claims as they are or would be allocated there. An "All" request gets every
// matching device on the node but counts as one device until it is allocated, so this count can be
// higher than the pod's GpuRequirement. In that case the capacity checks that ran before this filter
// counted too few GPUs, so the pod's queue capacity is checked again with the recorded count.
func (drap *draPlugin) checkDraGpusOnNode(task *pod_info.PodInfo, job *podgroup_info.PodGroupInfo,
	nodeInfo *node_info.NodeInfo, claimsOnNode []*resourceapi.ResourceClaim,
) error {
	draGpus := resources.ExtractDRAGPUResourcesFromClaims(claimsOnNode)
	if maps.Equal(draGpus, task.GpuRequirement.DraGpuCounts()) {
		task.SetDraGpusOnNode(nodeInfo.Name, nil)
		return nil
	}
	task.SetDraGpusOnNode(nodeInfo.Name, draGpus)

	if result := drap.isTaskAllocationOnNodeOverCapacity(task, job, nodeInfo); !result.IsSchedulable {
		devices := int64(0)
		for _, count := range draGpus {
			devices += count
		}
		return fmt.Errorf("pod %s/%s would get %d DRA GPU devices on node %s, which is over its queue capacity: %s",
			task.Namespace, task.Name, devices, nodeInfo.Name, result.Message)
	}
	return nil
}

// validateSharedGpuClaimQueueLabel validates that shared GPU DRA claims (non-template claims) have the correct queue label.
// Template claims are created per-pod and don't need queue validation.
// Shared GPU claims can be used by multiple pods and must have the correct queue label to be scheduled.
func (drap *draPlugin) validateSharedGpuClaimQueueLabel(
	job *podgroup_info.PodGroupInfo,
	podClaim *v1.PodResourceClaim,
	claim *resourceapi.ResourceClaim,
) error {
	if podClaim.ResourceClaimTemplateName != nil {
		return nil
	}

	if !resources.IsGpuResourceClaim(claim) {
		return nil
	}

	expectedQueue := string(job.Queue)
	claimQueueLabel := claim.Labels[drap.queueLabelKey]

	if claimQueueLabel == "" {
		return fmt.Errorf("DRA claim %s is a shared GPU claim but does not have a queue label (%s)",
			claim.Name, constants.DefaultQueueLabel)
	}

	if claimQueueLabel != expectedQueue {
		return fmt.Errorf("DRA claim %s is a shared GPU claim with wrong queue label (expected queue: %s, claim queue label: %s)",
			claim.Name, expectedQueue, claimQueueLabel)
	}

	return nil
}

func (drap *draPlugin) allocateHandlerFn(ssn *framework.Session) func(event *framework.Event) {
	// Assuming this pod already passed Filter for this Node -
	// we can add it to the reservedFor list and also call allocator if needed.
	return func(event *framework.Event) {
		pod := event.Task.Pod
		nodeName := event.Task.NodeName
		node := ssn.ClusterInfo.Nodes[nodeName].Node
		nodeInfo := ssn.ClusterInfo.Nodes[nodeName]

		for _, podClaim := range pod.Spec.ResourceClaims {
			err := drap.allocateResourceClaim(event.Task, &podClaim, node)
			if err != nil {
				log.InfraLogger.Errorf("Failed to allocate resource claim %s for pod %s/%s: %v", podClaim.Name, pod.Namespace, pod.Name, err)
				continue
			}
		}

		// preFilter marks fresh requests. Recovery handles a previous DRA placement
		// whose marker was cleared while probing a device-plugin node.
		if event.Task.ExtendedResourceClaim == nil && hasExtendedClaimHistory(event.Task) {
			drap.restoreExtendedClaimInfo(event.Task, ssn.ClusterInfo.ResourceClaims)
		}
		if event.Task.ExtendedResourceClaim != nil {
			if err := drap.allocateExtendedResourceClaim(event.Task, node, nodeInfo); err != nil {
				log.InfraLogger.Errorf("Failed to allocate extended resource claim for pod %s/%s: %v", pod.Namespace, pod.Name, err)
			}
		}
	}
}

func (drap *draPlugin) allocateExtendedResourceClaim(task *pod_info.PodInfo, node *v1.Node, nodeInfo *node_info.NodeInfo) error {
	extResources := podExtendedResourcesNeedingDRA(task, nodeInfo, drap.deviceClassByResource)
	if len(extResources) == 0 {
		// Device-plugin handles the resource on this node; no DRA allocation needed.
		// Clear the marker set at PreFilter so the BindRequest omits the field entirely.
		task.ExtendedResourceClaim = nil
		return nil
	}

	deviceRequests, containerMappings := createRequestsAndMappings(task.Pod, extResources, drap.deviceClassByResource)
	specialClaim, err := drap.getPodExtendedResourcesClaim(task.Pod)
	if err != nil {
		return err
	}
	if specialClaim == nil {
		specialClaim = buildSpecialClaim(task.Pod)
		if task.ExtendedResourceClaim != nil && task.ExtendedResourceClaim.UID != "" {
			// Eviction must remove the exact in-flight entry created for this placeholder.
			specialClaim.UID = task.ExtendedResourceClaim.UID
		}
	}
	// Virtual deallocation releases occupancy but retains the task's allocation
	// so rollback can restore the selected devices.
	saved := task.ExtendedResourceClaim
	if specialClaim.Status.Allocation == nil && saved != nil && saved.Allocation != nil {
		specialClaim.Status.Allocation = saved.Allocation.Allocation.DeepCopy()
	}
	if specialClaim.Status.Allocation != nil && allocationMatchesNode(specialClaim.Status.Allocation, node) {
		if saved != nil && saved.Allocation != nil {
			// Container mappings refer to the request names in the saved allocation.
			deviceRequests = saved.Allocation.DeviceRequests
			containerMappings = saved.Allocation.ContainerMappings
		}
	} else {
		// A different candidate node must not inherit the previous node's devices.
		specialClaim.Status.Allocation = nil
		specialClaim.Spec.Devices.Requests = deviceRequests
		results, err := drap.allocate(task, node, []*resourceapi.ResourceClaim{specialClaim})
		if err != nil || len(results) == 0 {
			return fmt.Errorf("failed to allocate extended resources on node %s: %v", node.Name, err)
		}
		specialClaim.Status.Allocation = &results[0]
	}
	specialClaim.Spec.Devices.Requests = deviceRequests
	resources.UpsertReservedFor(specialClaim, task.Pod)
	if err := drap.assumeExtendedClaim(task.Pod, specialClaim); err != nil {
		return err
	}
	task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{
		UID: specialClaim.UID,
		Allocation: &schedulingv1alpha2.ExtendedResourceClaimAllocation{
			Allocation:        specialClaim.Status.Allocation,
			DeviceRequests:    deviceRequests,
			ContainerMappings: containerMappings,
		},
	}
	return nil
}

func (drap *draPlugin) deallocateHandlerFn(_ *framework.Session) func(event *framework.Event) {
	return func(event *framework.Event) {
		pod := event.Task.Pod

		for _, podClaim := range pod.Spec.ResourceClaims {
			err := drap.deallocateResourceClaim(event.Task, &podClaim)
			if err != nil {
				log.InfraLogger.Errorf("Failed to deallocate resource claim %s for pod %s/%s: %v", podClaim.Name, pod.Namespace, pod.Name, err)
				continue
			}
		}

		if err := drap.deallocateExtendedClaim(event.Task); err != nil {
			log.InfraLogger.Errorf("Failed to deallocate extended resource claim for pod %s/%s: %v", pod.Namespace, pod.Name, err)
		}
	}
}

func (drap *draPlugin) OnSessionClose(_ *framework.Session) {
	drap.existingExtendedClaimsByPod = nil
}

func (drap *draPlugin) allocate(
	task *pod_info.PodInfo, node *v1.Node, claims []*resourceapi.ResourceClaim,
) ([]resourceapi.AllocationResult, error) {
	allocator, err := drap.sessionAllocator(task.UID)
	if err != nil {
		return nil, err
	}
	return allocator.Allocate(context.Background(), node, claims)
}

// sessionAllocator returns an allocator for the current allocated state, reusing the last one
// built for the same task if no claim changed since.
func (drap *draPlugin) sessionAllocator(task common_info.PodID) (structured.Allocator, error) {
	tracker, ok := drap.manager.ResourceClaims().(generationTracker)
	if !ok {
		return nil, fmt.Errorf("claim tracker %T does not report a generation", drap.manager.ResourceClaims())
	}
	if drap.allocator != nil && drap.allocatorTask == task && drap.allocatorGeneration == tracker.Generation() {
		return drap.allocator, nil
	}
	allocator, err := drap.newAllocator()
	if err != nil {
		return nil, err
	}
	drap.allocator, drap.allocatorTask, drap.allocatorGeneration = allocator, task, tracker.Generation()
	return allocator, nil
}

func (drap *draPlugin) newAllocator() (structured.Allocator, error) {
	allocatedState, err := drap.manager.ResourceClaims().GatherAllocatedState()
	if err != nil {
		return nil, fmt.Errorf("failed to gather allocated device state: %v", err)
	}
	slices, err := drap.manager.ResourceSlices().ListWithDeviceTaintRules()
	if err != nil {
		return nil, fmt.Errorf("failed to list resource slices: %v", err)
	}
	allocator, err := structured.NewAllocator(
		context.Background(), drap.allocatorFeatures,
		*allocatedState,
		drap.manager.DeviceClasses(),
		slices,
		drap.celCache,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create allocator: %v", err)
	}
	return allocator, nil
}

func (drap *draPlugin) allocateResourceClaim(task *pod_info.PodInfo, podClaim *v1.PodResourceClaim, node *v1.Node) error {
	claimName, err := resources.GetResourceClaimName(task.Pod, podClaim)
	if err != nil {
		return err
	}

	originalClaim, err := drap.manager.ResourceClaims().Get(task.Namespace, claimName)
	if err != nil {
		return fmt.Errorf("failed to get resource claim %s/%s: %v", task.Namespace, claimName, err)
	}

	claim := originalClaim.DeepCopy() // Modifying the original object will cause the manager to think there were no updates

	resources.UpsertReservedFor(claim, task.Pod)

	// If the claim info has already been allocated in the past (the deallocation was virtual), recover previous allocation data
	// A live allocation wins: another consumer of a shared claim may have allocated it since.
	allocatedFromMemory := false
	if claim.Status.Allocation == nil {
		claimAllocationInfo, ok := task.ResourceClaimInfo[podClaim.Name]
		if ok && claimAllocationInfo.Allocation != nil && allocationMatchesNode(claimAllocationInfo.Allocation, node) {
			claim.Status.Allocation = claimAllocationInfo.Allocation.DeepCopy()
			allocatedFromMemory = true
		}
	}

	if claim.Status.Allocation == nil {
		result, err := drap.allocate(task, node, []*resourceapi.ResourceClaim{claim})
		if err != nil {
			return fmt.Errorf("failed to allocate resources: %v", err)
		}
		if result == nil {
			return fmt.Errorf("failed to allocate resources: no allocation result")
		}
		claim.Status.Allocation = &result[0]
	}

	err = drap.manager.ResourceClaims().AssumeClaimAfterAPICall(claim)
	if err != nil {
		return fmt.Errorf("failed to update resource claim %s/%s: %v", task.Namespace, claimName, err)
	}

	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Allocated claim <%s/%s>, devices <%s>, allocation data from podInfo: %t.", task.Namespace, claimName, getClaimDevicesString(claim), allocatedFromMemory)
	})

	task.ResourceClaimInfo[podClaim.Name] = &schedulingv1alpha2.ResourceClaimAllocation{
		Name:       podClaim.Name,
		Allocation: claim.Status.Allocation.DeepCopy(),
	}

	return nil
}

func allocationMatchesNode(allocation *resourceapi.AllocationResult, node *v1.Node) bool {
	if allocation.NodeSelector == nil {
		return true
	}
	ns, err := nodeaffinity.NewNodeSelector(allocation.NodeSelector)
	return err == nil && ns.Match(node)
}

func (drap *draPlugin) deallocateResourceClaim(task *pod_info.PodInfo, podClaim *v1.PodResourceClaim) error {
	claimName, err := resources.GetResourceClaimName(task.Pod, podClaim)
	if err != nil {
		return err
	}

	originalClaim, err := drap.manager.ResourceClaims().Get(task.Namespace, claimName)
	if err != nil {
		return fmt.Errorf("failed to get resource claim %s/%s: %v", task.Namespace, claimName, err)
	}

	claim := originalClaim.DeepCopy() // Modifying the original object will cause the manager to think there were no updates

	resources.RemoveReservedFor(claim, task.Pod)
	if len(claim.Status.ReservedFor) == 0 {
		claim.Status.Allocation = nil
	}

	err = drap.manager.ResourceClaims().AssumeClaimAfterAPICall(claim)
	if err != nil {
		return fmt.Errorf("failed to update resource claim %s/%s: %v", task.Namespace, claimName, err)
	}

	if task.ResourceClaimInfo != nil {
		if claimInfoInTask := task.ResourceClaimInfo[podClaim.Name]; claimInfoInTask != nil {
			claimInfoInTask.Allocation = claim.Status.Allocation
		}
	}

	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Deallocated claim <%s/%s>, devices <%s>.", task.Namespace, claimName, getClaimDevicesString(originalClaim))
	})

	return nil
}

func getClaimDevicesString(claim *resourceapi.ResourceClaim) string {
	if claim.Status.Allocation == nil {
		return ""
	}
	devices := make([]string, 0, len(claim.Status.Allocation.Devices.Results))
	for _, device := range claim.Status.Allocation.Devices.Results {
		devices = append(devices, device.Device)
	}
	return strings.Join(devices, ", ")
}

// A nil marker can mean either cleared rollback data or no implicit claim at all.
func hasExtendedClaimHistory(task *pod_info.PodInfo) bool {
	if task.Pod.Status.ExtendedResourceClaimStatus != nil {
		return true
	}
	return task.BindRequest != nil &&
		task.BindRequest.BindRequest.Spec.ExtendedResourceClaimAllocation != nil
}

// restoreExtendedClaimInfo rebuilds task metadata after a device-plugin placement
// cleared the marker. The snapshot and BindRequest survive speculative deallocation;
// allocateExtendedResourceClaim subsequently restores the reservation itself.
func (drap *draPlugin) restoreExtendedClaimInfo(task *pod_info.PodInfo, claims []*resourceapi.ResourceClaim) {
	var pending *schedulingv1alpha2.ExtendedResourceClaimAllocation
	if task.BindRequest != nil {
		pending = task.BindRequest.BindRequest.Spec.ExtendedResourceClaimAllocation
	}
	if pending == nil && task.Pod.Status.ExtendedResourceClaimStatus == nil {
		return
	}
	// Prefer an observed allocation to the still-pending BindRequest allocation.
	for _, claim := range claims {
		if isExtendedClaimForPod(claim, task.Pod) && claim.Status.Allocation != nil {
			drap.setExtendedClaimInfo(task, claim)
			return
		}
	}
	if pending != nil && pending.Allocation != nil {
		claim := buildSpecialClaim(task.Pod)
		claim.Status.Allocation = pending.Allocation
		claim.Spec.Devices.Requests = pending.DeviceRequests
		drap.setExtendedClaimInfo(task, claim)
	}
}

// setExtendedClaimInfo retains claim identity and the full allocation payload for
// rollback and BindRequest creation, including request names and container mappings.
func (drap *draPlugin) setExtendedClaimInfo(task *pod_info.PodInfo, claim *resourceapi.ResourceClaim) {
	allocation := &schedulingv1alpha2.ExtendedResourceClaimAllocation{
		Allocation:     claim.Status.Allocation.DeepCopy(),
		DeviceRequests: claim.Spec.Devices.Requests,
	}
	if task.Pod.Status.ExtendedResourceClaimStatus != nil {
		allocation.ContainerMappings = task.Pod.Status.ExtendedResourceClaimStatus.RequestMappings
	}
	// The binder may not have published Pod status yet; pending requests already
	// contain the mappings needed by the kubelet.
	if task.BindRequest != nil && task.BindRequest.BindRequest.Spec.ExtendedResourceClaimAllocation != nil {
		allocation.ContainerMappings = task.BindRequest.BindRequest.Spec.ExtendedResourceClaimAllocation.ContainerMappings
	}
	task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{UID: claim.UID, Allocation: allocation}
}

// getPodExtendedResourcesClaim locates the single implicit claim expected for a pod.
// Different extended-resource types are combined as device requests within that claim.
func (drap *draPlugin) getPodExtendedResourcesClaim(pod *v1.Pod) (*resourceapi.ResourceClaim, error) {
	if status := pod.Status.ExtendedResourceClaimStatus; status != nil {
		claim, err := drap.manager.ResourceClaims().Get(pod.Namespace, status.ResourceClaimName)
		if err == nil {
			if isExtendedClaimForPod(claim, pod) {
				return claim.DeepCopy(), nil
			}
		}
	}
	if name, ok := drap.existingExtendedClaimsByPod[pod.UID]; ok {
		claim, err := drap.manager.ResourceClaims().Get(name.Namespace, name.Name)
		if err == nil && isExtendedClaimForPod(claim, pod) {
			return claim.DeepCopy(), nil
		}
	}
	// Fall back when status and the session index cannot resolve the claim.
	claims, err := drap.manager.ResourceClaims().List()
	if err != nil {
		return nil, err
	}
	var selected *resourceapi.ResourceClaim
	for _, claim := range claims {
		if !isExtendedClaimForPod(claim, pod) {
			continue
		}
		if selected == nil || claim.Status.Allocation != nil {
			selected = claim
		}
	}
	if selected == nil {
		return nil, nil
	}
	if drap.existingExtendedClaimsByPod == nil {
		drap.existingExtendedClaimsByPod = make(map[types.UID]types.NamespacedName)
	}
	drap.existingExtendedClaimsByPod[pod.UID] = types.NamespacedName{Namespace: selected.Namespace, Name: selected.Name}
	return selected.DeepCopy(), nil
}

// The annotation separates implicit claims from ordinary Pod-owned template claims.
func isExtendedClaimForPod(claim *resourceapi.ResourceClaim, pod *v1.Pod) bool {
	return claim.Annotations[resourceapi.ExtendedResourceClaimAnnotation] == "true" && claimOwnedByPod(claim, pod)
}

// The invalid API name identifies a placeholder; ownership scopes it to this Pod.
func isSyntheticExtendedClaim(claim *resourceapi.ResourceClaim, pod *v1.Pod) bool {
	return claim.Name == specialClaimInMemName && claimOwnedByPod(claim, pod)
}

// A recreated Pod can reuse the same name, so ownership must match the Pod UID.
func claimOwnedByPod(claim *resourceapi.ResourceClaim, pod *v1.Pod) bool {
	owner := metav1.GetControllerOfNoCopy(claim)
	return claim.Namespace == pod.Namespace && owner != nil && owner.Kind == "Pod" && owner.UID == pod.UID
}

func (drap *draPlugin) assumeExtendedClaim(pod *v1.Pod, claim *resourceapi.ResourceClaim) error {
	tracker := drap.manager.ResourceClaims()
	// Keep each claim in one state store: updating the assume cache does not
	// remove an in-flight allocation. Eviction must use the matching store below.
	if isSyntheticExtendedClaim(claim, pod) {
		// Placeholders have no session-cache entry; a cache assumption cannot insert them.
		return tracker.SignalClaimPendingAllocation(claim.UID, claim)
	}
	return tracker.AssumeClaimAfterAPICall(claim)
}

// deallocateExtendedClaim releases occupancy while retaining task metadata for rollback.
func (drap *draPlugin) deallocateExtendedClaim(task *pod_info.PodInfo) error {
	if task.ExtendedResourceClaim == nil {
		return nil
	}
	claim, err := drap.getPodExtendedResourcesClaim(task.Pod)
	if err != nil {
		return err
	}
	if claim == nil {
		if task.ExtendedResourceClaim.UID == "" {
			return nil
		}
		// Synthetic claims are absent from the cache lookup. Reconstruct the
		// placeholder identity needed to remove the in-flight reservation.
		claim = buildSpecialClaim(task.Pod)
		claim.UID = task.ExtendedResourceClaim.UID
	}
	tracker := drap.manager.ResourceClaims()
	if isSyntheticExtendedClaim(claim, task.Pod) {
		tracker.RemoveClaimPendingAllocation(claim.UID)
		return nil
	}
	if claim.Status.Allocation != nil {
		// Save devices and mappings before the cached allocation is cleared.
		drap.setExtendedClaimInfo(task, claim)
	}
	resources.RemoveReservedFor(claim, task.Pod)
	if len(claim.Status.ReservedFor) == 0 {
		claim.Status.Allocation = nil
	}
	return tracker.AssumeClaimAfterAPICall(claim)
}
