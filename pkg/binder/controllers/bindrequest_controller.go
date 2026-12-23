// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package controllers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"runtime/debug"
	"time"

	v1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"k8s.io/client-go/util/workqueue"
	podutil "k8s.io/kubernetes/pkg/api/v1/pod"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/binding"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/binding/resourcereservation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/metrics"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings"

	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

const (
	podBoundCondition = "PodBound"
)

// BindRequestReconciler reconciles a BindRequest object
type BindRequestReconciler struct {
	Client              client.Client
	Scheme              *runtime.Scheme
	binder              binding.Interface
	resourceReservation resourcereservation.Interface
	eventRecorder       record.EventRecorder
	params              *ReconcilerParams
}

func NewBindRequestReconciler(
	client client.Client,
	scheme *runtime.Scheme,
	eventRecorder record.EventRecorder,
	params *ReconcilerParams,
	binder binding.Interface,
	resourceReservation resourcereservation.Interface,
) *BindRequestReconciler {
	return &BindRequestReconciler{
		Client:              client,
		Scheme:              scheme,
		binder:              binder,
		resourceReservation: resourceReservation,
		eventRecorder:       eventRecorder,
		params:              params,
	}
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

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
//
// For more details, check Reconcile and its Result here:
// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.14.4/pkg/reconcile
func (r *BindRequestReconciler) Reconcile(ctx context.Context, req ctrl.Request) (result ctrl.Result, err error) {
	logger := log.FromContext(ctx)
	logger.Info("Reconciling BindRequest", "name", req.NamespacedName)

	var bindRequest = &schedulingv1alpha2.BindRequest{}

	// Fetch the BindRequest instance
	if err = r.Client.Get(ctx, req.NamespacedName, bindRequest); err != nil {
		if kerrors.IsNotFound(err) {
			logger.Info("BindRequest not found, probably deleted", "name", req.NamespacedName)
		}
		return result, client.IgnoreNotFound(err)
	}

	return r.attempt(ctx, bindRequest, nil, "")
}

// Process executes one generation under the per-Pod queue lock. Changes to
// this copy are published by Server only if its generation is still current.
func (r *BindRequestReconciler) Process(reader client.Reader, scheduler string) func(context.Context, *schedulingv1alpha2.BindRequest) time.Duration {
	return func(ctx context.Context, br *schedulingv1alpha2.BindRequest) time.Duration {
		result, _ := r.attempt(ctx, br, reader, scheduler)
		return result.RequeueAfter
	}
}

func (r *BindRequestReconciler) attempt(ctx context.Context, bindRequest *schedulingv1alpha2.BindRequest, reader client.Reader, scheduler string) (result ctrl.Result, err error) {
	logger := log.FromContext(ctx)
	var pod *v1.Pod
	remote := reader != nil
	if !remote {
		reader = r.Client
	}
	if !isActionableBindRequest(bindRequest) {
		return result, nil
	}

	outcomeReason := metrics.ReasonBound
	defer func() {
		var finalError error
		if r := recover(); r != nil {
			finalError = fmt.Errorf("Internal Error: %v\n%s", r, string(debug.Stack()))
			err = fmt.Errorf("Internal Error: %v", r)
			outcomeReason = metrics.ReasonPanic
		}

		recordBindRequestOutcome(bindRequest, err, outcomeReason)
		if remote {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, binding.ErrUnconfirmed) || finalError != nil {
				result.RequeueAfter = time.Second
				return
			}
			result = recordStatus(bindRequest, result, err)
			if !isActionableBindRequest(bindRequest) {
				result.RequeueAfter = 0
			}
		} else {
			result, err = r.UpdateStatus(ctx, bindRequest, result, err)
		}
		if pod != nil {
			r.updatePodCondition(ctx, bindRequest, pod)
		}

		if finalError != nil {
			err = finalError
		}
	}()

	pod = &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      bindRequest.Spec.PodName,
			Namespace: bindRequest.Namespace,
		},
	}
	if err = reader.Get(ctx, client.ObjectKeyFromObject(pod), pod); err != nil {
		if remote {
			pod = nil
			if !kerrors.IsNotFound(err) {
				err = errors.Join(binding.ErrUnconfirmed, err)
			}
		}
		outcomeReason = metrics.ReasonPodLookupFailed
		return result, err
	}
	if remote && (pod.UID != bindings.PodUID(bindRequest) || pod.Spec.SchedulerName != scheduler || pod.DeletionTimestamp != nil || pod.Status.Phase == v1.PodFailed || pod.Status.Phase == v1.PodSucceeded) {
		pod = nil
		outcomeReason = metrics.ReasonPodLookupFailed
		return result, fmt.Errorf("binding no longer applies to pod %s/%s", bindRequest.Namespace, bindRequest.Spec.PodName)
	}
	if remote && pod.Spec.NodeName != "" && pod.Spec.NodeName != bindRequest.Spec.SelectedNode {
		outcomeReason = metrics.ReasonBindFailed
		// A previous generation won the race with replacement. The Pod is
		// authoritative. Do not run rollback against its live allocations.
		actual := pod.Spec.NodeName
		pod = nil
		return result, fmt.Errorf("pod already bound to %s", actual)
	}
	if pod.Spec.NodeName != "" {
		logger.Info("Pod is already bound to node", "name", pod.Name, "namespace", pod.Namespace,
			"node", pod.Spec.NodeName)
		outcomeReason = metrics.ReasonAlreadyBound
		return result, nil
	}

	node := &v1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: bindRequest.Spec.SelectedNode,
		},
	}
	if err = reader.Get(ctx, client.ObjectKeyFromObject(node), node); err != nil {
		outcomeReason = metrics.ReasonNodeLookupFailed
		return result, err
	}

	logger.Info("Binding pod to node", "pod", pod.Name, "namespace", pod.Namespace,
		"node", node.Name)
	err = r.binder.Bind(ctx, pod, node, bindRequest)

	if remote && errors.Is(err, binding.ErrUnconfirmed) {
		outcomeReason = metrics.ReasonBindFailed
		return result, err
	}
	if !remote && errors.Is(err, binding.InvalidCrdWarning) {
		logger.Info("This binding request seems to be created by failed conversion from the previous version."+
			" Delete it and a new, valid one will be created.", "pod", pod.Name,
			"namespace", pod.Namespace)
		outcomeReason = metrics.ReasonInvalidCrd
		err = r.Client.Delete(ctx, bindRequest)
	} else if err != nil {
		outcomeReason = metrics.ReasonBindFailed
	}
	if err != nil {
		logger.Error(err, "Failed to bind pod to node", "pod", pod.Name, "namespace", pod.Namespace,
			"node", node.Name)

		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if rollbackErr := r.binder.Rollback(cleanupCtx, pod, node, bindRequest); rollbackErr != nil {
			if remote {
				err = errors.Join(binding.ErrUnconfirmed, err, rollbackErr)
			}
			logger.Error(rollbackErr, "Failed to rollback after bind failure", "pod", pod.Name,
				"namespace", pod.Namespace)
		}
	}
	return result, err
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

// SetupWithManager sets up the controller with the Manager.
func (r *BindRequestReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("bindrequest").
		Watches(&schedulingv1alpha2.BindRequest{}, r.eventHandlers()).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: r.params.MaxConcurrentReconciles,
			RateLimiter: workqueue.NewTypedItemExponentialFailureRateLimiter[ctrl.Request](
				time.Duration(r.params.RateLimiterBaseDelaySeconds)*time.Second,
				time.Duration(r.params.RateLimiterMaxDelaySeconds)*time.Second,
			),
			SkipNameValidation: &[]bool{true}[0],
		}).
		Complete(r)
}

func (r *BindRequestReconciler) eventHandlers() handler.Funcs {
	return handler.Funcs{
		CreateFunc: func(ctx context.Context, event event.CreateEvent, wq workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			bindRequest, ok := event.Object.(*schedulingv1alpha2.BindRequest)
			if !ok {
				return
			}

			if !isActionableBindRequest(bindRequest) {
				return
			}
			h := handler.EnqueueRequestForObject{}
			h.Create(ctx, event, wq)
		},
		UpdateFunc: func(ctx context.Context, event event.UpdateEvent, wq workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			if !shouldEnqueueBindRequestUpdate(event.ObjectOld, event.ObjectNew) {
				return
			}
			h := handler.EnqueueRequestForObject{}
			h.Update(ctx, event, wq)
		},
		DeleteFunc: r.deleteHandler,
		GenericFunc: func(ctx context.Context, event event.GenericEvent, wq workqueue.TypedRateLimitingInterface[reconcile.Request]) {
		},
	}
}

func (r *BindRequestReconciler) deleteHandler(ctx context.Context, event event.TypedDeleteEvent[client.Object],
	_ workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	logger := log.FromContext(ctx)
	bindRequest, ok := event.Object.(*schedulingv1alpha2.BindRequest)
	if !ok {
		return
	}

	if common.IsSharedGPUAllocation(bindRequest) {
		for _, gpuGroup := range bindRequest.Spec.SelectedFractionalGpuGroupIDs() {
			err := r.resourceReservation.SyncForGpuGroup(ctx, gpuGroup)
			if err != nil {
				logger.Error(err, "Failed to sync reservation for GPU Group",
					"gpuGroup", gpuGroup)
			}
		}
	}
}

func (r *BindRequestReconciler) UpdateStatus(
	ctx context.Context, bindRequest *schedulingv1alpha2.BindRequest, result ctrl.Result, err error,
) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	originalBindRequest := &schedulingv1alpha2.BindRequest{}
	bindRequest.DeepCopyInto(originalBindRequest)

	result = recordStatus(bindRequest, result, err)
	if reflect.DeepEqual(originalBindRequest.Status, bindRequest.Status) {
		return result, nil
	}

	// The patch is addressed by name, and the scheduler may replace a BindRequest under the
	// same name while a reconcile is in flight. The precondition keeps this outcome from
	// landing on an object it does not describe.
	patchErr := r.Client.Status().Patch(ctx, bindRequest,
		client.MergeFromWithOptions(originalBindRequest, client.MergeFromWithOptimisticLock{}))
	if patchErr != nil {
		if kerrors.IsConflict(patchErr) || kerrors.IsNotFound(patchErr) {
			logger.Info("BindRequest was replaced or removed during reconcile, discarding outcome.",
				"Namespace", bindRequest.Namespace, "Name", bindRequest.Name,
				"phase", bindRequest.Status.Phase)
			if bindRequest.Status.Phase == schedulingv1alpha2.BindRequestPhaseSucceeded {
				logger.Error(patchErr,
					"The binder made a successful binding based on the older bindingRequest.",
					"If this point has been reached, a bug has occurred ",
					"(a bindingRequest was replaced by a newer one while the binder was binding the pod).")
			}
			return result, nil
		}
		logger.Error(patchErr, "Failed to patch status for BindRequest",
			"Namespace", bindRequest.Namespace, "Name", bindRequest.Name)
		return ctrl.Result{}, patchErr
	}

	if err != nil && result.RequeueAfter == 0 {
		return result, reconcile.TerminalError(err)
	}
	return result, err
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
		err = r.Client.Status().Patch(ctx, pod, client.RawPatch(types.StrategicMergePatchType, patchData))
		if err != nil {
			logger.Error(err, "Failed to patch pod status", "pod", pod.Name,
				"namespace", pod.Namespace)
		}
	}
}

func shouldEnqueueBindRequestUpdate(oldObject, newObject client.Object) bool {
	newBindRequest, ok := newObject.(*schedulingv1alpha2.BindRequest)
	if !ok || !isActionableBindRequest(newBindRequest) {
		return false
	}

	if newObject.GetUID() != oldObject.GetUID() {
		return true
	}

	oldBindRequest, ok := oldObject.(*schedulingv1alpha2.BindRequest)
	if !ok {
		return true
	}

	return oldBindRequest.Generation != newBindRequest.Generation
}

func isActionableBindRequest(bindRequest *schedulingv1alpha2.BindRequest) bool {
	if bindRequest == nil || bindRequest.DeletionTimestamp != nil {
		return false
	}

	switch bindRequest.Status.Phase {
	case schedulingv1alpha2.BindRequestPhaseSucceeded:
		return false
	case schedulingv1alpha2.BindRequestPhaseFailed:
		return bindRequest.Spec.BackoffLimit != nil &&
			bindRequest.Status.FailedAttempts < *bindRequest.Spec.BackoffLimit
	default:
		return true
	}
}

func recordStatus(bindRequest *schedulingv1alpha2.BindRequest, result ctrl.Result, err error) ctrl.Result {
	if err != nil {
		if bindRequest.Spec.BackoffLimit != nil && *bindRequest.Spec.BackoffLimit > bindRequest.Status.FailedAttempts {
			result.RequeueAfter = (1 << bindRequest.Status.FailedAttempts) * time.Second
			bindRequest.Status.FailedAttempts++
			metrics.IncBindRetries()
		}
		bindRequest.Status.Phase = schedulingv1alpha2.BindRequestPhaseFailed
		bindRequest.Status.Reason = err.Error()
	} else {
		bindRequest.Status.Phase = schedulingv1alpha2.BindRequestPhaseSucceeded
	}

	return result
}
