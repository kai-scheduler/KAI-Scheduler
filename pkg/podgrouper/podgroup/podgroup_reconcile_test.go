// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package podgroup

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func TestApplyToClusterSkipsUnchangedJobAfterAPIRoundTrip(t *testing.T) {
	metadata := Metadata{
		Name:         "pg-train",
		Namespace:    "default",
		Queue:        "train",
		MinAvailable: 512,
		Owner:        metav1.OwnerReference{APIVersion: "batch/v1", Kind: "Job", Name: "train", UID: "job-uid"},
		Labels:       map[string]string{"app": "train"},
		Annotations:  map[string]string{"kai.scheduler/min-member": "512"},
	}
	// The API omits empty subGroups. A fake client alone would retain the empty slice.
	data, err := json.Marshal((&Handler{}).createPodGroupForMetadata(metadata))
	require.NoError(t, err)
	stored := &v2alpha2.PodGroup{}
	require.NoError(t, json.Unmarshal(data, stored))
	require.Nil(t, stored.Spec.SubGroups)

	scheme := runtime.NewScheme()
	require.NoError(t, v2alpha2.AddToScheme(scheme))
	updates := 0
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(stored).
		WithInterceptorFuncs(interceptor.Funcs{
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				updates++
				return c.Update(ctx, obj, opts...)
			},
		}).Build()
	handler := NewHandler(c, "kai.scheduler/node-pool", "kai.scheduler/queue")
	created, err := handler.ApplyToCluster(t.Context(), metadata)
	require.NoError(t, err)
	require.False(t, created)
	require.Zero(t, updates, "a sibling pod must not rewrite the same PodGroup")

	metadata.SubGroups = []*SubGroupMetadata{{Name: "workers", MinAvailable: 512}}
	created, err = handler.ApplyToCluster(t.Context(), metadata)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, 1, updates)
	metadata.SubGroups = nil
	created, err = handler.ApplyToCluster(t.Context(), metadata)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, 2, updates, "removing the last subgroup must still update the PodGroup")
}

func TestPodGroupEmptyMetadataAfterAPIRoundTrip(t *testing.T) {
	// Empty labels and annotations are omitted by the API as well.
	desired := &v2alpha2.PodGroup{ObjectMeta: metav1.ObjectMeta{
		Labels: map[string]string{}, Annotations: map[string]string{},
	}}
	stored := &v2alpha2.PodGroup{}
	require.True(t, podGroupsEqual(stored, desired))
	desired.Labels["app"] = ""
	require.False(t, podGroupsEqual(stored, desired), "an explicitly requested label still needs to be added")
}
