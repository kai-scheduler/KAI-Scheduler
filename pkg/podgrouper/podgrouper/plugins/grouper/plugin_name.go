// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package grouper

import (
	"errors"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/kai-scheduler/KAI-scheduler/pkg/podgrouper/podgroup"
)

// PluginError is an error returned by a grouper plugin, along with the name of that plugin.
type PluginError struct {
	PluginName string
	Err        error
}

func (e *PluginError) Error() string {
	return e.Err.Error()
}

func (e *PluginError) Unwrap() error {
	return e.Err
}

// GetPodGroupMetadata runs plugin and records which plugin computed the result: the plugin name is set on the
// returned metadata, and a returned error is wrapped in a PluginError. When plugin delegates to another plugin
// through this function, the name recorded for that other plugin is kept, so the result names the plugin that
// actually handled the workload.
func GetPodGroupMetadata(
	plugin Grouper, topOwner *unstructured.Unstructured, pod *v1.Pod, otherOwners ...*metav1.PartialObjectMetadata,
) (*podgroup.Metadata, error) {
	metadata, err := plugin.GetPodGroupMetadata(topOwner, pod, otherOwners...)
	if err != nil {
		if FailedPluginName(err) == "" {
			err = &PluginError{PluginName: plugin.Name(), Err: err}
		}
		return metadata, err
	}
	if metadata != nil && metadata.PluginName == "" {
		metadata.PluginName = plugin.Name()
	}
	return metadata, nil
}

// FailedPluginName returns the name of the plugin that returned err, or an empty string if err has no PluginError.
func FailedPluginName(err error) string {
	var pluginErr *PluginError
	if errors.As(err, &pluginErr) {
		return pluginErr.PluginName
	}
	return ""
}
