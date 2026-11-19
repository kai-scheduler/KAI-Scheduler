// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package dynamicresources

import (
	"context"
	"errors"
	"fmt"
	"strings"

	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/component-helpers/scheduling/corev1/nodeaffinity"
	"k8s.io/dynamic-resource-allocation/cel"
	"k8s.io/dynamic-resource-allocation/deviceclass/extendedresourcecache"
	"k8s.io/dynamic-resource-allocation/structured"
	ksf "k8s.io/kube-scheduler/framework"
	k8splfeature "k8s.io/kubernetes/pkg/scheduler/framework/plugins/feature"
	"k8s.io/kubernetes/pkg/scheduler/util/assumecache"

	featuregates "github.com/kai-scheduler/KAI-scheduler/pkg/common/feature_gates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/k8s_utils"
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

// releasedExtendedClaim is the allocation an evicted pod held through its extended-resource claim, and where it held it.
type releasedExtendedClaim struct {
	allocation *resourceapi.AllocationResult
	nodeName   string
}

type draPlugin struct {
	manager               ksf.SharedDRAManager
	celCache              *cel.Cache
	allocatorFeatures     structured.Features
	queueLabelKey         string
	deviceClassByResource *extendedresourcecache.ExtendedResourceCache

	// releasedExtendedClaims remembers each evicted pod's extended-resource claim allocation and node, to restore on unevict.
	releasedExtendedClaims map[types.UID]*releasedExtendedClaim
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
	drap.releasedExtendedClaims = map[types.UID]*releasedExtendedClaim{}
	drap.queueLabelKey = ssn.SchedulerParams.QueueLabelKey
	drap.deviceClassByResource = ssn.ClusterInfo.DeviceClassByResource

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
	extendedClaims := indexExtendedClaimsByPod(ssn.ClusterInfo.ResourceClaims)

	for _, podGroup := range ssn.ClusterInfo.PodGroupInfos {
		for _, pod := range podGroup.GetAllPodsMap() {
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
			err := drap.assumePendingExtendedClaim(pod.Pod, spec.ExtendedResourceClaimAllocation, extendedClaims[pod.Pod.UID])
			if err != nil {
				log.InfraLogger.Errorf("Failed to assume pending extended resource claim for pod %s/%s: %v", pod.Namespace, pod.Name, err)
			}
		}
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

	if claimObject.Status.Allocation != nil {
		return nil // Claim is already allocated, no need to assume
	}

	updatedClaim := claimObject.DeepCopy()
	resources.UpsertReservedFor(updatedClaim, pod)
	updatedClaim.Status.Allocation = claim.Allocation

	return drap.manager.ResourceClaims().SignalClaimPendingAllocation(updatedClaim.UID, updatedClaim)
}

func (drap *draPlugin) assumePendingExtendedClaim(
	pod *v1.Pod, claimAllocation *schedulingv1alpha2.ExtendedResourceClaimAllocation, claim *resourceapi.ResourceClaim,
) error {
	if claimAllocation == nil || claimAllocation.Allocation == nil {
		return nil
	}
	if claim != nil && claim.Status.Allocation != nil {
		return nil
	}
	if drap.manager == nil {
		return fmt.Errorf("DRA manager is unavailable")
	}
	if claim == nil {
		claim = buildSpecialClaim(pod)
		claim.Spec.Devices.Requests = claimAllocation.DeviceRequests
	} else {
		claim = claim.DeepCopy()
	}

	claim.Status.Allocation = claimAllocation.Allocation
	resources.UpsertReservedFor(claim, pod)
	return drap.manager.ResourceClaims().SignalClaimPendingAllocation(claim.UID, claim)
}

func (drap *draPlugin) preFilter(task *pod_info.PodInfo, job *podgroup_info.PodGroupInfo) error {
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

	if hasDRAExtResources {
		task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{}
	}

	return nil
}

func (drap *draPlugin) filter(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, nodeInfo *node_info.NodeInfo) error {
	pod := task.Pod

	hasDRAExtResources := task.ExtendedResourceClaim != nil
	if !hasDRAExtResources && (len(pod.Spec.ResourceClaims) == 0 || drap.manager == nil) {
		return nil
	}

	var claimsToAllocate []*resourceapi.ResourceClaim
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
		return nil
	}

	allocatedState, err := drap.manager.ResourceClaims().GatherAllocatedState()
	if err != nil {
		return fmt.Errorf("failed to gather allocated device state: %v", err)
	}

	slices, err := drap.manager.ResourceSlices().ListWithDeviceTaintRules()
	if err != nil {
		return fmt.Errorf("failed to list resource slices: %v", err)
	}

	allocator, err := structured.NewAllocator(
		context.Background(), drap.allocatorFeatures,
		*allocatedState,
		drap.manager.DeviceClasses(),
		slices,
		drap.celCache,
	)
	if err != nil {
		return fmt.Errorf("failed to create allocator: %v", err)
	}

	results, err := allocator.Allocate(context.Background(), nodeInfo.Node, claimsToAllocate)
	if err != nil {
		return fmt.Errorf("cannot allocate DRA claims on node %s: %v", nodeInfo.Name, err)
	}
	if len(results) != len(claimsToAllocate) {
		return fmt.Errorf("cannot allocate all DRA claims on node %s", nodeInfo.Name)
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

		restored := drap.restoreExtendedResourceClaim(event.Task)

		for _, podClaim := range pod.Spec.ResourceClaims {
			err := drap.allocateResourceClaim(event.Task, &podClaim, node)
			if err != nil {
				log.InfraLogger.Errorf("Failed to allocate resource claim %s for pod %s/%s: %v", podClaim.Name, pod.Namespace, pod.Name, err)
				continue
			}
		}

		if !restored && event.Task.ExtendedResourceClaim != nil {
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
	specialClaim := buildSpecialClaim(task.Pod)
	specialClaim.Spec.Devices.Requests = deviceRequests

	results, err := drap.allocate(node, []*resourceapi.ResourceClaim{specialClaim})
	if err != nil || len(results) == 0 {
		return fmt.Errorf("failed to allocate extended resources on node %s: %v", node.Name, err)
	}

	specialClaim.Status.Allocation = &results[0]
	if err := drap.manager.ResourceClaims().SignalClaimPendingAllocation(specialClaim.UID, specialClaim); err != nil {
		log.InfraLogger.Warningf("Failed to signal pending allocation for extended resource claim of pod %s/%s: %v",
			task.Namespace, task.Name, err)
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

		if event.Task.ExtendedResourceClaim != nil {
			if event.Task.ExtendedResourceClaim.UID != "" {
				drap.manager.ResourceClaims().RemoveClaimPendingAllocation(event.Task.ExtendedResourceClaim.UID)
			}
			event.Task.ExtendedResourceClaim = nil
		}

		drap.releaseExtendedResourceClaim(event.Task)
	}
}

// extendedResourceClaimName returns the pod's extended-resource claim, which only the pod status lists.
func extendedResourceClaimName(pod *v1.Pod) string {
	if pod.Status.ExtendedResourceClaimStatus == nil {
		return ""
	}
	return pod.Status.ExtendedResourceClaimStatus.ResourceClaimName
}

// logExtendedResourceClaimLookupFailure is quiet for a claim that no longer exists, which is expected for a terminating pod.
func logExtendedResourceClaimLookupFailure(task *pod_info.PodInfo, claimName string, err error) {
	if errors.Is(err, assumecache.ErrNotFound) {
		log.InfraLogger.V(4).Infof("Extended resource claim %s/%s of pod %s does not exist", task.Namespace, claimName, task.Name)
		return
	}
	log.InfraLogger.Errorf("Failed to get extended resource claim %s/%s of pod %s: %v", task.Namespace, claimName, task.Name, err)
}

// releaseExtendedResourceClaim frees the devices of the pod's extended-resource claim, as deallocateResourceClaim does for spec claims.
func (drap *draPlugin) releaseExtendedResourceClaim(task *pod_info.PodInfo) {
	claimName := extendedResourceClaimName(task.Pod)
	if claimName == "" || drap.manager == nil {
		return
	}
	if _, released := drap.releasedExtendedClaims[task.Pod.UID]; released {
		return
	}

	originalClaim, err := drap.manager.ResourceClaims().Get(task.Namespace, claimName)
	if err != nil {
		logExtendedResourceClaimLookupFailure(task, claimName, err)
		return
	}
	if originalClaim.Status.Allocation == nil {
		return
	}

	claim := originalClaim.DeepCopy() // Modifying the original object will cause the manager to think there were no updates
	resources.RemoveReservedFor(claim, task.Pod)
	if len(claim.Status.ReservedFor) == 0 {
		claim.Status.Allocation = nil
	}
	if err := drap.manager.ResourceClaims().AssumeClaimAfterAPICall(claim); err != nil {
		log.InfraLogger.Errorf("Failed to release extended resource claim %s/%s of pod %s: %v",
			task.Namespace, claimName, task.Name, err)
		return
	}
	drap.releasedExtendedClaims[task.Pod.UID] = &releasedExtendedClaim{
		allocation: originalClaim.Status.Allocation.DeepCopy(),
		nodeName:   task.NodeName,
	}

	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Released extended resource claim <%s/%s>, devices <%s>.",
			task.Namespace, claimName, getClaimDevicesString(originalClaim))
	})
}

// restoreExtendedResourceClaim gives back the devices released on eviction when the pod returns to the node it was
// evicted from and those devices are still free, and reports whether it did. Otherwise the pod is placed anew and
// gets a new allocation. The pre-filter marks every task it sees, victims included, so the marker cannot tell the
// two cases apart.
func (drap *draPlugin) restoreExtendedResourceClaim(task *pod_info.PodInfo) bool {
	released, found := drap.releasedExtendedClaims[task.Pod.UID]
	if !found || task.NodeName != released.nodeName {
		return false
	}

	claimName := extendedResourceClaimName(task.Pod)
	originalClaim, err := drap.manager.ResourceClaims().Get(task.Namespace, claimName)
	if err != nil {
		if errors.Is(err, assumecache.ErrNotFound) {
			delete(drap.releasedExtendedClaims, task.Pod.UID)
		}
		logExtendedResourceClaimLookupFailure(task, claimName, err)
		return false
	}

	if drap.releasedDevicesTaken(released.allocation) {
		// The preemptor, or a pod placed after it, already took a device of the evicted pod. Giving it back
		// would allocate that device twice, so the pod is placed anew.
		log.InfraLogger.V(6).Infof("Not restoring extended resource claim <%s/%s> of pod %s: its devices were taken",
			task.Namespace, claimName, task.Name)
		return false
	}

	claim := originalClaim.DeepCopy()
	claim.Status.Allocation = released.allocation.DeepCopy()
	resources.UpsertReservedFor(claim, task.Pod)
	if err := drap.manager.ResourceClaims().AssumeClaimAfterAPICall(claim); err != nil {
		log.InfraLogger.Errorf("Failed to restore extended resource claim %s/%s of pod %s: %v",
			task.Namespace, claimName, task.Name, err)
		return false
	}
	delete(drap.releasedExtendedClaims, task.Pod.UID)
	// The pod keeps the allocation it already had, so it is not a pending extended-resource claim.
	task.ExtendedResourceClaim = nil

	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Restored extended resource claim <%s/%s>, devices <%s>.",
			task.Namespace, claimName, getClaimDevicesString(claim))
	})
	return true
}

// releasedDevicesTaken reports whether any device of an evicted pod's allocation is allocated to another claim now.
func (drap *draPlugin) releasedDevicesTaken(allocation *resourceapi.AllocationResult) bool {
	allocatedState, err := drap.manager.ResourceClaims().GatherAllocatedState()
	if err != nil {
		log.InfraLogger.Errorf("Failed to gather allocated device state: %v", err)
		return true
	}
	for _, result := range allocation.Devices.Results {
		if allocatedState.AllocatedDevices.Has(structured.MakeDeviceID(result.Driver, result.Pool, result.Device)) {
			return true
		}
	}
	return false
}

func (drap *draPlugin) OnSessionClose(_ *framework.Session) {}

func (drap *draPlugin) allocate(node *v1.Node, claims []*resourceapi.ResourceClaim) ([]resourceapi.AllocationResult, error) {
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
	return allocator.Allocate(context.Background(), node, claims)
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
	allocatedFromMemory := false
	if claimAllocationInfo, ok := task.ResourceClaimInfo[podClaim.Name]; ok && claimAllocationInfo.Allocation != nil {
		claim.Status.Allocation = claimAllocationInfo.Allocation.DeepCopy()
		allocatedFromMemory = true
	}

	if claim.Status.Allocation == nil {
		result, err := drap.allocate(node, []*resourceapi.ResourceClaim{claim})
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
