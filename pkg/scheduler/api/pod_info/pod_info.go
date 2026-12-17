/*
Copyright 2019 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package pod_info

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/types"
	clientcache "k8s.io/client-go/tools/cache"
	resourcehelpers "k8s.io/component-helpers/resource"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/storageclaim_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	commonconstants "github.com/kai-scheduler/api/constants"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
	"github.com/kai-scheduler/api/utilities/resources"
)

const (
	GPUGroup                           = "runai-gpu-group"
	ReceivedResourceTypeAnnotationName = "received-resource-type"
	WholeGpuIndicator                  = "-2"
)

type ResourceRequestType string

const (
	RequestTypeGpuMemory   ResourceRequestType = "GpuMemory"
	RequestTypeMigInstance ResourceRequestType = "MigInstance"
	RequestTypeFraction    ResourceRequestType = "Fraction"
	RequestTypeRegular     ResourceRequestType = "Regular"
)

type ResourceReceivedType string

const (
	ReceivedTypeMigInstance ResourceReceivedType = "MigInstance"
	ReceivedTypeFraction    ResourceReceivedType = "Fraction"
	ReceivedTypeRegular     ResourceReceivedType = "Regular"
	ReceivedTypeNone        ResourceReceivedType = ""
)

type ExtendedResourceClaim struct {
	UID        types.UID
	Allocation *schedulingv1alpha2.ExtendedResourceClaimAllocation
}

type PodsMap map[common_info.PodID]*PodInfo

type PodInfo struct {
	UID common_info.PodID
	Job common_info.PodGroupID

	Name      string
	Namespace string

	SubGroupName string

	ResourceRequestType  ResourceRequestType
	ResourceReceivedType ResourceReceivedType

	// Vector representation of resource requirements
	ResReqVector           resource_info.ResourceVector
	AcceptedResourceVector resource_info.ResourceVector
	VectorMap              *resource_info.ResourceVectorMap

	// GPU-specific resource requirements (portion, count, gpu memory, MIG resources)
	GpuRequirement         resource_info.GpuResourceRequirement
	AcceptedGpuRequirement resource_info.GpuResourceRequirement

	schedulingConstraintsSignature common_info.SchedulingConstraintsSignature

	FractionalGpuGroups []schedulingv1alpha2.FractionalGpuGroup

	NUMAPlacement NUMAPlacement

	NodeName        string
	Status          pod_status.PodStatus
	IsVirtualStatus bool
	IsLegacyMIGtask bool
	// IsResizeStandIn marks a pending copy of a running pod with a deferred resize; it is never placed.
	IsResizeStandIn bool
	// HasDRAGPUClaim marks a pod that references a GPU ResourceClaim, admin access claims included.
	HasDRAGPUClaim bool

	// draGpusByNode holds, for nodes where it differs from GpuRequirement, the DRA GPU devices per
	// device class that the pod gets when placed on that node: an "All" request gets every matching
	// device there. The dynamicresources plugin records it when it checks the pod against a node.
	draGpusByNode map[string]map[string]int64

	BindRequest *bindrequest_info.BindRequestInfo

	ResourceClaimInfo bindrequest_info.ResourceClaimInfo

	ExtendedResourceClaim *ExtendedResourceClaim

	// OwnedStorageClaims are StorageClaims that are owned exclusively by the pod, and we can count on them being deleted
	// if the pod is evicted
	ownedStorageClaims map[storageclaim_info.Key]*storageclaim_info.StorageClaimInfo

	// storageClaims are all storage claims used by the pod, with any status and any ownership situation. Not mutually exclusive
	// with ownedStorageClaims
	storageClaims map[storageclaim_info.Key]*storageclaim_info.StorageClaimInfo

	Pod *v1.Pod
}

type TaskInfoOptions struct {
	BindRequest               *bindrequest_info.BindRequestInfo
	DraPodClaims              []*resourceapi.ResourceClaim
	StuckInReleasingThreshold time.Duration
}

func (pi *PodInfo) GetAllStorageClaims() map[storageclaim_info.Key]*storageclaim_info.StorageClaimInfo {
	return pi.storageClaims
}

func (pi *PodInfo) GetDeletedStorageClaimsNames() string {
	var deletedClaims []*storageclaim_info.StorageClaimInfo
	for _, claim := range pi.storageClaims {
		if claim.HasDeletedOwner() {
			deletedClaims = append(deletedClaims, claim)
		}
	}

	result := make([]string, len(deletedClaims))
	for _, claim := range deletedClaims {
		result = append(result, string(claim.Key))
	}

	return strings.Join(result, ", ")
}

func (pi *PodInfo) GetUnboundOrReleasingStorageClaimsByStorageClass() map[common_info.StorageClassID][]*storageclaim_info.StorageClaimInfo {
	result := map[common_info.StorageClassID][]*storageclaim_info.StorageClaimInfo{}

	for _, claim := range pi.GetAllStorageClaims() {
		if claim.Phase != v1.ClaimPending {
			continue
		}
		result[claim.StorageClass] = append(result[claim.StorageClass], claim)
	}

	// If a pod is pending virtually - it means that it was just evicted virtually. So all the owned storage claims are about
	// to be deleted - which means we need to consider them as pending.
	if pi.IsVirtualStatus && !pod_status.AllocatedStatus(pi.Status) {
		for _, claim := range pi.GetOwnedStorageClaims() {
			result[claim.StorageClass] = append(result[claim.StorageClass], claim)
		}
	}

	return result
}

func (pi *PodInfo) GetOwnedStorageClaims() map[storageclaim_info.Key]*storageclaim_info.StorageClaimInfo {
	return pi.ownedStorageClaims
}

func (pi *PodInfo) UpsertStorageClaim(claimInfo *storageclaim_info.StorageClaimInfo) {
	if claimInfo.PodOwnerReference != nil && claimInfo.PodOwnerReference.PodID == pi.UID {
		pi.ownedStorageClaims[claimInfo.Key] = claimInfo

		if pi.Pod != nil && pi.Pod.DeletionTimestamp == nil {
			claimInfo.MarkOwnerAlive()
		}
	}
	pi.storageClaims[claimInfo.Key] = claimInfo
}

func NewTaskInfo(pod *v1.Pod, vectorMap *resource_info.ResourceVectorMap, opts ...TaskInfoOptions) *PodInfo {
	options := TaskInfoOptions{StuckInReleasingThreshold: commonconstants.DefaultStuckInReleasingThreshold}
	options.ApplyOptions(opts...)

	initResreq := getPodResourceRequest(pod)

	nodeName := pod.Spec.NodeName
	if nodeName == "" && options.BindRequest != nil {
		nodeName = options.BindRequest.BindRequest.Spec.SelectedNode
	}

	resourceClaimInfo, err := resourceClaimInfoFromPodClaims(options.DraPodClaims, pod, options.BindRequest)
	if err != nil {
		log.InfraLogger.Errorf("PodInfo ctor failure - failed to calculate resource claim info for pod %s/%s: %v", pod.Namespace, pod.Name, err)
	}

	podInfo := &PodInfo{
		UID:                            common_info.PodID(pod.UID),
		Job:                            getPodGroupID(pod),
		Name:                           pod.Name,
		Namespace:                      pod.Namespace,
		SubGroupName:                   pod.Labels[commonconstants.SubGroupLabelKey],
		NodeName:                       nodeName,
		Status:                         getTaskStatus(pod, options.BindRequest, options.StuckInReleasingThreshold),
		IsVirtualStatus:                false,
		IsLegacyMIGtask:                false,
		Pod:                            pod,
		GpuRequirement:                 initResreq.GpuResourceRequirement,
		AcceptedGpuRequirement:         *resource_info.NewGpuResourceRequirement(),
		ResReqVector:                   initResreq.ToVector(vectorMap),
		AcceptedResourceVector:         resource_info.NewResourceVector(vectorMap),
		VectorMap:                      vectorMap,
		ResourceRequestType:            RequestTypeRegular,
		ResourceReceivedType:           ReceivedTypeNone,
		BindRequest:                    options.BindRequest,
		ResourceClaimInfo:              resourceClaimInfo,
		schedulingConstraintsSignature: "",
		storageClaims:                  map[storageclaim_info.Key]*storageclaim_info.StorageClaimInfo{},
		ownedStorageClaims:             map[storageclaim_info.Key]*storageclaim_info.StorageClaimInfo{},
	}

	podInfo.updatePodAdditionalFields(options.BindRequest, options.DraPodClaims...)

	return podInfo
}

func resourceClaimInfoFromPodClaims(draPodClaims []*resourceapi.ResourceClaim, pod *v1.Pod, bindRequest *bindrequest_info.BindRequestInfo) (bindrequest_info.ResourceClaimInfo, error) {
	resourceClaimInfo := make(bindrequest_info.ResourceClaimInfo)

	bindingRequestClaimUpdates := make(map[string]*schedulingv1alpha2.ResourceClaimAllocation)
	if bindRequest != nil {
		for _, claimAllocation := range bindRequest.BindRequest.Spec.ResourceClaimAllocations {
			bindingRequestClaimUpdates[claimAllocation.Name] = &schedulingv1alpha2.ResourceClaimAllocation{
				Name:       claimAllocation.Name,
				Allocation: claimAllocation.Allocation.DeepCopy(),
			}
		}
	}

	draPodClaimsMap := resource_info.ResourceClaimSliceToMap(draPodClaims)
	for _, podClaim := range pod.Spec.ResourceClaims {
		claimName, err := resources.GetResourceClaimName(pod, &podClaim)
		if err != nil {
			if podClaim.ResourceClaimTemplateName != nil {
				continue // The dra controller might not have created the claim yet - this is a valid state. The will fail on the dra plugin.
			}
			return resourceClaimInfo, fmt.Errorf("PodInfo ctor failure - failed to get resource claim name for pod %s/%s, claim %s: %v", pod.Namespace, pod.Name, podClaim.Name, err)
		}
		claim, found := draPodClaimsMap[types.NamespacedName{Namespace: pod.Namespace, Name: claimName}.String()]
		if !found || claim == nil {
			if podClaim.ResourceClaimTemplateName != nil {
				continue // The dra controller might not have created the claim yet - this is a valid state. The will fail on the dra plugin.
			}
			if pod.DeletionTimestamp != nil {
				// A terminating pod can outlive its claim, e.g. one garbage-collected with another pod.
				log.InfraLogger.Warningf("Claim %s of terminating pod %s/%s not found", podClaim.Name, pod.Namespace, pod.Name)
				continue
			}
			return resourceClaimInfo, fmt.Errorf("PodInfo ctor failure - failed to get claim from draPodClaimsMap for pod %s/%s, claim %s", pod.Namespace, pod.Name, podClaim.Name)
		}
		resourceClaimInfo[podClaim.Name] = &schedulingv1alpha2.ResourceClaimAllocation{
			Name:       podClaim.Name,
			Allocation: claim.Status.Allocation,
		}

		// If a binding claim already exists, assume this is the allocation that will happen for the pod
		if claimUpdate, found := bindingRequestClaimUpdates[podClaim.Name]; found {
			resourceClaimInfo[podClaim.Name].Allocation = claimUpdate.Allocation
		}
	}
	return resourceClaimInfo, nil
}

func (pi *PodInfo) SetVectorMap(vectorMap *resource_info.ResourceVectorMap) {
	pi.VectorMap = vectorMap
	// Rebuild vectors from pod spec - ResReqVector was already computed from the pod resource request
	// AcceptedResourceVector stays as-is since it's set by setAcceptedResources
}

// Clone shares ResReqVector and GpuRequirement, which are only set while building the pod info.
func (pi *PodInfo) Clone() *PodInfo {
	var acceptedResourceVectorClone resource_info.ResourceVector
	if pi.AcceptedResourceVector != nil {
		acceptedResourceVectorClone = pi.AcceptedResourceVector.Clone()
	}

	return &PodInfo{
		UID:                    pi.UID,
		Job:                    pi.Job,
		Name:                   pi.Name,
		Namespace:              pi.Namespace,
		SubGroupName:           pi.SubGroupName,
		NodeName:               pi.NodeName,
		Status:                 pi.Status,
		Pod:                    pi.Pod,
		GpuRequirement:         pi.GpuRequirement,
		AcceptedGpuRequirement: *pi.AcceptedGpuRequirement.Clone(),
		ResReqVector:           pi.ResReqVector,
		AcceptedResourceVector: acceptedResourceVectorClone,
		VectorMap:              pi.VectorMap,
		NUMAPlacement:          pi.NUMAPlacement.Clone(),
		FractionalGpuGroups:    pi.FractionalGpuGroups,
		ResourceClaimInfo:      pi.ResourceClaimInfo.Clone(),
		ExtendedResourceClaim:  pi.ExtendedResourceClaim,
		ResourceRequestType:    pi.ResourceRequestType,
		ResourceReceivedType:   pi.ResourceReceivedType,
		IsVirtualStatus:        pi.IsVirtualStatus,
		IsLegacyMIGtask:        pi.IsLegacyMIGtask,
		IsResizeStandIn:        pi.IsResizeStandIn,
		HasDRAGPUClaim:         pi.HasDRAGPUClaim,
		draGpusByNode:          maps.Clone(pi.draGpusByNode),
		storageClaims:          pi.storageClaims,
		ownedStorageClaims:     pi.ownedStorageClaims,
	}
}

// SetDraGpusOnNode records the DRA GPU devices per device class that the pod gets when placed on
// nodeName. A nil draGpus clears the record, so the counts in GpuRequirement apply on that node.
func (pi *PodInfo) SetDraGpusOnNode(nodeName string, draGpus map[string]int64) {
	if draGpus == nil {
		delete(pi.draGpusByNode, nodeName)
		return
	}
	if pi.draGpusByNode == nil {
		pi.draGpusByNode = map[string]map[string]int64{}
	}
	pi.draGpusByNode[nodeName] = draGpus
}

// DraGpusOnNode returns the DRA GPU devices per device class that the pod gets when placed on
// nodeName: the counts recorded by SetDraGpusOnNode, or else the counts in GpuRequirement.
func (pi *PodInfo) DraGpusOnNode(nodeName string) map[string]int64 {
	if draGpus, found := pi.draGpusByNode[nodeName]; found {
		return draGpus
	}
	return pi.GpuRequirement.DraGpuCounts()
}

func (pi *PodInfo) SetFractionalGpuGroups(fractionalGpuGroups []schedulingv1alpha2.FractionalGpuGroup) {
	if len(fractionalGpuGroups) == 0 {
		pi.FractionalGpuGroups = nil
		return
	}
	pi.FractionalGpuGroups = fractionalGpuGroups
}

func (pi *PodInfo) SetGPUGroupIDs(gpuGroups []string) {
	pi.SetFractionalGpuGroups(schedulingv1alpha2.NewFractionalGpuGroups(
		gpuGroups,
		pi.RequestedGPUComputeSharingMode(),
	))
}

func (pi *PodInfo) GPUGroupIDs() []string {
	fractionalGpuGroups := pi.FractionalGpuGroupsOrDefault()
	if len(fractionalGpuGroups) == 0 {
		return nil
	}
	gpuGroups := make([]string, 0, len(fractionalGpuGroups))
	for _, fractionalGpuGroup := range fractionalGpuGroups {
		gpuGroups = append(gpuGroups, fractionalGpuGroup.ID)
	}
	return gpuGroups
}

func (pi *PodInfo) RequestedGPUComputeSharingMode() schedulingv1alpha2.GPUComputeSharingMode {
	if pi.Pod == nil {
		return schedulingv1alpha2.GPUComputeSharingModeTimeSlicing
	}
	_, rawMode, _ := resources.ExtractGpuComputeSharingModeAnnotation(pi.Pod)
	return schedulingv1alpha2.DefaultGPUComputeSharingMode(schedulingv1alpha2.GPUComputeSharingMode(rawMode))
}

func (pi *PodInfo) FractionalGpuGroupsOrDefault() []schedulingv1alpha2.FractionalGpuGroup {
	if len(pi.FractionalGpuGroups) > 0 {
		fractionalGpuGroups := make([]schedulingv1alpha2.FractionalGpuGroup, 0, len(pi.FractionalGpuGroups))
		for _, fractionalGpuGroup := range pi.FractionalGpuGroups {
			fractionalGpuGroups = append(fractionalGpuGroups, fractionalGpuGroup.WithDefaults())
		}
		return fractionalGpuGroups
	}
	return nil
}

func (pi PodInfo) String() string {
	return fmt.Sprintf("Pod (%v:%v/%v): job %v, status %v, resreq %v, gpu %v",
		pi.UID, pi.Namespace, pi.Name, pi.Job, pi.Status, pi.ResReqVector, pi.GpuRequirement.GpusAsString())
}

func (pi *PodInfo) IsMigProfileRequest() bool {
	return pi.ResourceRequestType == RequestTypeMigInstance
}

func (pi *PodInfo) IsMigProfileAllocation() bool {
	return pi.ResourceReceivedType == ReceivedTypeMigInstance
}

func (pi *PodInfo) IsFractionRequest() bool {
	return pi.ResourceRequestType == RequestTypeFraction
}

func (pi *PodInfo) IsFractionAllocation() bool {
	return pi.ResourceReceivedType == ReceivedTypeFraction
}

func (pi *PodInfo) IsFractionCandidate() bool {
	return pi.ResourceRequestType == RequestTypeFraction || pi.ResourceRequestType == RequestTypeGpuMemory
}

func (pi *PodInfo) IsMigCandidate() bool {
	return pi.ResourceRequestType == RequestTypeMigInstance
}

func (pi *PodInfo) IsGpuMemoryRequest() bool {
	return pi.ResourceRequestType == RequestTypeGpuMemory
}

func (pi *PodInfo) IsRegularGPURequest() bool {
	return pi.ResourceRequestType == RequestTypeRegular
}

func (pi *PodInfo) IsSharedGPURequest() bool {
	return pi.IsFractionRequest() || pi.IsGpuMemoryRequest()
}

func (pi *PodInfo) IsSharedGPUAllocation() bool {
	return pi.IsFractionAllocation()
}

func (pi *PodInfo) IsCPUOnlyRequest() bool {
	return !pi.requiresGPUCapacity()
}

// RequiresGPUNode is true for GPU requests and for pods holding a GPU claim that requests no GPU,
// such as an admin access claim, whose device can still only be on a GPU node.
func (pi *PodInfo) RequiresGPUNode() bool {
	return pi.requiresGPUCapacity() || pi.HasDRAGPUClaim
}

func (pi *PodInfo) requiresGPUCapacity() bool {
	return pi.GpuRequirement.GPUs() > 0 || pi.GpuRequirement.GetDraGpusCount() > 0 ||
		pi.IsGpuMemoryRequest() || pi.IsMigProfileRequest()
}

func (pi *PodInfo) ExtendedResourceClaimAllocation() *schedulingv1alpha2.ExtendedResourceClaimAllocation {
	if pi.ExtendedResourceClaim == nil {
		return nil
	}
	return pi.ExtendedResourceClaim.Allocation
}

func (pi *PodInfo) GetSchedulingConstraintsSignature() common_info.SchedulingConstraintsSignature {
	if pi.schedulingConstraintsSignature == "" {
		pi.schedulingConstraintsSignature = schedulingConstraintsSignature(pi.Pod, pi.storageClaims)
	}
	return pi.schedulingConstraintsSignature
}

// PodKey returns the string key of a pod.
func PodKey(pod *v1.Pod) common_info.PodID {
	if key, err := clientcache.MetaNamespaceKeyFunc(pod); err != nil {
		return common_info.PodID(fmt.Sprintf("%v/%v", pod.Namespace, pod.Name))
	} else {
		return common_info.PodID(key)
	}
}

func getPodGroupID(pod *v1.Pod) common_info.PodGroupID {
	if gn, found := pod.Annotations[commonconstants.PodGroupAnnotationForPod]; found && len(gn) != 0 {
		return common_info.NewPodGroupID(pod.Namespace, gn)
	}

	return ""
}

func getPodResourceRequest(pod *v1.Pod) *resource_info.ResourceRequirements {
	reqs := resourcehelpers.PodRequests(pod, resourcehelpers.PodResourcesOptions{
		UseStatusResources: true,
		ExcludeOverhead:    true,
	})
	result := resource_info.RequirementsFromResourceList(reqs)

	if pod.Spec.Overhead != nil {
		overheadReq := resource_info.RequirementsFromResourceList(pod.Spec.Overhead)
		result.BaseResource.Add(&overheadReq.BaseResource)
	}

	result.ScalarResources()[resource_info.PodsResourceName] = 1

	return result
}

func getTaskStatus(pod *v1.Pod, bindRequest *bindrequest_info.BindRequestInfo, stuckInReleasingThreshold time.Duration) pod_status.PodStatus {
	switch pod.Status.Phase {
	case v1.PodRunning:
		if pod.DeletionTimestamp != nil {
			if time.Since(pod.DeletionTimestamp.Time) > stuckInReleasingThreshold {
				return pod_status.StuckInReleasing
			}
			return pod_status.Releasing
		}

		return pod_status.Running
	case v1.PodPending:
		if pod.DeletionTimestamp != nil {
			return pod_status.Releasing
		}

		if len(pod.Spec.NodeName) != 0 {
			return pod_status.Bound
		}

		if bindRequest != nil {
			return pod_status.Binding
		}

		if len(pod.Spec.SchedulingGates) > 0 {
			return pod_status.Gated
		}

		return pod_status.Pending
	case v1.PodUnknown:
		return pod_status.Unknown
	case v1.PodSucceeded:
		return pod_status.Succeeded
	case v1.PodFailed:
		return pod_status.Failed
	}

	return pod_status.Unknown
}

// claimsWithKnownAllocations returns the pod's claims, with the allocation from ResourceClaimInfo filled in
// for claims whose status has none yet. This covers a pod whose bind request already picked its devices
// before the binder wrote them to the claim, so that the GPU count of an "All" request is the number of
// devices it was given rather than the pre-allocation placeholder.
func (pi *PodInfo) claimsWithKnownAllocations(draPodClaims []*resourceapi.ResourceClaim) []*resourceapi.ResourceClaim {
	allocationByClaimName := map[string]*resourceapi.AllocationResult{}
	for _, podClaim := range pi.Pod.Spec.ResourceClaims {
		claimInfo, found := pi.ResourceClaimInfo[podClaim.Name]
		if !found || claimInfo == nil || claimInfo.Allocation == nil {
			continue
		}
		claimName, err := resources.GetResourceClaimName(pi.Pod, &podClaim)
		if err != nil {
			continue
		}
		allocationByClaimName[claimName] = claimInfo.Allocation
	}
	if len(allocationByClaimName) == 0 {
		return draPodClaims
	}

	claims := make([]*resourceapi.ResourceClaim, 0, len(draPodClaims))
	for _, claim := range draPodClaims {
		allocation, found := allocationByClaimName[claim.Name]
		if claim.Status.Allocation != nil || !found {
			claims = append(claims, claim)
			continue
		}
		claimWithAllocation := *claim
		claimWithAllocation.Status.Allocation = allocation
		claims = append(claims, &claimWithAllocation)
	}
	return claims
}

func (pi *PodInfo) updatePodAdditionalFields(bindRequest *bindrequest_info.BindRequestInfo, draPodClaims ...*resourceapi.ResourceClaim) {
	if bindRequest != nil && len(bindRequest.BindRequest.Spec.SelectedFractionalGpuGroupsOrDefault()) > 0 {
		pi.SetFractionalGpuGroups(bindRequest.BindRequest.Spec.SelectedFractionalGpuGroupsOrDefault())
	} else {
		pi.SetFractionalGpuGroups(schedulingv1alpha2.NewFractionalGpuGroups(
			resources.GetGpuGroups(pi.Pod),
			pi.RequestedGPUComputeSharingMode(),
		))
	}

	if bindRequest != nil && len(bindRequest.BindRequest.Spec.ReceivedResourceType) > 0 {
		pi.ResourceReceivedType = ResourceReceivedType(bindRequest.BindRequest.Spec.ReceivedResourceType)
	} else {
		resourceReceivedType, found := pi.Pod.Annotations[ReceivedResourceTypeAnnotationName]
		if found && resourceReceivedType != string(ReceivedTypeNone) {
			pi.ResourceReceivedType = ResourceReceivedType(resourceReceivedType)
		}
	}

	gpuFractionReq, err := resources.ParsePodGPUFractionRequest(pi.Pod)
	if err != nil {
		log.InfraLogger.Errorf("Failed to parse GPU fraction request for pod %s/%s: %s", pi.Pod.Namespace, pi.Pod.Name, err)
	}
	if gpuFractionReq != nil {
		if gpuFractionReq.Memory != nil {
			pi.GpuRequirement = *resource_info.NewGpuResourceRequirementWithGpus(
				0, gpuFractionReq.Memory.Value()/resources.BytesInMiB)
			pi.ResourceRequestType = RequestTypeGpuMemory
		} else if gpuFractionReq.Portion > 0 {
			pi.GpuRequirement = *resource_info.NewGpuResourceRequirementWithGpus(gpuFractionReq.Portion, 0)
			pi.ResourceRequestType = RequestTypeFraction
		}
		if gpuFractionReq.NumDevices > 1 {
			memMiB := int64(0)
			if gpuFractionReq.Memory != nil {
				memMiB = gpuFractionReq.Memory.Value() / resources.BytesInMiB
			}
			pi.GpuRequirement = *resource_info.NewGpuResourceRequirementWithMultiFraction(
				gpuFractionReq.NumDevices, gpuFractionReq.Portion, memMiB)
		}
	}

	pi.HasDRAGPUClaim = slices.ContainsFunc(draPodClaims, resources.IsGpuResourceClaim)
	if len(draPodClaims) > 0 {
		draGpus := resources.ExtractDRAGPUResourcesFromClaims(pi.claimsWithKnownAllocations(draPodClaims))
		pi.GpuRequirement.SetDraGpus(draGpus)
	}

	pi.updateLegacyMigResourceRequestFromAnnotations()
	if len(pi.GpuRequirement.MigResources()) > 0 {
		pi.ResourceRequestType = RequestTypeMigInstance
	}
	pi.rebuildResReqVector()
}

// updateLegacyMigResourceRequestFromAnnotations updates the mig resource request of legacy MIG pods
func (pi *PodInfo) updateLegacyMigResourceRequestFromAnnotations() {
	for annotationName, annotationValue := range pi.Pod.Annotations {
		if resource_info.IsMigResource(v1.ResourceName(annotationName)) {
			value, err := strconv.ParseInt(annotationValue, 10, 64)
			if err != nil {
				log.InfraLogger.V(2).Infof("Could not parse pod annotation of mig resource as int64. Annotation: %v, Value: %v", annotationName, annotationValue)
				continue
			}
			migResources := map[v1.ResourceName]int64{
				v1.ResourceName(annotationName): value,
			}
			pi.GpuRequirement = *resource_info.NewGpuResourceRequirementWithMig(migResources)
			pi.IsLegacyMIGtask = true
		}
	}
}

// rebuildResReqVector rebuilds ResReqVector from the current vector base resources and GpuRequirement.
func (pi *PodInfo) rebuildResReqVector() {
	pi.ResReqVector.Set(resource_info.GPUIndex, pi.GpuRequirement.GPUs()+float64(pi.GpuRequirement.GetDraGpusCount()))
	for migName, migCount := range pi.GpuRequirement.MigResources() {
		if idx := pi.VectorMap.GetIndex(migName); idx >= 0 {
			pi.ResReqVector.Set(idx, float64(migCount))
		}
	}
}

func (pi *PodInfo) ShouldAllocate(isRealAllocation bool) bool {
	return pi.Status == pod_status.Pending ||
		(!isRealAllocation && pi.Status == pod_status.Releasing && pi.IsVirtualStatus)
}

func (o *TaskInfoOptions) ApplyOptions(opts ...TaskInfoOptions) *TaskInfoOptions {
	for _, opt := range opts {
		o.ApplyToList(opt)
	}
	return o
}

func (o *TaskInfoOptions) ApplyToList(inputOptions TaskInfoOptions) {
	if inputOptions.BindRequest != nil {
		o.BindRequest = inputOptions.BindRequest
	}
	if len(inputOptions.DraPodClaims) > 0 {
		o.DraPodClaims = inputOptions.DraPodClaims
	}
	if inputOptions.StuckInReleasingThreshold > 0 {
		o.StuckInReleasingThreshold = inputOptions.StuckInReleasingThreshold
	}
}
