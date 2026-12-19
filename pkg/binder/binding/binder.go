// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package binding

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/allocprobe"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/binding/resourcereservation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common/gpusharingconfigmap"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins/state"
	"github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/scheduling/v1alpha2"
)

var InvalidCrdWarning = errors.New("invalid binding request")

// Keep confirmation from extending a failed binding request indefinitely.
const bindingConfirmationTimeout = 5 * time.Second

type Binder struct {
	kubeClient                 client.Client
	apiReader                  client.Reader
	resourceReservationService resourcereservation.Interface
	plugins                    *plugins.BinderPlugins
}

func NewBinder(kubeClient client.Client, apiReader client.Reader, rrs resourcereservation.Interface, plugins *plugins.BinderPlugins) *Binder {
	return &Binder{
		kubeClient:                 kubeClient,
		apiReader:                  apiReader,
		resourceReservationService: rrs,
		plugins:                    plugins,
	}
}

func (b *Binder) Bind(ctx context.Context, pod *v1.Pod, node *v1.Node, bindRequest *v1alpha2.BindRequest) error {
	logger := log.FromContext(ctx)
	start := time.Now()
	f := allocprobe.Fields{"pod": pod.Name, "node": node.Name, "start": start.UnixMicro(), "stage": "sync"}
	defer func() { f["elapsed"] = allocprobe.Since(start); allocprobe.Emit("binding", f) }()
	err := b.resourceReservationService.SyncForNode(ctx, bindRequest.Spec.SelectedNode)
	if err != nil {
		return fmt.Errorf("failed to sync reservation for pod <%s/%s> on node <%s>: %w", pod.Namespace, pod.Name, bindRequest.Spec.SelectedNode, err)
	}

	f["sync"] = allocprobe.Since(start)
	f["stage"] = "pre"
	preStart := time.Now()
	bindingState := &state.BindingState{
		BindingPodAnnotations: map[string]string{
			constants.ReceivedResourceType: bindRequest.Spec.ReceivedResourceType,
		},
	}
	if common.IsSharedGPUAllocation(bindRequest) {
		reservedGPUIds, err := b.reserveGPUs(ctx, pod, bindRequest)
		if err != nil {
			return err
		}
		bindingState.FractionalBindingData = &state.FractionalBindingData{ReservedGPUIds: reservedGPUIds}
	}

	if len(bindRequest.Spec.PredictedNUMAZones) > 0 {
		placement, err := json.Marshal(bindRequest.Spec.PredictedNUMAZones)
		if err != nil {
			return err
		}
		bindingState.BindingPodAnnotations[constants.NumaPlacementPredicted] = string(placement)
	}
	if bindRequest.Spec.PredictedNUMAMemoryGroups != nil {
		groups, err := json.Marshal(bindRequest.Spec.PredictedNUMAMemoryGroups)
		if err != nil {
			return err
		}
		bindingState.BindingPodAnnotations[constants.NumaMemoryGroupsPredicted] = string(groups)
	}

	err = b.plugins.PreBind(ctx, pod, node, bindRequest, bindingState)
	if err != nil {
		return err
	}

	f["pre"] = allocprobe.Since(preStart)
	f["stage"] = "context"
	contextStart := time.Now()
	if err := b.applyBindingContext(ctx, pod, bindingState); err != nil {
		return err
	}

	f["context"] = allocprobe.Since(contextStart)
	f["stage"] = "api"
	apiStart := time.Now()
	logger.Info("Binding pod", "namespace", pod.Namespace, "name", pod.Name, "hostname", node.Name)
	binding := &v1.Binding{
		ObjectMeta: metav1.ObjectMeta{Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID},
		Target: v1.ObjectReference{
			Kind: "Node",
			Name: node.Name,
		},
	}
	err = b.kubeClient.SubResource("binding").Create(ctx, pod, binding)
	f["api"] = allocprobe.Since(apiStart)
	f["apiEnd"] = time.Now().UnixMicro()
	f["result"] = allocprobe.Result(err)
	if err != nil {
		// A lost response can follow a committed bind. Only an uncached read of the
		// same Pod on the requested node can confirm that this binding succeeded.
		if !b.isBindingConfirmed(ctx, pod, node.Name) {
			return fmt.Errorf("failed to bind pod <%s/%s> to node <%s>: %w", pod.Namespace, pod.Name, node.Name, err)
		}
		logger.Info("Pod binding confirmed after API request returned an error",
			"namespace", pod.Namespace, "name", pod.Name, "hostname", node.Name, "error", err)
	}

	b.plugins.PostBind(ctx, pod, node, bindRequest, bindingState)
	f["stage"] = "done"
	return nil
}

func (b *Binder) isBindingConfirmed(ctx context.Context, pod *v1.Pod, nodeName string) bool {
	if b.apiReader == nil || pod.UID == "" || nodeName == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, bindingConfirmationTimeout)
	defer cancel()
	boundPod := &v1.Pod{}
	if err := b.apiReader.Get(ctx, client.ObjectKeyFromObject(pod), boundPod); err != nil {
		return false
	}
	return boundPod.UID == pod.UID && boundPod.Spec.NodeName == nodeName
}

func (b *Binder) Rollback(ctx context.Context, pod *v1.Pod, node *v1.Node, bindRequest *v1alpha2.BindRequest) error {
	logger := log.FromContext(ctx)

	logger.Info("Rolling back for failed bind attempt...",
		"pod", pod.Name, "namespace", pod.Namespace, "node", node.Name)

	var rollbackErrs []error

	if err := b.plugins.Rollback(ctx, pod, node, bindRequest, nil); err != nil {
		rollbackErrs = append(rollbackErrs, fmt.Errorf("failed to rollback plugins for pod <%s/%s>: %w", pod.Namespace, pod.Name, err))
	}

	if common.IsSharedGPUAllocation(bindRequest) {
		if err := b.resourceReservationService.RemovePodGpuGroupsConnection(ctx, pod); err != nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("failed to remove GPU group label from pod <%s/%s> during rollback: %w", pod.Namespace, pod.Name, err))
		}

		if err := b.resourceReservationService.SyncForNode(ctx, bindRequest.Spec.SelectedNode); err != nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("failed to sync reservation pods for node <%s> during rollback: %w", bindRequest.Spec.SelectedNode, err))
		}
	}

	return errors.Join(rollbackErrs...)
}

func (b *Binder) reserveGPUs(ctx context.Context, pod *v1.Pod, bindRequest *v1alpha2.BindRequest) ([]string, error) {
	fractionalGpuGroups := bindRequest.Spec.SelectedFractionalGpuGroupsOrDefault()
	if len(fractionalGpuGroups) == 0 {
		// Old bindingRequest bad conversion. delete the binding request.
		return nil, fmt.Errorf("no selected GPU groups for fractional pod: %w", InvalidCrdWarning)
	}

	var gpuIndexes []string
	for _, fractionalGpuGroup := range fractionalGpuGroups {
		gpuIndex, err := b.resourceReservationService.ReserveGpuDevice(
			ctx, pod, bindRequest.Spec.SelectedNode, fractionalGpuGroup)
		if err != nil {
			// Cleanup will be handled by the rollback function

			return nil, fmt.Errorf(
				"failed to reserve GPUs for pod <%s/%s> in gpu group <%s>: %w",
				pod.Namespace, pod.Name, fractionalGpuGroup.ID, err)
		}
		gpuIndexes = append(gpuIndexes, gpuIndex)
	}
	return gpuIndexes, nil
}

func (b *Binder) applyBindingContext(ctx context.Context, pod *v1.Pod, bindingState *state.BindingState) error {
	if err := b.applyFractionalBindingData(ctx, pod, bindingState.FractionalBindingData); err != nil {
		return err
	}
	if err := b.patchPodBindingAnnotations(ctx, pod, bindingState); err != nil {
		return fmt.Errorf("failed to patch pod <%s/%s> with bind annotations: %w", pod.Namespace, pod.Name, err)
	}
	return nil
}

func (b *Binder) patchPodBindingAnnotations(ctx context.Context, pod *v1.Pod, bindingState *state.BindingState) error {
	patchBytes, err := json.Marshal(map[string]interface{}{
		"metadata": map[string]interface{}{
			"annotations": bindingState.BindingPodAnnotations,
		},
	})
	if err != nil {
		return err
	}

	return b.kubeClient.Patch(ctx, pod, client.RawPatch(types.MergePatchType, patchBytes))
}

func (b *Binder) applyFractionalBindingData(ctx context.Context, pod *v1.Pod, data *state.FractionalBindingData) error {
	if data == nil || data.ContainerRef == nil {
		return nil
	}

	capabilitiesName, err := gpusharingconfigmap.ExtractCapabilitiesConfigMapName(pod, data.ContainerRef)
	if err != nil {
		return err
	}
	directEnvName, err := gpusharingconfigmap.ExtractDirectEnvVarsConfigMapName(pod, data.ContainerRef)
	if err != nil {
		return err
	}

	capabilities := gpusharingconfigmap.NewFractionalConfigMap(pod, capabilitiesName, data.EnvVars)
	directEnv := gpusharingconfigmap.NewFractionalConfigMap(pod, directEnvName, data.DirectEnvVars)
	for _, configMap := range []*v1.ConfigMap{capabilities, directEnv} {
		if err := gpusharingconfigmap.ApplyJobConfigMap(ctx, b.kubeClient, b.apiReader, configMap); err != nil {
			return err
		}
	}
	return nil
}
