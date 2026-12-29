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
)

func TestIsScalingUpForNode(t *testing.T) {
	node := &v1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node", Labels: map[string]string{"gpu": "a100"}},
		Spec:       v1.NodeSpec{Taints: []v1.Taint{{Key: "team", Value: "a", Effect: v1.TaintEffectNoSchedule}}},
		Status:     v1.NodeStatus{Allocatable: v1.ResourceList{v1.ResourceMemory: resource.MustParse("1Ti")}},
	}
	requests := func(memory string) []v1.Container {
		return []v1.Container{{Resources: v1.ResourceRequirements{
			Requests: v1.ResourceList{v1.ResourceMemory: resource.MustParse(memory)},
		}}}
	}
	tolerations := []v1.Toleration{{Key: "team", Operator: v1.TolerationOpExists}}
	deleted := metav1.Now()
	tests := map[string]struct {
		spec      v1.PodSpec
		scheduled v1.ConditionStatus
		deleted   *metav1.Time
		expected  bool
	}{
		"may be placed on the node": {v1.PodSpec{Tolerations: tolerations}, v1.ConditionFalse, nil, true},
		"already scheduled":         {v1.PodSpec{Tolerations: tolerations}, v1.ConditionTrue, nil, false},
		"being deleted":             {v1.PodSpec{Tolerations: tolerations}, v1.ConditionFalse, &deleted, false},
		"selects another kind of node": {v1.PodSpec{Tolerations: tolerations, NodeSelector: map[string]string{"gpu": "h100"}},
			v1.ConditionFalse, nil, false},
		"fits an empty node": {v1.PodSpec{Tolerations: tolerations, Containers: requests("1Ti")}, v1.ConditionFalse, nil, true},
		"larger than the node": {v1.PodSpec{Tolerations: tolerations, Containers: requests("2Ti")}, v1.ConditionFalse, nil,
			false},
		"does not tolerate the node": {v1.PodSpec{}, v1.ConditionFalse, nil, false},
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
				scalingPodNamespace: "kai-scale-adjust",
			}
			require.Equal(t, tt.expected, rsc.isScalingUpForNode(t.Context(), "node"))
		})
	}
}
