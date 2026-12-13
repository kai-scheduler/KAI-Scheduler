// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package gpusharing

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/exp/slices"
	v1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kai-scheduler/KAI-scheduler/pkg/apis/scheduling/v1alpha2"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common/gpusharingconfigmap"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins/state"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/resources"
)

const (
	CdiDeviceNameBase      = "k8s.device-plugin.nvidia.com/gpu=%s"
	cdiContainerAnnotation = "nvidia.cdi.k8s.io/container.%s"
	legacyVisibleDevices   = "RUNAI-VISIBLE-DEVICES"
)

type GPUSharing struct {
	kubeClient             client.Client
	gpuDevicePluginUsesCdi bool
	nriPluginEnabled       bool
}

func New(kubeClient client.Client, gpuDevicePluginUsesCdi bool, nriPluginEnabled bool) *GPUSharing {
	return &GPUSharing{
		kubeClient:             kubeClient,
		gpuDevicePluginUsesCdi: gpuDevicePluginUsesCdi,
		nriPluginEnabled:       nriPluginEnabled,
	}
}

func (p *GPUSharing) Name() string {
	return "gpusharing"
}

func (p *GPUSharing) PreBind(
	_ context.Context, pod *v1.Pod, node *v1.Node, bindRequest *v1alpha2.BindRequest, bindingState *state.BindingState,
) error {
	if !common.IsSharedGPUAllocation(bindRequest) {
		return nil
	}

	reservedGPUIds := slices.Clone(bindingState.FractionalBindingData.ReservedGPUIds)
	if p.gpuDevicePluginUsesCdi {
		for index, gpuIndex := range reservedGPUIds {
			reservedGPUIds[index] = fmt.Sprintf(CdiDeviceNameBase, gpuIndex)
		}
	}

	containerRef, err := resources.GetFractionContainerRef(pod)
	if err != nil {
		return fmt.Errorf("failed to get fraction container ref: %w", err)
	}

	err = addNvFractionsAnnotationIfMissing(pod, node, bindRequest, containerRef, bindingState)
	if err != nil {
		return fmt.Errorf("failed to add NvFractions annotation: %w", err)
	}

	data := bindingState.FractionalBindingData
	data.ContainerRef = containerRef
	if data.EnvVars == nil {
		data.EnvVars = map[string]string{}
	}
	data.EnvVars[common.GPUPortion] = bindRequest.Spec.ReceivedGPU.Portion
	data.EnvVars[common.NumOfGpusEnvVarBC] = bindRequest.Spec.ReceivedGPU.Portion

	visibleDevices := strings.Join(reservedGPUIds, ",")
	if p.nriPluginEnabled {
		if bindingState.BindingPodAnnotations == nil {
			bindingState.BindingPodAnnotations = map[string]string{}
		}
		bindingState.BindingPodAnnotations[fmt.Sprintf(cdiContainerAnnotation, containerRef.Container.Name)] = visibleDevices
	} else {
		if data.DirectEnvVars == nil {
			data.DirectEnvVars = map[string]string{}
		}
		data.EnvVars[constants.NvidiaVisibleDevices] = visibleDevices
		data.DirectEnvVars[constants.NvidiaVisibleDevices] = visibleDevices
		updateLegacyVisibleDevicesEnvVar(containerRef, data, visibleDevices)
	}
	return nil
}

func addNvFractionsAnnotationIfMissing(pod *v1.Pod, node *v1.Node, bindRequest *v1alpha2.BindRequest,
	containerRef *resources.PodContainerRef, bindingState *state.BindingState) error {
	if containerRef.Container.Name == "" {
		return nil
	}

	annotationKey := resources.CalcGpuFractionAnnotationForContainer(containerRef.Container.Name)
	if _, found := pod.Annotations[annotationKey]; found {
		return nil
	}

	if node == nil || bindRequest == nil || bindRequest.Spec.ReceivedGPU == nil {
		return fmt.Errorf("missing data for NvFractions annotation calculation")
	}

	gpuMemoryStr, foundGPUMemory := node.Labels[constants.NvidiaGpuMemory]
	if !foundGPUMemory {
		return fmt.Errorf("node does not include %s label - failed to add NvFractions annotation", constants.NvidiaGpuMemory)
	}

	totalGPUMemoryMiB, err := strconv.ParseFloat(gpuMemoryStr, 64)
	if err != nil || totalGPUMemoryMiB <= 0 {
		return fmt.Errorf("invalid %s label value %q - failed to add NvFractions annotation", constants.NvidiaGpuMemory, gpuMemoryStr)
	}

	gpuPortion, err := strconv.ParseFloat(bindRequest.Spec.ReceivedGPU.Portion, 64)
	if err != nil || gpuPortion <= 0 {
		return fmt.Errorf("invalid received gpu portion %q - failed to add NvFractions annotation", bindRequest.Spec.ReceivedGPU.Portion)
	}

	gpuMemory := uint64(totalGPUMemoryMiB * gpuPortion)
	if gpuMemory == 0 {
		return fmt.Errorf("calculated gpu memory request is zero")
	}

	if bindingState.BindingPodAnnotations == nil {
		bindingState.BindingPodAnnotations = map[string]string{}
	}
	bindingState.BindingPodAnnotations[annotationKey] = resources.GpuMemoryAnnotationToNvFractionsMemoryRequest(gpuMemory).String()
	return nil
}

func updateLegacyVisibleDevicesEnvVar(containerRef *resources.PodContainerRef, data *state.FractionalBindingData, visibleDevices string) {
	for _, envVar := range containerRef.Container.Env {
		if envVar.Name == constants.NvidiaVisibleDevices && envVar.ValueFrom != nil &&
			envVar.ValueFrom.ConfigMapKeyRef != nil && envVar.ValueFrom.ConfigMapKeyRef.Key == legacyVisibleDevices {
			data.EnvVars[legacyVisibleDevices] = visibleDevices
			break
		}
	}
}

func (p *GPUSharing) PostBind(
	context.Context, *v1.Pod, *v1.Node, *v1alpha2.BindRequest, *state.BindingState,
) {
}

func (p *GPUSharing) Rollback(
	ctx context.Context, pod *v1.Pod, _ *v1.Node, bindRequest *v1alpha2.BindRequest, _ *state.BindingState,
) error {
	logger := log.FromContext(ctx)

	if !common.IsSharedGPUAllocation(bindRequest) {
		return nil
	}

	var errs []error

	containerRef, err := resources.GetFractionContainerRef(pod)
	if err != nil {
		logger.V(1).Info("Rollback: could not get fraction container ref, nothing to rollback",
			"namespace", pod.Namespace, "name", pod.Name, "error", err)
		return nil
	}

	var configMapNames []string
	capabilitiesConfigMapName, err := gpusharingconfigmap.ExtractCapabilitiesConfigMapName(pod, containerRef)
	if err != nil {
		logger.V(1).Info("could not extract capabilities configmap name",
			"namespace", pod.Namespace, "name", pod.Name, "error", err)
	} else if capabilitiesConfigMapName != "" {
		configMapNames = append(configMapNames, capabilitiesConfigMapName)
	}

	directEnvVarsMapName, err := gpusharingconfigmap.ExtractDirectEnvVarsConfigMapName(pod, containerRef)
	if err != nil {
		logger.V(1).Info("could not extract direct env vars configmap name",
			"namespace", pod.Namespace, "name", pod.Name, "error", err)
	} else if directEnvVarsMapName != "" {
		configMapNames = append(configMapNames, directEnvVarsMapName)
	}

	for _, configMapName := range configMapNames {
		if err = p.deleteConfigMap(ctx, pod.Namespace, configMapName); err != nil {
			errs = append(errs, fmt.Errorf("failed to delete configmap %s/%s during rollback: %w",
				pod.Namespace, configMapName, err))
		}
		logger.V(1).Info("deleted configmap", "namespace", pod.Namespace, "name", pod.Name, "configmap", configMapName)
	}

	return errors.Join(errs...)
}

func (p *GPUSharing) deleteConfigMap(ctx context.Context, namespace, name string) error {
	cm := &v1.ConfigMap{}
	cm.Name = name
	cm.Namespace = namespace
	return client.IgnoreNotFound(p.kubeClient.Delete(ctx, cm))
}
