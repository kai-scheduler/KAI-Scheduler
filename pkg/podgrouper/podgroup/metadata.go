// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package podgroup

import (
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type TopologyConstraintMetadata struct {
	PreferredTopologyLevel string
	RequiredTopologyLevel  string
	Topology               string
}

type SubGroupMetadata struct {
	Name                string
	MinAvailable        int32
	MinSubGroup         *int32
	Parent              *string
	PodsReferences      []string
	TopologyConstraints *TopologyConstraintMetadata
}

type Metadata struct {
	Annotations          map[string]string
	Labels               map[string]string
	PriorityClassName    string
	Preemptibility       v2alpha2.Preemptibility
	PreemptionDelay      *metav1.Duration
	StalenessGracePeriod *metav1.Duration
	Queue                string
	Namespace            string
	Name                 string
	MinAvailable         int32
	MinSubGroup          *int32
	Owner                metav1.OwnerReference
	SubGroups            []*SubGroupMetadata

	PreferredTopologyLevel string
	RequiredTopologyLevel  string
	Topology               string

	// PluginName is the name of the grouper plugin that computed the metadata. It is used for metrics and is not
	// applied to the PodGroup.
	PluginName string
}

func (m *Metadata) FindSubGroupForPod(podNamespace, podName string) *SubGroupMetadata {
	if m.Namespace != podNamespace {
		return nil
	}
	for _, subGroup := range m.SubGroups {
		for _, podRef := range subGroup.PodsReferences {
			if podRef == podName {
				return subGroup
			}
		}
	}
	return nil
}
