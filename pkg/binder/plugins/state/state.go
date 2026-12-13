// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package state

import "github.com/kai-scheduler/KAI-scheduler/pkg/common/resources"

type BindingState struct {
	FractionalBindingData *FractionalBindingData
	BindingPodAnnotations map[string]string // Annotations applied before binding the pod.
}

// FractionalBindingData is populated by PreBind plugins before the binder persists it.
type FractionalBindingData struct {
	ReservedGPUIds []string
	ContainerRef   *resources.PodContainerRef
	EnvVars        map[string]string
	DirectEnvVars  map[string]string
}
