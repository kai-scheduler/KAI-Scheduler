// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package dra_fake

import (
	"fmt"

	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/rand"

	"github.com/kai-scheduler/api/constants"
)

type TestDRAObjects struct {
	DeviceClasses  []string
	ResourceSlices []*TestResourceSlice
	ResourceClaims []*TestResourceClaim
	// ExtendedResources maps an extended resource to the device class that provides it.
	ExtendedResources map[v1.ResourceName]string
}

type TestResourceSlice struct {
	Name            string
	DeviceClassName string

	// NodeName identifies the node which provides the resources in this pool.
	// A field selector can be used to list only ResourceSlice
	// objects belonging to a certain node.
	//
	// This field can be used to limit access from nodes to ResourceSlices with
	// the same node name. It also indicates to autoscalers that adding
	// new nodes of the same type as some old node might also make new
	// resources available.
	//
	// Exactly one of NodeName, NodeSelector and AllNodes must be set.
	// This field is immutable.
	//
	// +optional
	// +oneOf=NodeSelection
	NodeName string `json:"nodeName,omitempty" protobuf:"bytes,3,opt,name=nodeName"`

	// NodeSelector defines which nodes have access to the resources in the pool,
	// when that pool is not limited to a single node.
	//
	// Must use exactly one term.
	//
	// Exactly one of NodeName, NodeSelector and AllNodes must be set.
	//
	// +optional
	// +oneOf=NodeSelection
	NodeSelector *v1.NodeSelector `json:"nodeSelector,omitempty" protobuf:"bytes,4,opt,name=nodeSelector"`

	// AllNodes indicates that all nodes have access to the resources in the pool.
	//
	// Exactly one of NodeName, NodeSelector and AllNodes must be set.
	//
	// +optional
	// +oneOf=NodeSelection
	AllNodes bool `json:"allNodes,omitempty" protobuf:"bytes,5,opt,name=allNodes"`

	Count int
	// Models are the "model" attributes of the first devices, for nodes with different kinds of devices.
	Models []string
}

type TestResourceClaim struct {
	// Name can be used to reference this request in a pod.spec.containers[].resources.claims
	// entry and in a constraint of the claim.
	//
	// Must be a DNS label.
	//
	// +required
	Name string `json:"name" protobuf:"bytes,1,name=name"`

	Namespace string

	// Labels are the labels to apply to the ResourceClaim.
	// This is useful for testing shared claims that require queue labels.
	//
	// +optional
	Labels map[string]string `json:"labels,omitempty"`

	// DeviceClassName references a specific DeviceClass, which can define
	// additional configuration and selectors to be inherited by this
	// request.
	//
	// A class is required. Which classes are available depends on the cluster.
	//
	// Administrators may use this to restrict which devices may get
	// requested by only installing classes with selectors for permitted
	// devices. If users are free to request anything without restrictions,
	// then administrators can create an empty DeviceClass for users
	// to reference.
	//
	// +required
	DeviceClassName string `json:"deviceClassName" protobuf:"bytes,2,name=deviceClassName"`

	// Count is used only when the count mode is "ExactCount". Must be greater than zero.
	// If AllocationMode is ExactCount and this field is not specified, the default is one.
	//
	// +optional
	// +oneOf=AllocationMode
	Count int64 `json:"count,omitempty" protobuf:"bytes,5,opt,name=count"`

	ClaimStatus *resourceapi.ResourceClaimStatus `json:"claimStatus,omitempty" protobuf:"bytes,7,opt,name=claimStatus"`

	Finalizers []string
	// OwnerPodName makes the claim one generated for that pod, whose fake UID is its name.
	OwnerPodName string
	// Model restricts the claim to devices with this "model" attribute.
	Model string
	// ForExtendedResource marks the claim as the implicit one of its owner's extended resources.
	ForExtendedResource bool
}

func RandomReservedForReferences(numReferences int) []resourceapi.ResourceClaimConsumerReference {
	var references []resourceapi.ResourceClaimConsumerReference
	for index := range numReferences {
		references = append(references,
			resourceapi.ResourceClaimConsumerReference{
				Resource: "pods",
				Name:     fmt.Sprintf("pod-%d", index),
				UID:      types.UID(rand.String(8)),
			})
	}
	return references
}

// NewTestResourceClaim returns a single-device claim of the nvidia.com/gpu class, labeled with its queue.
func NewTestResourceClaim(name, namespace, queue string) *TestResourceClaim {
	return &TestResourceClaim{
		Name:            name,
		Namespace:       namespace,
		DeviceClassName: "nvidia.com/gpu",
		Count:           1,
		Labels:          map[string]string{constants.DefaultQueueLabel: queue},
	}
}

// WithAllocation allocates the claim a device of the node's pool and reserves it for the pod,
// whose fake UID is its name.
func (c *TestResourceClaim) WithAllocation(nodeName, device, podName string) *TestResourceClaim {
	c.ClaimStatus = &resourceapi.ResourceClaimStatus{
		Allocation: &resourceapi.AllocationResult{
			Devices: resourceapi.DeviceAllocationResult{
				Results: []resourceapi.DeviceRequestAllocationResult{
					{Request: c.Name, Driver: "nvidia.com/gpu", Pool: nodeName, Device: device},
				},
			},
		},
		ReservedFor: []resourceapi.ResourceClaimConsumerReference{
			{Resource: "pods", Name: podName, UID: types.UID(podName)},
		},
	}
	return c
}

// GeneratedFor marks the claim as generated from a template for the pod, which owns it.
func (c *TestResourceClaim) GeneratedFor(podName string) *TestResourceClaim {
	c.OwnerPodName = podName
	return c
}
