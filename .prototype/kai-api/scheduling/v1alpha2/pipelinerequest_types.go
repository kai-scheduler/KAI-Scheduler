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
