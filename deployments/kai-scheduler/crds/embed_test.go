// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package crds

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestLoadEmbeddedCRDsUnstructured(t *testing.T) {
	typed, err := LoadEmbeddedCRDs()
	require.NoError(t, err)
	require.NotEmpty(t, typed)

	objects, err := LoadEmbeddedCRDsUnstructured()
	require.NoError(t, err)
	require.Len(t, objects, len(typed))

	for i, obj := range objects {
		assert.Equal(t, "CustomResourceDefinition", obj.GetKind())
		assert.Equal(t, typed[i].Name, obj.GetName())
		group, found, err := unstructured.NestedString(obj.Object, "spec", "group")
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, typed[i].Spec.Group, group)
	}
}

func TestReadinessPrinterColumns(t *testing.T) {
	crds, err := LoadEmbeddedCRDs()
	require.NoError(t, err)

	expected := map[string][]string{
		"configs.kai.scheduler":          {"Ready", "Age"},
		"schedulingshards.kai.scheduler": {"Ready", "Partition", "Age"},
	}
	for name, columns := range expected {
		var found bool
		for _, crd := range crds {
			if crd.Name != name {
				continue
			}
			found = true
			var names []string
			for _, col := range crd.Spec.Versions[0].AdditionalPrinterColumns {
				names = append(names, col.Name)
			}
			assert.Equal(t, columns, names, name)
		}
		assert.True(t, found, "CRD %s not found", name)
	}
}
