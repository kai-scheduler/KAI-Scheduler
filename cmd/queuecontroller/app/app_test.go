// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	v2 "github.com/kai-scheduler/api/scheduling/v2"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestCacheStripsManagedFields(t *testing.T) {
	options := getCacheOptions()
	require.NotNil(t, options.DefaultTransform)

	objectMeta := metav1.ObjectMeta{
		Name:          "test-object",
		Labels:        map[string]string{"team": "research"},
		ManagedFields: []metav1.ManagedFieldsEntry{{Manager: "kube-controller-manager"}},
	}

	tests := []struct {
		name   string
		object client.Object
	}{
		{name: "queue", object: &v2.Queue{ObjectMeta: objectMeta}},
		{name: "pod group", object: &v2alpha2.PodGroup{ObjectMeta: objectMeta}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transformed, err := options.DefaultTransform(tt.object)
			require.NoError(t, err)

			cached, ok := transformed.(client.Object)
			require.True(t, ok)
			require.Empty(t, cached.GetManagedFields())
			require.Equal(t, "test-object", cached.GetName())
			require.Equal(t, map[string]string{"team": "research"}, cached.GetLabels())
		})
	}
}
