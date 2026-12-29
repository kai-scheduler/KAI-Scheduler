// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package resourcereservation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"time"

	"golang.org/x/exp/slices"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	corev1helpers "k8s.io/component-helpers/scheduling/corev1"
	"k8s.io/component-helpers/scheduling/corev1/nodeaffinity"
	"k8s.io/klog/v2"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	karpenterv1 "sigs.k8s.io/karpenter/pkg/apis/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/binding/resourcereservation/group_mutex"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/metrics"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/fips"
	"github.com/kai-scheduler/api/constants"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
	"github.com/kai-scheduler/api/utilities/resources"
)

type Interface interface {
	Sync(ctx context.Context) error
	SyncForNode(ctx context.Context, nodeName string) error
	SyncForGpuGroup(ctx context.Context, gpuGroup string) error
	ReserveGpuDevice(
		ctx context.Context, pod *v1.Pod, nodeName string,
		fractionalGpuGroup schedulingv1alpha2.FractionalGpuGroup,
	) (string, error)
	RemovePodGpuGroupsConnection(ctx context.Context, pod *v1.Pod) error
	IsReservationPod(pod *v1.Pod) bool
}

const (
	resourceReservation    = "resource-reservation"
	gpuIndexAnnotationName = "run.ai/reserve_for_gpu_index"
	numberOfGPUsToReserve  = 1
	unknownGpuIndicator    = "-1"
)

type service struct {
	fakeGPuNodes                        bool
	kubeClient                          client.WithWatch
	reservationPodImage                 string
	allocationTimeout                   time.Duration
	gpuGroupMutex                       *group_mutex.GroupMutex
	namespace                           string
	serviceAccountName                  string
	appLabelValue                       string
	scalingPodNamespace                 string
	runtimeClassName                    string
	podResources                        *v1.ResourceRequirements
	reservationPodSecurityContext       *v1.PodSecurityContext
	reservationContainerSecurityContext *v1.SecurityContext
	fipsOnly                            bool
}

func NewService(
	fakeGPuNodes bool,
	kubeClient client.WithWatch,
	reservationPodImage string,
	allocationTimeout time.Duration,
	namespace string,
	serviceAccountName string,
	appLabelValue string,
	scalingPodNamespace string,
	runtimeClassName string,
	podResources *v1.ResourceRequirements,
	reservationPodSecurityContext *v1.PodSecurityContext,
	reservationContainerSecurityContext *v1.SecurityContext,
	fipsOnly bool,
) *service {
	return &service{
		fakeGPuNodes:                        fakeGPuNodes,
		kubeClient:                          kubeClient,
		reservationPodImage:                 reservationPodImage,
		allocationTimeout:                   allocationTimeout,
		gpuGroupMutex:                       group_mutex.NewGroupMutex(),
		namespace:                           namespace,
		serviceAccountName:                  serviceAccountName,
		appLabelValue:                       appLabelValue,
		scalingPodNamespace:                 scalingPodNamespace,
		runtimeClassName:                    runtimeClassName,
		podResources:                        withoutGPUResource(podResources),
		reservationPodSecurityContext:       reservationPodSecurityContext,
		reservationContainerSecurityContext: reservationContainerSecurityContext,
		fipsOnly:                            fipsOnly,
	}
}

// withoutGPUResource returns a copy of the configured reservation-pod resources without the GPU resource,
// which the service sets itself. It runs once, at start-up, and leaves the caller's value unchanged.
func withoutGPUResource(podResources *v1.ResourceRequirements) *v1.ResourceRequirements {
	if podResources == nil {
		return nil
	}
	stripped := podResources.DeepCopy()
	delete(stripped.Limits, constants.NvidiaGpuResource)
	delete(stripped.Requests, constants.NvidiaGpuResource)
	return stripped
}

func (rsc *service) Sync(ctx context.Context) error {
	podsList := &v1.PodList{}
	err := rsc.kubeClient.List(ctx, podsList,
		client.HasLabels{constants.GPUGroup},
	)
	if err != nil {
		return err
	}

	return rsc.SyncForPodsList(ctx, podsList)
}

func (rsc *service) SyncForNode(ctx context.Context, nodeName string) error {
	podsList := &v1.PodList{}
	err := rsc.kubeClient.List(ctx, podsList,
		client.HasLabels{constants.GPUGroup},
		client.MatchingFields{PodNodeNameIndex: nodeName},
	)
	if err != nil {
		return err
	}

	return rsc.SyncForPodsList(ctx, podsList)
}

func (rsc *service) SyncForPodsList(ctx context.Context, podsList *v1.PodList) error {
	gpuGroupsMap := map[string]bool{}
	for _, pod := range podsList.Items {
		gpuGroups := resources.GetGpuGroups(&pod)
		for _, gpuGroup := range gpuGroups {
			gpuGroupsMap[gpuGroup] = true
		}
	}

	for gpuGroup := range gpuGroupsMap {
		err := rsc.SyncForGpuGroup(ctx, gpuGroup)
		if err != nil {
			return err
		}
	}

	return nil
}

func (rsc *service) SyncForGpuGroup(ctx context.Context, gpuGroup string) error {
	rsc.gpuGroupMutex.LockMutexForGroup(gpuGroup)
	defer rsc.gpuGroupMutex.ReleaseMutex(gpuGroup)

	return rsc.syncForGpuGroupWithLock(ctx, gpuGroup)
}

func (rsc *service) syncForGpuGroupWithLock(ctx context.Context, gpuGroup string) error {
	podsList := &v1.PodList{}
	if err := rsc.kubeClient.List(ctx, podsList, client.MatchingFields{PodGPUGroupIndex: gpuGroup}); err != nil {
		return err
	}

	pods := make([]*v1.Pod, len(podsList.Items))
	for i := range podsList.Items {
		pods[i] = &podsList.Items[i]
	}

	return rsc.syncForPods(ctx, pods, gpuGroup)
}

func (rsc *service) syncForPods(ctx context.Context, pods []*v1.Pod, gpuGroupToSync string) error {
	logger := log.FromContext(ctx)
	reservationPods := map[string]*v1.Pod{}
	fractionPods := map[string][]*v1.Pod{}

	for _, pod := range pods {
		if pod.Namespace == rsc.namespace {
			reservationPods[gpuGroupToSync] = pod
			continue
		}

		if slices.Contains(
			[]v1.PodPhase{v1.PodRunning, v1.PodPending},
			pod.Status.Phase,
		) {
			fractionPods[gpuGroupToSync] = append(fractionPods[gpuGroupToSync], pod)
		}
	}

	for gpuGroup, pods := range fractionPods {
		if _, found := reservationPods[gpuGroup]; !found {
			err := rsc.deleteNonReservedPods(ctx, gpuGroup, pods)
			if err != nil {
				return err
			}
		}
	}

	for gpuGroup, reservationPod := range reservationPods {
		if _, found := fractionPods[gpuGroup]; !found {
			hasActive, err := rsc.hasActiveBindRequestsForGpuGroup(ctx, gpuGroup)
			if err != nil {
				logger.Error(err, "Failed to check active BindRequests for gpu group",
					"gpuGroup", gpuGroup)
				return err
			}
			if hasActive {
				logger.Info("Skipping reservation pod deletion, active BindRequests exist",
					"gpuGroup", gpuGroup)
				continue
			}
			logger.Info("Did not find fraction pod for gpu group, deleting reservation pod",
				"gpuGroup", gpuGroup)
			err = rsc.deleteReservationPod(ctx, reservationPod)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// hasActiveBindRequestsForGpuGroup checks if BindRequests still protect the GPU group.
// A succeeded BindRequest also protects the reservation while its pod is still alive:
// the pod label can lag behind the BindRequest status in the controller cache.
func (rsc *service) hasActiveBindRequestsForGpuGroup(ctx context.Context, gpuGroup string) (bool, error) {
	bindRequestList := &schedulingv1alpha2.BindRequestList{}
	if err := rsc.kubeClient.List(ctx, bindRequestList, client.MatchingFields{BindRequestGPUGroupIndex: gpuGroup}); err != nil {
		return false, fmt.Errorf("failed to list BindRequests: %w", err)
	}

	for _, br := range bindRequestList.Items {
		if br.Status.Phase == schedulingv1alpha2.BindRequestPhaseFailed {
			var backoffLimit any
			if br.Spec.BackoffLimit != nil {
				backoffLimit = *br.Spec.BackoffLimit
			}
			logger := log.FromContext(ctx).WithValues(
				"namespace", br.Namespace, "name", br.Name, "gpuGroup", gpuGroup,
				"failedAttempts", br.Status.FailedAttempts, "backoffLimit", backoffLimit)
			// If the binding backoff limit is not spent, the binder will keep retrying.
			if br.Spec.BackoffLimit == nil || br.Status.FailedAttempts >= *br.Spec.BackoffLimit {
				logger.Info("Failed BindRequest has no retries remaining, checking other requests for GPU group")
				continue
			}
			logger.Info("Preserving GPU reservation for failed BindRequest with retries remaining")
			return true, nil
		}

		if br.Status.Phase == schedulingv1alpha2.BindRequestPhaseSucceeded {
			hasLivePod, err := rsc.hasLivePodForBindRequest(ctx, &br)
			if err != nil {
				return false, err
			}
			if hasLivePod {
				return true, nil
			}
			continue
		}

		return true, nil
	}
	return false, nil
}

func (rsc *service) hasLivePodForBindRequest(ctx context.Context, bindRequest *schedulingv1alpha2.BindRequest) (bool, error) {
	pod := &v1.Pod{}
	err := rsc.kubeClient.Get(ctx, client.ObjectKey{
		Namespace: bindRequest.Namespace,
		Name:      bindRequest.Spec.PodName,
	}, pod)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to get pod for BindRequest <%s/%s>: %w",
			bindRequest.Namespace, bindRequest.Name, err)
	}

	if slices.Contains([]v1.PodPhase{v1.PodSucceeded, v1.PodFailed}, pod.Status.Phase) {
		return false, nil
	}

	for _, gpuGroup := range bindRequest.Spec.SelectedFractionalGpuGroupIDs() {
		if slices.Contains(resources.GetGpuGroups(pod), gpuGroup) {
			return true, nil
		}
	}

	return true, nil
}
func (rsc *service) ReserveGpuDevice(
	ctx context.Context, pod *v1.Pod, nodeName string, fractionalGpuGroup schedulingv1alpha2.FractionalGpuGroup,
) (string, error) {
	logger := log.FromContext(ctx)
	fractionalGpuGroup = fractionalGpuGroup.WithDefaults()
	gpuGroup := fractionalGpuGroup.ID

	rsc.gpuGroupMutex.LockMutexForGroup(gpuGroup)
	defer rsc.gpuGroupMutex.ReleaseMutex(gpuGroup)

	gpuIndex, err := rsc.acquireGPUIndexByGroup(ctx, pod, nodeName, fractionalGpuGroup)
	if err != nil {
		return unknownGpuIndicator, err
	}

	err = rsc.updatePodGPUGroup(ctx, pod, nodeName, gpuGroup)
	if err != nil {
		logger.Error(err, "Failed to update GPU group annotation on pod",
			"namespace", pod.Namespace, "name", pod.Name, "node", nodeName)
		syncErr := rsc.syncForGpuGroupWithLock(ctx, gpuGroup)
		if syncErr != nil {
			logger.Error(err, "Failed to sync reservation for gpu group", "gpuGroup", gpuGroup)
		}
		return unknownGpuIndicator, err
	}

	return gpuIndex, nil
}

func (rsc *service) updatePodGPUGroup(
	ctx context.Context, pod *v1.Pod, nodeName string, gpuGroup string) error {
	logger := log.FromContext(ctx)
	logger.Info("Updating GPU group annotation for pod",
		"namespace", pod.Namespace, "name", pod.Name, "node", nodeName,
		"gpu-group", gpuGroup)
	originalPod := pod.DeepCopy()
	if pod.Labels == nil {
		pod.Labels = map[string]string{}
	}
	isMultiFraction, err := resources.IsMultiFraction(pod)
	if err != nil {
		return fmt.Errorf(
			"failed to determine if pod <%s/%s> is a multi fractional pod while setting gpu group label. %w",
			pod.Namespace, pod.Name, err)
	}
	if isMultiFraction {
		labelKey, labelValue := resources.GetMultiFractionGpuGroupLabel(gpuGroup)
		pod.Labels[labelKey] = labelValue
	} else {
		pod.Labels[constants.GPUGroup] = gpuGroup
	}

	err = rsc.kubeClient.Patch(ctx, pod, client.MergeFrom(originalPod))
	if err != nil {
		return fmt.Errorf("failed to patch pod <%s/%s> with GPU group label: %v", pod.Namespace, pod.Name, err)
	}

	return nil
}

func (rsc *service) RemovePodGpuGroupsConnection(ctx context.Context, pod *v1.Pod) error {
	var patch []map[string]string
	for labelKey := range pod.Labels {
		if labelKey == constants.GPUGroup || strings.HasPrefix(labelKey, constants.MultiGpuGroupLabelPrefix) {
			patch = append(patch, map[string]string{
				"op":   "remove",
				"path": fmt.Sprintf("/metadata/labels/%s", escapeJSONPointer(labelKey)),
			})
		}
	}

	patchBytes, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("failed to generate a patch for pod gpu-group removal. %w", err)
	}

	if err := rsc.kubeClient.Patch(ctx, pod, client.RawPatch(types.JSONPatchType, patchBytes)); err != nil {
		return err
	}
	return nil
}

// escapeJSONPointer escapes a string for use in a JSON Pointer path (RFC 6901).
// ~ must be escaped as ~0, and / must be escaped as ~1.
func escapeJSONPointer(s string) string {
	s = strings.ReplaceAll(s, "~", "~0")
	s = strings.ReplaceAll(s, "/", "~1")
	return s
}

func (rsc *service) acquireGPUIndexByGroup(
	ctx context.Context, sourcePod *v1.Pod, nodeName string,
	fractionalGpuGroup schedulingv1alpha2.FractionalGpuGroup,
) (string, error) {
	gpuIndex, err := rsc.findGPUIndexByGroup(fractionalGpuGroup.ID)
	if err != nil {
		return "", err
	}
	if gpuIndex != "" {
		return gpuIndex, err
	}
	return rsc.createGPUReservationPodAndGetIndex(ctx, sourcePod, nodeName, fractionalGpuGroup)
}

func (rsc *service) findGPUIndexByGroup(gpuGroup string) (
	gpuIndex string, err error,
) {
	pods := &v1.PodList{}
	err = rsc.kubeClient.List(context.Background(), pods,
		client.InNamespace(rsc.namespace),
		client.MatchingLabels{constants.GPUGroup: gpuGroup})
	if err != nil {
		return "", err
	}

	if len(pods.Items) == 0 {
		return "", nil
	}

	gpuIndex, found := pods.Items[0].Annotations[gpuIndexAnnotationName]
	if !found {
		return "", fmt.Errorf("failed to find annotation on reservation pod %s", pods.Items[0].Name)
	}

	return gpuIndex, nil
}

func (rsc *service) createGPUReservationPodAndGetIndex(
	ctx context.Context, sourcePod *v1.Pod, nodeName string,
	fractionalGpuGroup schedulingv1alpha2.FractionalGpuGroup,
) (
	gpuIndex string, err error) {
	logger := log.FromContext(ctx)
	pod, err := rsc.createGPUReservationPod(ctx, sourcePod, nodeName, fractionalGpuGroup)
	if err != nil {
		return unknownGpuIndicator, err
	}

	waitStart := time.Now()
	gpuIndex, waitResult := rsc.waitForGPUReservationPodAllocation(ctx, nodeName, pod.Name)
	metrics.ObserveReservationPodAllocation(waitResult, time.Since(waitStart))
	if gpuIndex == unknownGpuIndicator {
		deleteErr := rsc.deleteReservationPod(ctx, pod)
		if deleteErr != nil {
			logger.Error(deleteErr, "failed to delete reservation pod", "name", pod.Name)
		}
		return unknownGpuIndicator, fmt.Errorf(
			"failed waiting for GPU reservation pod to allocate: %v/%v", rsc.namespace, pod.Name)
	}

	return gpuIndex, err
}

func (rsc *service) deleteNonReservedPods(ctx context.Context, gpuGroup string, pods []*v1.Pod) error {
	logger := log.FromContext(ctx)
	for _, pod := range pods {
		if pod.Status.Phase != v1.PodRunning {
			continue
		}
		logger.Info("Warning: Found pod without reservation, deleting", "name", pod.Name,
			"namespace", pod.Namespace, "gpuGroup", gpuGroup)
		err := rsc.kubeClient.Delete(ctx, pod)
		if err != nil {
			logger.Error(err, "Failed to delete non-reserved pods", "name", pod.Name,
				"namespace", pod.Namespace)
			return err
		}
	}
	return nil
}

func (rsc *service) deleteReservationPod(ctx context.Context, pod *v1.Pod) error {
	logger := log.FromContext(ctx)
	logger.Info("Deleting reservation pod", "name", pod.Name)
	err := rsc.kubeClient.Delete(ctx,
		pod,
		client.GracePeriodSeconds(0),
	)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("failed to delete reservation pod: %w", err)
		}
		logger.Info("Reservation pod not found, skipping deletion", "name", pod.Name)
	}
	return nil
}

func (rsc *service) createGPUReservationPod(
	ctx context.Context, sourcePod *v1.Pod, nodeName string,
	fractionalGpuGroup schedulingv1alpha2.FractionalGpuGroup,
) (*v1.Pod, error) {
	logger := log.FromContext(ctx)
	if rsc.isScalingUpForNode(ctx, nodeName) {
		return nil, fmt.Errorf("cluster is scaling up, could not create reservation pod")
	}

	podName := reservationPodName(nodeName, fractionalGpuGroup.ID)

	// Build resource requirements starting with GPU resources
	resources := v1.ResourceRequirements{
		Limits: v1.ResourceList{
			constants.NvidiaGpuResource: *resource.NewQuantity(numberOfGPUsToReserve, resource.DecimalSI),
		},
		Requests: v1.ResourceList{
			constants.NvidiaGpuResource: *resource.NewQuantity(numberOfGPUsToReserve, resource.DecimalSI),
		},
	}

	// rsc.podResources carries no GPU resource (NewService removed it), so it cannot override the GPU count.
	if rsc.podResources != nil {
		maps.Copy(resources.Limits, rsc.podResources.Limits)
		maps.Copy(resources.Requests, rsc.podResources.Requests)
	}

	pod, err := rsc.createResourceReservationPod(sourcePod, nodeName, fractionalGpuGroup, podName, resources)
	if err != nil {
		// The reservation pod name is deterministic per (node, gpu-group). AlreadyExists
		// means another actor (a concurrent bind, a retry, or another binder replica)
		// already created the reservation pod for this gpu-group, so reuse it rather than
		// creating a duplicate on a different physical GPU.
		if apierrors.IsAlreadyExists(err) {
			logger.Info("GPU reservation pod already exists for gpu group, reusing",
				"nodeName", nodeName, "namespace", rsc.namespace, "name", podName, "gpuGroup", fractionalGpuGroup.ID)
			return pod, nil
		}
		logger.Error(err, "Failed to create GPU reservation pod on node",
			"nodeName", nodeName, "namespace", rsc.namespace, "name", podName)
		return nil, err
	}

	logger.Info(
		"Successfully created GPU resource reservation pod",
		"nodeName", nodeName, "namespace", rsc.namespace, "name", podName)
	return pod, nil
}

func (rsc *service) waitForGPUReservationPodAllocation(
	ctx context.Context, nodeName, gpuReservationPodName string,
) (gpuIndex string, result string) {
	logger := log.FromContext(ctx)
	pods := &v1.PodList{}
	watcher, err := rsc.kubeClient.Watch(
		ctx, pods,
		client.InNamespace(rsc.namespace),
		client.MatchingFields{"metadata.name": gpuReservationPodName},
	)
	if err != nil {
		logger.Error(err, "Failed to watch for GPU reservation pod")
		return unknownGpuIndicator, metrics.ReservationError
	}
	defer watcher.Stop()

	timeout := time.After(rsc.allocationTimeout)
	for {
		select {
		case <-ctx.Done():
			logger.Error(ctx.Err(),
				"Context done while waiting for GPU reservation pod to be allocated",
				"nodeName", nodeName, "name", gpuReservationPodName)
			return unknownGpuIndicator, metrics.ReservationError
		case <-timeout:
			logger.Error(fmt.Errorf("timeout"),
				"Reached timeout while waiting for GPU reservation pod to be allocated",
				"nodeName", nodeName, "name", gpuReservationPodName)
			return unknownGpuIndicator, metrics.ReservationTimeout
		case event, ok := <-watcher.ResultChan():
			if !ok {
				logger.Error(nil,
					"GPU reservation pod watch channel closed while waiting for allocation",
					"nodeName", nodeName, "name", gpuReservationPodName)
				return unknownGpuIndicator, metrics.ReservationError
			}

			if event.Type == watch.Error {
				logger.Error(fmt.Errorf("watch error"),
					"Error event received while waiting for GPU reservation pod allocation",
					"nodeName", nodeName, "name", gpuReservationPodName, "event", fmt.Sprintf("%v", event.Object))
				return unknownGpuIndicator, metrics.ReservationError
			}

			pod, ok := event.Object.(*v1.Pod)
			if pod.Annotations != nil && pod.Annotations[gpuIndexAnnotationName] != "" {
				return pod.Annotations[gpuIndexAnnotationName], metrics.ReservationAllocated
			}
		}
	}
}

func (rsc *service) createResourceReservationPod(
	sourcePod *v1.Pod, nodeName string, fractionalGpuGroup schedulingv1alpha2.FractionalGpuGroup,
	podName string, containerResources v1.ResourceRequirements,
) (*v1.Pod, error) {
	fractionalGpuGroup = fractionalGpuGroup.WithDefaults()
	var tolerations []v1.Toleration
	if sourcePod != nil && len(sourcePod.Spec.Tolerations) > 0 {
		tolerations = sourcePod.Spec.DeepCopy().Tolerations
	}

	podSpec := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: rsc.namespace,
			Labels: map[string]string{
				constants.AppLabelName: rsc.appLabelValue,
				constants.GPUGroup:     fractionalGpuGroup.ID,
			},
			Annotations: map[string]string{
				karpenterv1.DoNotDisruptAnnotationKey:                                          "true",
				resources.CalcGpuComputeSharingModeAnnotationForContainer(resourceReservation): string(fractionalGpuGroup.ComputeSharingMode),
			},
		},
		Spec: v1.PodSpec{
			NodeName:    nodeName,
			Tolerations: tolerations,
			RuntimeClassName: func() *string {
				if len(rsc.runtimeClassName) == 0 {
					return nil
				}
				return &rsc.runtimeClassName
			}(),
			SecurityContext:    rsc.reservationPodSecurityContext,
			ServiceAccountName: rsc.serviceAccountName,
			Containers: []v1.Container{
				{
					Name:            resourceReservation,
					Image:           rsc.reservationPodImage,
					ImagePullPolicy: v1.PullIfNotPresent,
					Resources:       containerResources,
					SecurityContext: rsc.reservationContainerSecurityContext,
					Env: append([]v1.EnvVar{
						{
							Name: "POD_NAME",
							ValueFrom: &v1.EnvVarSource{
								FieldRef: &v1.ObjectFieldSelector{
									FieldPath: "metadata.name",
								},
							},
						},
						{
							Name: "POD_NAMESPACE",
							ValueFrom: &v1.EnvVarSource{
								FieldRef: &v1.ObjectFieldSelector{
									FieldPath: "metadata.namespace",
								},
							},
						},
					}, fips.OnlyEnv(rsc.fipsOnly)...),
				},
			},
		},
		Status: v1.PodStatus{
			Conditions: []v1.PodCondition{
				{
					Type:   v1.PodScheduled,
					Status: v1.ConditionTrue,
				},
			},
		},
	}

	if rsc.fakeGPuNodes {
		podSpec.Spec.Containers[0].Image = "ubuntu"
		podSpec.Spec.Containers[0].Args = []string{"sleep", "infinity"}
	}

	return podSpec, rsc.kubeClient.Create(context.Background(), podSpec)
}

// isScalingUpForNode reports whether an unscheduled scaling pod may still be placed on the node. A scaling pod that
// cannot run there, or that is being deleted, must not block GPU reservations on it.
func (rsc *service) isScalingUpForNode(ctx context.Context, nodeName string) bool {
	logger := log.FromContext(ctx)
	pods := &v1.PodList{}
	err := rsc.kubeClient.List(ctx, pods,
		client.InNamespace(rsc.scalingPodNamespace),
	)
	if err != nil {
		logger.Error(err, "Could not list scaling pods")
		return false
	}

	var node *v1.Node
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.DeletionTimestamp != nil || !isUnscheduled(pod) {
			continue
		}
		if node == nil {
			node = &v1.Node{}
			if err := rsc.kubeClient.Get(ctx, client.ObjectKey{Name: nodeName}, node); err != nil {
				logger.Error(err, "Could not get node to check scaling pods", "node", nodeName)
				return true
			}
		}
		if canRunOnNode(pod, node) {
			logger.Info("Unscheduled scaling pod may use the node", "name", pod.Name, "node", nodeName)
			return true
		}
	}
	return false
}

func isUnscheduled(pod *v1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == v1.PodScheduled {
			return condition.Status != v1.ConditionTrue
		}
	}
	return false
}

// canRunOnNode checks only properties that do not change when other pods finish. Free resources are ignored on purpose.
func canRunOnNode(pod *v1.Pod, node *v1.Node) bool {
	for _, container := range pod.Spec.Containers {
		for name, request := range container.Resources.Requests {
			if allocatable, found := node.Status.Allocatable[name]; found && request.Cmp(allocatable) > 0 {
				return false
			}
		}
	}
	matches, err := nodeaffinity.GetRequiredNodeAffinity(pod).Match(node)
	if err != nil {
		return true
	}
	_, untolerated := corev1helpers.FindMatchingUntoleratedTaint(klog.Background(), node.Spec.Taints, pod.Spec.Tolerations,
		func(taint *v1.Taint) bool { return taint.Effect != v1.TaintEffectPreferNoSchedule }, false)
	return matches && !untolerated
}

// IsReservationPod reports whether the pod is a GPU reservation pod: it lives in
// the reservation namespace and carries a GPU group label.
func (rsc *service) IsReservationPod(pod *v1.Pod) bool {
	_, hasGpuGroup := pod.Labels[constants.GPUGroup]
	return hasGpuGroup && pod.Namespace == rsc.namespace
}

func IsGPUReservationPod(pod *v1.Pod) bool {
	return strings.HasPrefix(pod.Name, constants.GPUReservationPodPrefix)
}

// reservationPodName derives a deterministic reservation pod name from the node and
// gpu-group, so concurrent or retried creates for the same gpu-group collide on a
// single API-server object (AlreadyExists) instead of producing duplicate reservation
// pods on different physical GPUs.
func reservationPodName(nodeName, gpuGroup string) string {
	hash := sha256.Sum256([]byte(nodeName + "/" + gpuGroup))
	return fmt.Sprintf("%s-%s", constants.GPUReservationPodPrefix, hex.EncodeToString(hash[:8]))
}
