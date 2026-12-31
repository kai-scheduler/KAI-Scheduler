// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Package kueue is a placement advisor frontend that serves a Kueue admission check: it sets the check
// Ready when KAI would schedule the workload in this cluster now.
package kueue

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/kai-scheduler/KAI-scheduler/pkg/placementadvisor/core"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

const (
	group                = "kueue.x-k8s.io"
	maxCheckMessageBytes = 1024
	activeCondition      = "Active"
)

type Options struct {
	// ControllerName is the AdmissionCheck spec.controllerName this frontend serves.
	ControllerName string
	APIVersion     string
	// Period is how long a pending workload waits before it is evaluated again.
	Period time.Duration
	// AllowEvictions admits workloads that fit only by evicting or moving other pods.
	AllowEvictions bool
	// PreemptionDelay is set on every rendered PodGroup: within it, the workload may not evict.
	PreemptionDelay  *metav1.Duration
	SchedulerName    string
	QueueLabelKey    string
	NodePoolLabelKey string
}

type Frontend struct {
	options Options
}

var _ core.Frontend = &Frontend{}

func New(options Options) *Frontend {
	return &Frontend{options: options}
}

func (f *Frontend) Name() string {
	return "kueue"
}

func (f *Frontend) Setup(mgr ctrl.Manager, evaluator core.Evaluator) error {
	kinds := newKinds(f.options.APIVersion)
	workloads := &workloadReconciler{
		client: mgr.GetClient(), evaluator: evaluator, options: f.options, kinds: kinds, now: time.Now,
	}
	toPass := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{passKey}
	})
	if err := ctrl.NewControllerManagedBy(mgr).
		Named("kueue-workloads").
		Watches(kinds.newObject(kinds.workload), toPass).
		Watches(kinds.newObject(kinds.admissionCheck), toPass).
		Complete(workloads); err != nil {
		return fmt.Errorf("creating the workload controller: %w", err)
	}

	checks := &checkReconciler{client: mgr.GetClient(), options: f.options, kinds: kinds}
	if err := ctrl.NewControllerManagedBy(mgr).
		Named("kueue-admission-checks").
		For(kinds.newObject(kinds.admissionCheck)).
		Complete(checks); err != nil {
		return fmt.Errorf("creating the admission check controller: %w", err)
	}
	return nil
}

type kinds struct {
	workload           schema.GroupVersionKind
	admissionCheck     schema.GroupVersionKind
	admissionCheckList schema.GroupVersionKind
	podGroupList       schema.GroupVersionKind
}

func newKinds(version string) kinds {
	return kinds{
		workload:           schema.GroupVersionKind{Group: group, Version: version, Kind: "Workload"},
		admissionCheck:     schema.GroupVersionKind{Group: group, Version: version, Kind: "AdmissionCheck"},
		admissionCheckList: schema.GroupVersionKind{Group: group, Version: version, Kind: "AdmissionCheckList"},
		podGroupList:       v2alpha2.GroupVersion.WithKind("PodGroupList"),
	}
}

func (k kinds) newObject(gvk schema.GroupVersionKind) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk)
	return obj
}

// passKey is the only request the workload controller queues: every Workload event triggers one pass.
var passKey = ctrl.Request{NamespacedName: types.NamespacedName{Name: "pass"}}

// workloadReconciler evaluates, in one batch per pass, every workload whose admission check from this
// frontend is pending, together with the workloads it already admitted that have no PodGroup yet.
type workloadReconciler struct {
	client    client.Client
	evaluator core.Evaluator
	options   Options
	kinds     kinds
	now       func() time.Time
}

type candidate struct {
	obj       *unstructured.Unstructured
	wl        *workload
	checkName string
}

func (r *workloadReconciler) Reconcile(ctx context.Context, _ ctrl.Request) (ctrl.Result, error) {
	checks, err := r.ownChecks(ctx)
	if err != nil {
		return ctrl.Result{}, err
	}
	if len(checks) == 0 {
		return ctrl.Result{}, nil
	}
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(r.kinds.workload.GroupVersion().WithKind(r.kinds.workload.Kind + "List"))
	if err := r.client.List(ctx, list); err != nil {
		return ctrl.Result{}, fmt.Errorf("listing workloads: %w", err)
	}

	podGroupOwners, err := r.podGroupOwners(ctx)
	if err != nil {
		return ctrl.Result{}, err
	}

	now := r.now()
	var reqs []core.Request
	var pending []candidate
	renderFailed := false
	for i := range list.Items {
		obj := &list.Items[i]
		wl, err := workloadFromUnstructured(obj)
		if err != nil {
			log.FromContext(ctx).Error(err, "Skipping workload")
			continue
		}
		checkName := ownCheck(wl, checks)
		if checkName == "" || !wl.isActive() || wl.hasCondition(conditionFinished) ||
			wl.hasCondition(conditionEvicted) || !wl.hasCondition(conditionQuotaReserved) {
			continue
		}
		state := wl.check(checkName)
		switch state.State {
		case checkStatePending:
			job, err := wl.project(r.projection(wl.CreationTimestamp, metav1.NewTime(now)))
			if err != nil {
				renderFailed = true
				if err := r.setCheckState(ctx, obj, wl, checkName, checkStatePending, err.Error()); err != nil {
					log.FromContext(ctx).Error(err, "Reporting a workload that cannot be rendered", "workload", wl.key())
				}
				continue
			}
			reqs = append(reqs, job.Request(wl.key(), r.options.SchedulerName))
			pending = append(pending, candidate{obj: obj, wl: wl, checkName: checkName})
		case checkStateReady:
			// Admitted here earlier; it holds its capacity until its PodGroup appears.
			if wl.hasPodGroup(podGroupOwners) {
				continue
			}
			job, err := wl.project(projectionOptions{
				queueLabelKey: r.options.QueueLabelKey, nodePoolLabelKey: r.options.NodePoolLabelKey,
				createdAt: state.LastTransitionTime,
			})
			if err != nil {
				continue
			}
			reqs = append(reqs, job.Request(wl.key(), r.options.SchedulerName))
		}
	}
	if len(pending) == 0 {
		if renderFailed {
			return ctrl.Result{RequeueAfter: r.options.Period}, nil
		}
		return ctrl.Result{}, nil
	}

	verdicts, err := r.evaluator.Evaluate(ctx, reqs)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("evaluating %d workloads: %w", len(reqs), err)
	}

	stillPending := renderFailed
	for _, c := range pending {
		verdict, found := verdicts[c.wl.key()]
		if !found {
			continue
		}
		admit := r.admits(verdict)
		state := checkStatePending
		if admit {
			state = checkStateReady
		} else {
			stillPending = true
		}
		if err := r.setCheckState(ctx, c.obj, c.wl, c.checkName, state, verdict.String()); err != nil {
			log.FromContext(ctx).Error(err, "Reporting a verdict", "workload", c.wl.key())
			stillPending = true
			continue
		}
		if admit {
			log.FromContext(ctx).Info("Workload admitted", "workload", c.wl.key(), "admissionCheck", c.checkName,
				"verdict", verdict.String())
		}
	}
	log.FromContext(ctx).V(1).Info("Pass evaluated", "requests", len(reqs), "pending", len(pending))
	if stillPending {
		return ctrl.Result{RequeueAfter: r.options.Period}, nil
	}
	return ctrl.Result{}, nil
}

// projection renders a pending workload as if its PodGroup were created now, so it is ordered after the
// PodGroups already pending in the cluster. The preemption delay still counts from the workload's creation.
func (r *workloadReconciler) projection(workloadCreated, now metav1.Time) projectionOptions {
	options := projectionOptions{
		queueLabelKey:    r.options.QueueLabelKey,
		nodePoolLabelKey: r.options.NodePoolLabelKey,
		createdAt:        now,
	}
	if r.options.PreemptionDelay != nil {
		remaining := r.options.PreemptionDelay.Duration - now.Sub(workloadCreated.Time)
		options.preemptionDelay = &metav1.Duration{Duration: max(remaining, 0)}
	}
	return options
}

// podGroupOwners returns the UIDs of the objects that own a PodGroup in the cluster.
func (r *workloadReconciler) podGroupOwners(ctx context.Context) (map[types.UID]bool, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(r.kinds.podGroupList)
	if err := r.client.List(ctx, list); err != nil {
		return nil, fmt.Errorf("listing PodGroups: %w", err)
	}
	owners := map[types.UID]bool{}
	for i := range list.Items {
		for _, owner := range list.Items[i].GetOwnerReferences() {
			owners[owner.UID] = true
		}
	}
	return owners, nil
}

func (r *workloadReconciler) admits(verdict core.Verdict) bool {
	switch verdict.Kind {
	case core.FitsFree:
		return true
	case core.FitsWithEviction:
		return r.options.AllowEvictions
	default:
		return false
	}
}

// ownChecks returns the names of the AdmissionChecks this frontend serves.
func (r *workloadReconciler) ownChecks(ctx context.Context) (map[string]bool, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(r.kinds.admissionCheckList)
	if err := r.client.List(ctx, list); err != nil {
		return nil, fmt.Errorf("listing admission checks: %w", err)
	}
	names := map[string]bool{}
	for i := range list.Items {
		if controllerName(&list.Items[i]) == r.options.ControllerName {
			names[list.Items[i].GetName()] = true
		}
	}
	return names, nil
}

// setCheckState updates this frontend's entry in the workload's admission checks. The update carries the
// resourceVersion the workload was read at, so a concurrent change fails it instead of being lost.
func (r *workloadReconciler) setCheckState(
	ctx context.Context, obj *unstructured.Unstructured, wl *workload, checkName, state, message string,
) error {
	if len(message) > maxCheckMessageBytes {
		message = message[:maxCheckMessageBytes]
	}
	current := wl.check(checkName)
	if current.State == state && current.Message == message {
		return nil
	}

	checks, _, err := unstructured.NestedSlice(obj.Object, "status", "admissionChecks")
	if err != nil {
		return err
	}
	for i, raw := range checks {
		entry, ok := raw.(map[string]any)
		if !ok || entry["name"] != checkName {
			continue
		}
		if entry["state"] != state {
			entry["lastTransitionTime"] = time.Now().UTC().Format(time.RFC3339)
		}
		entry["state"] = state
		entry["message"] = message
		checks[i] = entry
	}
	if err := unstructured.SetNestedSlice(obj.Object, checks, "status", "admissionChecks"); err != nil {
		return err
	}
	if err := r.client.Status().Update(ctx, obj); err != nil {
		return fmt.Errorf("updating admission check %s of workload %s: %w", checkName, wl.key(), err)
	}
	return nil
}

func ownCheck(wl *workload, checks map[string]bool) string {
	for _, state := range wl.Status.AdmissionChecks {
		if checks[state.Name] {
			return state.Name
		}
	}
	return ""
}

// checkReconciler marks the AdmissionChecks this frontend serves Active, so that Kueue uses the
// ClusterQueues that reference them.
type checkReconciler struct {
	client  client.Client
	options Options
	kinds   kinds
}

func (r *checkReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	check := r.kinds.newObject(r.kinds.admissionCheck)
	if err := r.client.Get(ctx, req.NamespacedName, check); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if controllerName(check) != r.options.ControllerName {
		return ctrl.Result{}, nil
	}
	conditions, err := conditionsOf(check)
	if err != nil {
		return ctrl.Result{}, err
	}
	if apimeta.IsStatusConditionTrue(conditions, activeCondition) {
		return ctrl.Result{}, nil
	}

	apimeta.SetStatusCondition(&conditions, metav1.Condition{
		Type:               activeCondition,
		Status:             metav1.ConditionTrue,
		Reason:             "Active",
		Message:            "The KAI placement advisor is running",
		ObservedGeneration: check.GetGeneration(),
	})
	if err := setConditions(check, conditions); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.client.Status().Update(ctx, check); err != nil {
		return ctrl.Result{}, fmt.Errorf("activating admission check %s: %w", check.GetName(), err)
	}
	log.FromContext(ctx).Info("Admission check activated")
	return ctrl.Result{}, nil
}

func controllerName(check *unstructured.Unstructured) string {
	name, _, _ := unstructured.NestedString(check.Object, "spec", "controllerName")
	return name
}

func conditionsOf(obj *unstructured.Unstructured) ([]metav1.Condition, error) {
	raw, _, err := unstructured.NestedSlice(obj.Object, "status", "conditions")
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var conditions []metav1.Condition
	if err := json.Unmarshal(encoded, &conditions); err != nil {
		return nil, err
	}
	return conditions, nil
}

func setConditions(obj *unstructured.Unstructured, conditions []metav1.Condition) error {
	encoded, err := json.Marshal(conditions)
	if err != nil {
		return err
	}
	var raw []any
	if err := json.Unmarshal(encoded, &raw); err != nil {
		return err
	}
	return unstructured.SetNestedSlice(obj.Object, raw, "status", "conditions")
}
