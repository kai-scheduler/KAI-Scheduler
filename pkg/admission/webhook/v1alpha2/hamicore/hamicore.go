// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package hamicore

import (
	"context"

	v1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common/gpusharingconfigmap"
	"github.com/kai-scheduler/api/utilities/resources"
)

type HamiCore struct{}

func New() *HamiCore {
	return &HamiCore{}
}

func (p *HamiCore) Name() string {
	return "hamicore"
}

func (p *HamiCore) Validate(context.Context, *v1.Pod, *v1.Pod) error {
	return nil
}

// Mutate injects optional ConfigMap references for the memory-limit env vars.
func (p *HamiCore) Mutate(pod *v1.Pod) error {
	if len(pod.Spec.Containers) == 0 {
		return nil
	}

	if !resources.RequestsGPUFraction(pod) {
		return nil
	}

	containerRef, err := resources.GetFractionContainerRef(pod)
	if err != nil {
		return err
	}

	capabilitiesConfigMapName, err := gpusharingconfigmap.ExtractCapabilitiesConfigMapName(pod, containerRef)
	if err != nil {
		return err
	}

	for _, name := range []string{
		common.CudaDeviceMemoryLimit,
		common.NvidiaGPUMemoryRequest,
		common.NvidiaGPUMemoryLimit,
		common.LDPreload,
	} {
		common.AddEnvVarToContainer(containerRef.Container, optionalConfigMapEnv(name, capabilitiesConfigMapName))
	}

	return nil
}

func optionalConfigMapEnv(name, configMapName string) v1.EnvVar {
	return v1.EnvVar{
		Name: name,
		ValueFrom: &v1.EnvVarSource{
			ConfigMapKeyRef: &v1.ConfigMapKeySelector{
				Key: name,
				LocalObjectReference: v1.LocalObjectReference{
					Name: configMapName,
				},
				Optional: ptr.To(true),
			},
		},
	}
}
