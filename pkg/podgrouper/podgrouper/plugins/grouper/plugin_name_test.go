// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package grouper

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/kai-scheduler/KAI-scheduler/pkg/podgrouper/podgroup"
)

type fakeGrouper struct {
	name     string
	metadata *podgroup.Metadata
	err      error
}

func (g *fakeGrouper) Name() string { return g.name }

func (g *fakeGrouper) GetPodGroupMetadata(
	_ *unstructured.Unstructured, _ *v1.Pod, _ ...*metav1.PartialObjectMetadata,
) (*podgroup.Metadata, error) {
	return g.metadata, g.err
}

type delegatingGrouper struct {
	delegate Grouper
}

func (g *delegatingGrouper) Name() string { return "delegating" }

func (g *delegatingGrouper) GetPodGroupMetadata(
	topOwner *unstructured.Unstructured, pod *v1.Pod, otherOwners ...*metav1.PartialObjectMetadata,
) (*podgroup.Metadata, error) {
	return GetPodGroupMetadata(g.delegate, topOwner, pod, otherOwners...)
}

func TestGetPodGroupMetadata(t *testing.T) {
	errGrouping := errors.New("failed to group")

	tests := []struct {
		name               string
		plugin             Grouper
		expectedMetadata   *podgroup.Metadata
		expectedErr        error
		expectedPluginName string
	}{
		{
			name:             "sets the plugin name on the metadata",
			plugin:           &fakeGrouper{name: "inner", metadata: &podgroup.Metadata{Name: "pg"}},
			expectedMetadata: &podgroup.Metadata{Name: "pg", PluginName: "inner"},
		},
		{
			name:             "keeps the name of the plugin delegated to",
			plugin:           &delegatingGrouper{delegate: &fakeGrouper{name: "inner", metadata: &podgroup.Metadata{Name: "pg"}}},
			expectedMetadata: &podgroup.Metadata{Name: "pg", PluginName: "inner"},
		},
		{
			name:   "returns no metadata when the plugin returns none",
			plugin: &fakeGrouper{name: "inner"},
		},
		{
			name:               "records the plugin that returned an error",
			plugin:             &fakeGrouper{name: "inner", err: errGrouping},
			expectedErr:        errGrouping,
			expectedPluginName: "inner",
		},
		{
			name:               "keeps the plugin delegated to that returned an error",
			plugin:             &delegatingGrouper{delegate: &fakeGrouper{name: "inner", err: errGrouping}},
			expectedErr:        errGrouping,
			expectedPluginName: "inner",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			metadata, err := GetPodGroupMetadata(tt.plugin, &unstructured.Unstructured{}, &v1.Pod{})

			assert.Equal(t, tt.expectedMetadata, metadata)
			if tt.expectedErr == nil {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, tt.expectedErr)
			assert.EqualError(t, err, tt.expectedErr.Error())
			assert.Equal(t, tt.expectedPluginName, FailedPluginName(err))
		})
	}
}

func TestFailedPluginName(t *testing.T) {
	assert.Equal(t, "", FailedPluginName(nil))
	assert.Equal(t, "", FailedPluginName(errors.New("failed to group")))
	assert.Equal(t, "inner", FailedPluginName(&PluginError{PluginName: "inner", Err: errors.New("failed to group")}))
}
