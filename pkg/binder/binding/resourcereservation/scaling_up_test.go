// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package resourcereservation

import (
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func TestReservationWithPendingScalingPod(t *testing.T) {
	node := &v1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node", Labels: map[string]string{"gpu": "a100"}},
		Spec:       v1.NodeSpec{Taints: []v1.Taint{{Key: "team", Value: "a", Effect: v1.TaintEffectNoSchedule}}},
		Status: v1.NodeStatus{Allocatable: v1.ResourceList{
			v1.ResourceMemory: resource.MustParse("1Ti"), "nvidia.com/gpu": resource.MustParse("8"),
		}},
	}
	requests := func(name v1.ResourceName, quantity string) v1.Container {
		return v1.Container{Resources: v1.ResourceRequirements{
			Requests: v1.ResourceList{name: resource.MustParse(quantity)},
		}}
	}
	tolerations := []v1.Toleration{{Key: "team", Operator: v1.TolerationOpExists}}
	deleted := metav1.Now()
	tests := map[string]struct {
		spec      v1.PodSpec
		scheduled v1.ConditionStatus
		deleted   *metav1.Time
		blocked   bool
	}{
		"fits an empty node": {
			spec:      v1.PodSpec{Tolerations: tolerations, Containers: []v1.Container{requests("nvidia.com/gpu", "8")}},
			scheduled: v1.ConditionFalse, blocked: true,
		},
		"already scheduled": {
			spec: v1.PodSpec{Tolerations: tolerations}, scheduled: v1.ConditionTrue,
		},
		"being deleted": {
			spec: v1.PodSpec{Tolerations: tolerations}, scheduled: v1.ConditionFalse, deleted: &deleted,
		},
		"selects another kind of node": {
			spec:      v1.PodSpec{Tolerations: tolerations, NodeSelector: map[string]string{"gpu": "h100"}},
			scheduled: v1.ConditionFalse,
		},
		"does not tolerate the node": {
			scheduled: v1.ConditionFalse,
		},
		"larger than the node": {
			spec:      v1.PodSpec{Tolerations: tolerations, Containers: []v1.Container{requests("memory", "2Ti")}},
			scheduled: v1.ConditionFalse,
		},
		"containers together larger than the node": {
			spec: v1.PodSpec{Tolerations: tolerations,
				Containers: []v1.Container{requests("memory", "600Gi"), requests("memory", "600Gi")}},
			scheduled: v1.ConditionFalse,
		},
		"init container larger than the node": {
			spec:      v1.PodSpec{Tolerations: tolerations, InitContainers: []v1.Container{requests("memory", "2Ti")}},
			scheduled: v1.ConditionFalse,
		},
		"overhead does not fit the node": {
			spec: v1.PodSpec{Tolerations: tolerations, Containers: []v1.Container{requests("memory", "1Ti")},
				Overhead: v1.ResourceList{v1.ResourceMemory: resource.MustParse("1Gi")}},
			scheduled: v1.ConditionFalse,
		},
		"requests a resource the node does not have": {
			spec:      v1.PodSpec{Tolerations: tolerations, Containers: []v1.Container{requests("example.com/device", "1")}},
			scheduled: v1.ConditionFalse,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			scalingPod := &v1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name: "scaling", Namespace: "kai-scale-adjust", DeletionTimestamp: tt.deleted, Finalizers: []string{"test"},
				},
				Spec:   tt.spec,
				Status: v1.PodStatus{Conditions: []v1.PodCondition{{Type: v1.PodScheduled, Status: tt.scheduled}}},
			}
			rsc := &service{
				kubeClient:          fake.NewClientBuilder().WithObjects(node, scalingPod).Build(),
				namespace:           "kai-resource-reservation",
				scalingPodNamespace: "kai-scale-adjust",
			}
			_, err := rsc.createGPUReservationPod(t.Context(), nil, node.Name, schedulingv1alpha2.FractionalGpuGroup{ID: "group"})
			if tt.blocked {
				require.ErrorContains(t, err, "cluster is scaling up")
			} else {
				require.NoError(t, err)
			}
		})
	}
}
