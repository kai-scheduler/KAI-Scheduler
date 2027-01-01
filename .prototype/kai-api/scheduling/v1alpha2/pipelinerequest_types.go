// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package v1alpha2

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// PipelineRequestSpec records the placement chosen for a pending pod that waits for resources to be freed.
type PipelineRequestSpec struct {
	// PodName is the name of the pod the placement was chosen for
	PodName string `json:"podName,omitempty"`

	// PodUID is the UID of the pod the placement was chosen for
	PodUID types.UID `json:"podUID,omitempty"`

	// SelectedNode is the name of the node the pod waits for
	SelectedNode string `json:"selectedNode,omitempty"`

	// SelectedFractionalGpuGroups is the selected GPU groups for fractional GPU resources.
	SelectedFractionalGpuGroups []FractionalGpuGroup `json:"selectedFractionalGpuGroups,omitempty"`

	// ResourceClaimAllocations is the list of resource claim allocations chosen for the pod
	ResourceClaimAllocations []ResourceClaimAllocation `json:"resourceClaimAllocations,omitempty"`

	// ExtendedResourceClaimAllocation holds the allocation for the synthetic DRA claim
	// created to satisfy extended resource requests backed by a DeviceClass.
	ExtendedResourceClaimAllocation *ExtendedResourceClaimAllocation `json:"extendedResourceClaimAllocation,omitempty"`

	// PredictedNUMAZones is the scheduler's predicted NUMA placement of the pod's resources on the
	// selected node.
	PredictedNUMAZones []NUMAZonePlacement `json:"predictedNUMAZones,omitempty"`

	// PredictedNUMAMemoryGroups is the scheduler's predicted Memory Manager groups on the selected node.
	PredictedNUMAMemoryGroups []NUMAMemoryGroupPlacement `json:"predictedNUMAMemoryGroups,omitempty"`
}

// SelectedFractionalGpuGroupsOrDefault returns the selected GPU groups with an explicit compute sharing mode.
func (spec *PipelineRequestSpec) SelectedFractionalGpuGroupsOrDefault() []FractionalGpuGroup {
	if len(spec.SelectedFractionalGpuGroups) == 0 {
		return nil
	}
	groups := make([]FractionalGpuGroup, 0, len(spec.SelectedFractionalGpuGroups))
	for _, group := range spec.SelectedFractionalGpuGroups {
		groups = append(groups, group.WithDefaults())
	}
	return groups
}

// +genclient
// +kubebuilder:object:root=true
// +kubebuilder:storageversion

// PipelineRequest is the Schema for the pipelinerequests API
type PipelineRequest struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec PipelineRequestSpec `json:"spec,omitempty"`
}

// +kubebuilder:object:root=true

// PipelineRequestList contains a list of PipelineRequest.
type PipelineRequestList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PipelineRequest `json:"items"`
}

func init() {
	SchemeBuilder.Register(&PipelineRequest{}, &PipelineRequestList{})
}
