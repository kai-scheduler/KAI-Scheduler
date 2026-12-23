// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package controllers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"time"

	v1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	podutil "k8s.io/kubernetes/pkg/api/v1/pod"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/binding"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/metrics"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings"

	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

const (
	podBoundCondition = "PodBound"
)

// BindRequestReconciler executes the binder's per-Pod work. The gRPC server
// owns admission, status replication, replacement and scheduling retries.
type BindRequestReconciler struct {
	client        client.Client
	binder        binding.Interface
	eventRecorder record.EventRecorder
}

func NewBindRequestReconciler(c client.Client, recorder record.EventRecorder, binder binding.Interface) *BindRequestReconciler {
	return &BindRequestReconciler{client: c, eventRecorder: recorder, binder: binder}
}

// +kubebuilder:rbac:groups=core,resources=events,verbs=create;patch;update
// +kubebuilder:rbac:groups=core,resources=nodes,verbs=get;list;watch
// +kubebuilder:rbac:groups=core,resources=persistentvolumes,verbs=get;list;watch
// +kubebuilder:rbac:groups=core,resources=persistentvolumeclaims,verbs=get;list;watch;patch;update
// +kubebuilder:rbac:groups=core,resources=pods/binding,verbs=create;patch;update
// +kubebuilder:rbac:groups=core,resources=pods/finalizers,verbs=create;patch;update
// +kubebuilder:rbac:groups=core,resources=pods/status,verbs=get;list;watch;create;patch;update
// +kubebuilder:rbac:groups=resource.k8s.io,resources=deviceclasses;resourceslices,verbs=get;list;watch
// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaims,verbs=get;list;watch;patch;update;create;delete
// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaims/status,verbs=get;list;watch;patch;update
// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaims/binding,verbs=update;patch
// +kubebuilder:rbac:groups=storage.k8s.io,resources=storageclasses;csinodes;csidrivers;csistoragecapacities,verbs=get;list;watch

// Process executes one generation under the per-Pod queue lock. Changes to
// this copy are published by Server only if its generation is still current.
func (r *BindRequestReconciler) Process(reader client.Reader, scheduler string) func(context.Context, *schedulingv1alpha2.BindRequest) time.Duration {
	return func(ctx context.Context, br *schedulingv1alpha2.BindRequest) time.Duration {
		delay, _ := r.attempt(ctx, br, reader, scheduler)
		if !bindings.Actionable(br) {
			return 0
		}
		return delay
	}
}

func (r *BindRequestReconciler) attempt(ctx context.Context, bindRequest *schedulingv1alpha2.BindRequest, reader client.Reader, scheduler string) (delay time.Duration, err error) {
	logger := log.FromContext(ctx)
	var pod *v1.Pod
	if !bindings.Actionable(bindRequest) {
		return delay, nil
	}

	outcomeReason := metrics.ReasonBound
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("panic during binding: %v", recovered)
			logger.Error(err, "Retrying binding after panic", "stack", string(debug.Stack()))
			outcomeReason = metrics.ReasonPanic
		}
		recordBindRequestOutcome(bindRequest, err, outcomeReason)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, binding.ErrUnconfirmed) || outcomeReason == metrics.ReasonPanic {
			delay = time.Second
			return
		}
		delay = recordStatus(bindRequest, err)
		if pod != nil {
			r.updatePodCondition(ctx, bindRequest, pod)
		}
	}()

	pod = &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      bindRequest.Spec.PodName,
			Namespace: bindRequest.Namespace,
		},
	}
	if err = reader.Get(ctx, client.ObjectKeyFromObject(pod), pod); err != nil {
		pod = nil
		if !kerrors.IsNotFound(err) {
			err = errors.Join(binding.ErrUnconfirmed, err)
		}
		outcomeReason = metrics.ReasonPodLookupFailed
		return delay, err
	}
	if pod.UID != bindings.PodUID(bindRequest) || pod.Spec.SchedulerName != scheduler || pod.DeletionTimestamp != nil || pod.Status.Phase == v1.PodFailed || pod.Status.Phase == v1.PodSucceeded {
		pod = nil
		outcomeReason = metrics.ReasonPodLookupFailed
		return delay, fmt.Errorf("binding no longer applies to pod %s/%s", bindRequest.Namespace, bindRequest.Spec.PodName)
	}
	if pod.Spec.NodeName != "" {
		logger.Info("Pod is already bound to node", "name", pod.Name, "namespace", pod.Namespace, "node", pod.Spec.NodeName)
		outcomeReason = metrics.ReasonAlreadyBound
		if pod.Spec.NodeName != bindRequest.Spec.SelectedNode {
			// A previous generation committed. The Pod wins. Do not publish a
			// Bound event for the replacement node or roll back live resources.
			pod = nil
		}
		return delay, nil
	}

	node := &v1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: bindRequest.Spec.SelectedNode,
		},
	}
	if err = reader.Get(ctx, client.ObjectKeyFromObject(node), node); err != nil {
		outcomeReason = metrics.ReasonNodeLookupFailed
		return delay, err
	}

	logger.Info("Binding pod to node", "pod", pod.Name, "namespace", pod.Namespace,
		"node", node.Name)
	err = r.binder.Bind(ctx, pod, node, bindRequest)

	if errors.Is(err, binding.ErrUnconfirmed) {
		outcomeReason = metrics.ReasonBindFailed
		return delay, err
	}
	if errors.Is(err, binding.InvalidCrdWarning) {
		outcomeReason = metrics.ReasonInvalidCrd
		return delay, err
	}
	if err != nil {
		outcomeReason = metrics.ReasonBindFailed
		logger.Error(err, "Failed to bind pod to node", "pod", pod.Name, "namespace", pod.Namespace,
			"node", node.Name)

		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if rollbackErr := r.binder.Rollback(cleanupCtx, pod, node, bindRequest); rollbackErr != nil {
			err = errors.Join(binding.ErrUnconfirmed, err, rollbackErr)
			logger.Error(rollbackErr, "Failed to rollback after bind failure", "pod", pod.Name,
				"namespace", pod.Namespace)
		}
	}
	return delay, err
}

// recordBindRequestOutcome records the outcome of one reconcile attempt of an actionable BindRequest.
func recordBindRequestOutcome(bindRequest *schedulingv1alpha2.BindRequest, bindErr error, reason string) {
	succeeded := bindErr == nil && (reason == metrics.ReasonBound || reason == metrics.ReasonAlreadyBound)
	if !succeeded {
		if reason == metrics.ReasonBound {
			reason = metrics.ReasonBindFailed
		}
		metrics.RecordBindRequest(metrics.ResultFailed, reason)
		return
	}

	metrics.RecordBindRequest(metrics.ResultSucceeded, reason)
	if reason == metrics.ReasonBound && !bindRequest.CreationTimestamp.IsZero() {
		metrics.ObserveBindRequestToBound(time.Since(bindRequest.CreationTimestamp.Time))
	}
}

func (r *BindRequestReconciler) updatePodCondition(
	ctx context.Context, bindRequest *schedulingv1alpha2.BindRequest, pod *v1.Pod,
) {
	logger := log.FromContext(ctx)

	var message string
	var condition *v1.PodCondition
	var eventType string
	var reason string

	if bindRequest.Status.Phase == schedulingv1alpha2.BindRequestPhaseSucceeded {
		message = fmt.Sprintf("Pod bound successfully to node %s", bindRequest.Spec.SelectedNode)
		condition = &v1.PodCondition{
			Type:    podBoundCondition,
			Status:  v1.ConditionTrue,
			Reason:  "Bound",
			Message: message,
		}
		eventType = v1.EventTypeNormal
		reason = "Bound"
	} else {
		message = fmt.Sprintf(
			"Failed to bind pod %s/%s to node %s: %s", pod.Namespace, pod.Name,
			bindRequest.Spec.SelectedNode, bindRequest.Status.Reason,
		)
		condition = &v1.PodCondition{
			Type:    podBoundCondition,
			Status:  v1.ConditionFalse,
			Reason:  "BindingError",
			Message: message,
		}
		eventType = v1.EventTypeWarning
		reason = "BindingError"
	}

	r.eventRecorder.Eventf(pod, eventType, reason, message)

	if podutil.UpdatePodCondition(&pod.Status, condition) {
		statusPatchBaseObject := v1.PodStatus{}
		statusPatchBaseObject.Conditions = []v1.PodCondition{*condition}
		podStatusPatchBytes, err := json.Marshal(statusPatchBaseObject)
		if err != nil {
			logger.Error(err, "Failed to marshal pod status patch", "pod", pod.Name,
				"namespace", pod.Namespace)
			return
		}

		patchData := []byte(fmt.Sprintf(`{"metadata":{"uid":%q},"status":%s}`, pod.UID, string(podStatusPatchBytes)))
		err = r.client.Status().Patch(ctx, pod, client.RawPatch(types.StrategicMergePatchType, patchData))
		if err != nil {
			logger.Error(err, "Failed to patch pod status", "pod", pod.Name,
				"namespace", pod.Namespace)
		}
	}
}

func recordStatus(bindRequest *schedulingv1alpha2.BindRequest, err error) time.Duration {
	var delay time.Duration
	if err != nil {
		if bindRequest.Spec.BackoffLimit != nil && *bindRequest.Spec.BackoffLimit > bindRequest.Status.FailedAttempts {
			delay = (1 << bindRequest.Status.FailedAttempts) * time.Second
			bindRequest.Status.FailedAttempts++
			metrics.IncBindRetries()
		}
		bindRequest.Status.Phase = schedulingv1alpha2.BindRequestPhaseFailed
		bindRequest.Status.Reason = err.Error()
	} else {
		bindRequest.Status.Phase = schedulingv1alpha2.BindRequestPhaseSucceeded
	}

	return delay
}
