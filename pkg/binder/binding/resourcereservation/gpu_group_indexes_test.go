// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package resourcereservation

import (
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings/testutil"
	"github.com/kai-scheduler/api/constants"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func TestPodGPUGroups(t *testing.T) {
	for _, tc := range []struct {
		name   string
		labels map[string]string
		groups []string
	}{
		{name: "no labels"},
		{
			name:   "additional group only",
			labels: map[string]string{constants.MultiGpuGroupLabelPrefix + "gpu-a": "gpu-a"},
			groups: []string{"gpu-a"},
		},
		{
			name: "mismatched additional label is ignored",
			labels: map[string]string{
				constants.GPUGroup:                           "primary",
				constants.MultiGpuGroupLabelPrefix + "gpu-a": "gpu-b",
			},
			groups: []string{"primary"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Labels: tc.labels}}
			require.ElementsMatch(t, tc.groups, PodGPUGroups(pod))
		})
	}
}

func TestPodNodeName(t *testing.T) {
	require.Empty(t, PodNodeName(&v1.Pod{}))
	require.Equal(t, []string{"node-a"}, PodNodeName(&v1.Pod{Spec: v1.PodSpec{NodeName: "node-a"}}))
}

func TestBindRequestGPUGroups(t *testing.T) {
	request := &schedulingv1alpha2.BindRequest{
		ObjectMeta: metav1.ObjectMeta{Namespace: "workloads", Name: "bind-request"},
		Spec: schedulingv1alpha2.BindRequestSpec{
			PodName: "worker", SelectedNode: "node", SelectedFractionalGpuGroups: []schedulingv1alpha2.FractionalGpuGroup{{ID: "gpu-a"}, {ID: "gpu-b"}},
		},
	}
	wire, err := testutil.WithRequests(t.Context(), request)
	require.NoError(t, err)
	for _, group := range []string{"gpu-a", "gpu-b"} {
		t.Run(group, func(t *testing.T) {
			requests := wire.Server.ForGroup(group)
			require.Len(t, requests, 1)
			require.Equal(t, request.Namespace, requests[0].Namespace)
			require.Equal(t, request.Name, requests[0].Name)
			require.Equal(t, request.Spec, requests[0].Spec)
		})
	}
}
