// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale_adjuster

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"

	testutils "github.com/kai-scheduler/KAI-scheduler/pkg/nodescaleadjuster/test-utils"
)

func Test_groupByNodeConstraints(t *testing.T) {
	zoneTerm := func(zone string) corev1.NodeSelectorTerm {
		return corev1.NodeSelectorTerm{MatchExpressions: []corev1.NodeSelectorRequirement{
			{Key: "zone", Operator: corev1.NodeSelectorOpIn, Values: []string{zone}},
		}}
	}
	requiredZone := func(zone string) corev1.PodSpec {
		return corev1.PodSpec{Affinity: &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
				NodeSelectorTerms: []corev1.NodeSelectorTerm{zoneTerm(zone)},
			},
		}}}
	}
	preferredZone := func(zone string) corev1.PodSpec {
		return corev1.PodSpec{Affinity: &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{
			PreferredDuringSchedulingIgnoredDuringExecution: []corev1.PreferredSchedulingTerm{
				{Weight: 1, Preference: zoneTerm(zone)},
			},
		}}}
	}
	toleration := func(key string) corev1.PodSpec {
		return corev1.PodSpec{Tolerations: []corev1.Toleration{{Key: key, Operator: corev1.TolerationOpExists}}}
	}

	tests := []struct {
		name          string
		first, second corev1.PodSpec
		wantSameGroup bool
	}{
		{"no constraints", corev1.PodSpec{}, corev1.PodSpec{}, true},
		{
			"nil and empty constraints",
			corev1.PodSpec{},
			corev1.PodSpec{NodeSelector: map[string]string{}, Tolerations: []corev1.Toleration{}, Affinity: &corev1.Affinity{}},
			true,
		},
		{"same required node affinity", requiredZone("a"), requiredZone("a"), true},
		{"different required node affinity", requiredZone("a"), requiredZone("b"), false},
		{"different preferred node affinity", preferredZone("a"), preferredZone("b"), true},
		{"same tolerations", toleration("a"), toleration("a"), true},
		{"different tolerations", toleration("a"), toleration("b"), false},
		{
			"different node selectors",
			corev1.PodSpec{NodeSelector: map[string]string{"gpu-type": "h100"}},
			corev1.PodSpec{NodeSelector: map[string]string{"gpu-type": "t4"}},
			false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			first := testutils.CreateUnschedulableFractionPod("pod1", "ns1", "0.5", 1)
			first.Spec = tt.first
			second := testutils.CreateUnschedulableFractionPod("pod2", "ns1", "0.5", 1)
			second.Spec = tt.second

			groups := groupByNodeConstraints([]*corev1.Pod{first, second}, nil)

			if tt.wantSameGroup {
				assert.Len(t, groups, 1)
				assert.Equal(t, []*corev1.Pod{first, second}, groups[0].unschedulablePods)
			} else {
				assert.Len(t, groups, 2)
				assert.Equal(t, []*corev1.Pod{first}, groups[0].unschedulablePods)
				assert.Equal(t, []*corev1.Pod{second}, groups[1].unschedulablePods)
			}
		})
	}
}

func Test_groupByNodeConstraints_scalingPodWithoutUnschedulablePod(t *testing.T) {
	h100Pod := withNodeSelector(testutils.CreateUnschedulableFractionPod("pod1", "ns1", "0.5", 1), "h100")
	t4Pod := withNodeSelector(testutils.CreateUnschedulableFractionPod("pod2", "ns1", "0.5", 1), "t4")
	t4ScalingPod := withNodeSelector(testutils.CreateScalingPod("ns1", "other", 1), "t4")
	a100ScalingPod := withNodeSelector(testutils.CreateScalingPod("ns1", "another", 1), "a100")

	groups := groupByNodeConstraints([]*corev1.Pod{h100Pod, t4Pod}, []*corev1.Pod{t4ScalingPod, a100ScalingPod})

	assert.Len(t, groups, 2)
	assert.Empty(t, groups[0].scalingPods)
	assert.Equal(t, []*corev1.Pod{t4ScalingPod}, groups[1].scalingPods)
}
