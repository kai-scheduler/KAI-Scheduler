// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Package controller implements a Kueue admission check that admits a workload only when a KAI
// scheduling session, run in memory against the current cluster state, places it.
package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/klog/v2"

	"github.com/kai-scheduler/KAI-scheduler/pkg/kueueadmission/shadow"
)

const (
	// VerdictAnnotation holds the last verdict for the workload, as JSON.
	VerdictAnnotation = "kai.scheduler/kueue-verdict"

	jobNameLabel         = "batch.kubernetes.io/job-name"
	maxCheckMessageBytes = 1024
	activeCondition      = "Active"
)

// Evaluator places a candidate job in a scheduling session next to jobs that are about to start.
type Evaluator interface {
	Evaluate(candidate shadow.ProjectedJob, committed []shadow.ProjectedJob) (shadow.Verdict, error)
}

type Options struct {
	// ControllerName is the AdmissionCheck spec.controllerName this controller serves.
	ControllerName  string
	KueueAPIVersion string
	Interval        time.Duration
	// AllowEvictions admits workloads that fit only by evicting others.
	AllowEvictions bool
	// PreemptionDelay is applied to every projected job: within it, only free capacity counts.
	PreemptionDelay *metav1.Duration
	// CommittedTTL bounds how long an admitted workload without pods is still treated as about to start.
	CommittedTTL     time.Duration
	QueueLabelKey    string
	NodePoolLabelKey string
}

type Controller struct {
	dynamicClient dynamic.Interface
	kubeClient    kubernetes.Interface
	evaluator     Evaluator
	options       Options
	now           func() time.Time

	workloadsResource schema.GroupVersionResource
	checksResource    schema.GroupVersionResource
	// lastSummaries holds the verdict summary last written per workload, to write only on change.
	lastSummaries map[types.UID]string
}

func New(dynamicClient dynamic.Interface, kubeClient kubernetes.Interface, evaluator Evaluator, options Options) *Controller {
	return &Controller{
		dynamicClient:     dynamicClient,
		kubeClient:        kubeClient,
		evaluator:         evaluator,
		options:           options,
		now:               time.Now,
		workloadsResource: schema.GroupVersionResource{Group: "kueue.x-k8s.io", Version: options.KueueAPIVersion, Resource: "workloads"},
		checksResource:    schema.GroupVersionResource{Group: "kueue.x-k8s.io", Version: options.KueueAPIVersion, Resource: "admissionchecks"},
		lastSummaries:     map[types.UID]string{},
	}
}

func (c *Controller) Run(ctx context.Context) {
	wait.UntilWithContext(ctx, func(ctx context.Context) {
		if err := c.Pass(ctx); err != nil {
			klog.ErrorS(err, "Admission pass failed")
		}
	}, c.options.Interval)
}

// Pass evaluates every workload waiting on this controller's checks, highest priority first.
// A workload admitted earlier in the pass counts as committed for the ones after it.
func (c *Controller) Pass(ctx context.Context) error {
	checks, err := c.activateChecks(ctx)
	if err != nil {
		return err
	}
	if len(checks) == 0 {
		return nil
	}

	list, err := c.dynamicClient.Resource(c.workloadsResource).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("listing workloads: %w", err)
	}

	var pending []*workload
	var committed []shadow.ProjectedJob
	seen := map[types.UID]bool{}
	for i := range list.Items {
		wl, err := workloadFromUnstructured(&list.Items[i])
		if err != nil {
			klog.ErrorS(err, "Skipping workload")
			continue
		}
		seen[wl.UID] = true
		checkName, state := c.ownCheck(wl, checks)
		if checkName == "" || !wl.isActive() || wl.hasCondition(conditionFinished) {
			continue
		}
		switch {
		case state.State == checkStatePending && wl.hasCondition(conditionQuotaReserved):
			pending = append(pending, wl)
		case state.State == checkStateReady && c.isCommitted(ctx, wl, state):
			job, err := wl.project(c.projectionOptions())
			if err != nil {
				klog.ErrorS(err, "Cannot project committed workload", "workload", wl.key())
				continue
			}
			committed = append(committed, job)
		}
	}

	for uid := range c.lastSummaries {
		if !seen[uid] {
			delete(c.lastSummaries, uid)
		}
	}

	sort.SliceStable(pending, func(i, j int) bool {
		if pending[i].priority() != pending[j].priority() {
			return pending[i].priority() > pending[j].priority()
		}
		return pending[i].CreationTimestamp.Before(&pending[j].CreationTimestamp)
	})

	for _, wl := range pending {
		job, admitted, err := c.evaluate(ctx, wl, checks, committed)
		if err != nil {
			klog.ErrorS(err, "Evaluating workload", "workload", wl.key())
			continue
		}
		if admitted {
			committed = append(committed, job)
		}
	}
	return nil
}

func (c *Controller) evaluate(
	ctx context.Context, wl *workload, checks map[string]bool, committed []shadow.ProjectedJob,
) (shadow.ProjectedJob, bool, error) {
	checkName, _ := c.ownCheck(wl, checks)
	job, err := wl.project(c.projectionOptions())
	if err != nil {
		return job, false, c.setCheckState(ctx, wl, checkName, checkStatePending, err.Error())
	}

	verdict, err := c.evaluator.Evaluate(job, committed)
	if err != nil {
		return job, false, err
	}
	admit := c.admits(verdict)
	klog.InfoS("Workload evaluated", "workload", wl.key(), "verdict", verdict.Summary(), "admit", admit)

	if err := c.recordVerdict(ctx, wl, verdict); err != nil {
		return job, false, err
	}
	state := checkStatePending
	if admit {
		state = checkStateReady
	}
	if err := c.setCheckState(ctx, wl, checkName, state, verdict.Summary()); err != nil {
		return job, false, err
	}
	return job, admit, nil
}

func (c *Controller) admits(verdict shadow.Verdict) bool {
	switch verdict.Kind {
	case shadow.FitsFree:
		return true
	case shadow.FitsWithEviction:
		return c.options.AllowEvictions
	default:
		return false
	}
}

func (c *Controller) projectionOptions() projectionOptions {
	return projectionOptions{
		queueLabelKey:    c.options.QueueLabelKey,
		nodePoolLabelKey: c.options.NodePoolLabelKey,
		preemptionDelay:  c.options.PreemptionDelay,
	}
}

func (c *Controller) ownCheck(wl *workload, checks map[string]bool) (string, admissionCheckState) {
	for _, state := range wl.Status.AdmissionChecks {
		if checks[state.Name] {
			return state.Name, state
		}
	}
	return "", admissionCheckState{}
}

// isCommitted reports whether an admitted workload is about to start: its pods do not exist yet, so the
// real scheduler cannot see it, but it will claim capacity soon.
func (c *Controller) isCommitted(ctx context.Context, wl *workload, state admissionCheckState) bool {
	if !wl.hasCondition(conditionAdmitted) {
		return true
	}
	if c.now().Sub(state.LastTransitionTime.Time) > c.options.CommittedTTL {
		return false
	}
	jobName := wl.jobOwnerName()
	if jobName == "" {
		return true
	}
	pods, err := c.kubeClient.CoreV1().Pods(wl.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: fmt.Sprintf("%s=%s", jobNameLabel, jobName),
	})
	if err != nil {
		klog.ErrorS(err, "Listing pods of admitted workload", "workload", wl.key())
		return true
	}
	return len(pods.Items) == 0
}

// activateChecks returns the names of the AdmissionChecks served by this controller, and marks them Active
// so that Kueue uses the ClusterQueues that reference them.
func (c *Controller) activateChecks(ctx context.Context) (map[string]bool, error) {
	list, err := c.dynamicClient.Resource(c.checksResource).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing admission checks: %w", err)
	}

	names := map[string]bool{}
	for i := range list.Items {
		check := &list.Items[i]
		controllerName, _, _ := unstructured.NestedString(check.Object, "spec", "controllerName")
		if controllerName != c.options.ControllerName {
			continue
		}
		names[check.GetName()] = true
		if err := c.markActive(ctx, check); err != nil {
			return nil, err
		}
	}
	return names, nil
}

func (c *Controller) markActive(ctx context.Context, check *unstructured.Unstructured) error {
	conditions, err := conditionsOf(check)
	if err != nil {
		return err
	}
	if apimeta.IsStatusConditionTrue(conditions, activeCondition) {
		return nil
	}
	apimeta.SetStatusCondition(&conditions, metav1.Condition{
		Type:               activeCondition,
		Status:             metav1.ConditionTrue,
		Reason:             "Active",
		Message:            "The KAI admission check controller is running",
		ObservedGeneration: check.GetGeneration(),
	})
	if err := setConditions(check, conditions); err != nil {
		return err
	}
	_, err = c.dynamicClient.Resource(c.checksResource).UpdateStatus(ctx, check, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("activating admission check %s: %w", check.GetName(), err)
	}
	klog.InfoS("Admission check activated", "admissionCheck", check.GetName())
	return nil
}

// setCheckState updates this controller's entry in the workload's admission checks. The update carries
// the resourceVersion the workload was read at, so a concurrent change fails it instead of being lost.
func (c *Controller) setCheckState(ctx context.Context, wl *workload, checkName, state, message string) error {
	if len(message) > maxCheckMessageBytes {
		message = message[:maxCheckMessageBytes]
	}
	current := wl.check(checkName)
	if current != nil && current.State == state && current.Message == message {
		return nil
	}

	obj, err := c.dynamicClient.Resource(c.workloadsResource).Namespace(wl.Namespace).Get(ctx, wl.Name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("getting workload %s: %w", wl.key(), err)
	}
	checks, found, err := unstructured.NestedSlice(obj.Object, "status", "admissionChecks")
	if err != nil || !found {
		return fmt.Errorf("workload %s has no admission checks: %v", wl.key(), err)
	}
	for i, raw := range checks {
		entry, ok := raw.(map[string]any)
		if !ok || entry["name"] != checkName {
			continue
		}
		if entry["state"] != state {
			entry["lastTransitionTime"] = c.now().UTC().Format(time.RFC3339)
		}
		entry["state"] = state
		entry["message"] = message
		checks[i] = entry
	}
	if err := unstructured.SetNestedSlice(obj.Object, checks, "status", "admissionChecks"); err != nil {
		return err
	}
	if _, err := c.dynamicClient.Resource(c.workloadsResource).Namespace(wl.Namespace).UpdateStatus(ctx, obj, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("updating admission check %s of workload %s: %w", checkName, wl.key(), err)
	}
	if state == checkStateReady {
		klog.InfoS("Workload admitted", "workload", wl.key(), "admissionCheck", checkName)
	}
	return nil
}

func (c *Controller) recordVerdict(ctx context.Context, wl *workload, verdict shadow.Verdict) error {
	summary := verdict.Summary()
	if c.lastSummaries[wl.UID] == summary {
		return nil
	}
	encoded, err := json.Marshal(verdict)
	if err != nil {
		return err
	}
	patch, err := json.Marshal(map[string]any{
		"metadata": map[string]any{"annotations": map[string]string{VerdictAnnotation: string(encoded)}},
	})
	if err != nil {
		return err
	}
	_, err = c.dynamicClient.Resource(c.workloadsResource).Namespace(wl.Namespace).
		Patch(ctx, wl.Name, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		return fmt.Errorf("annotating workload %s with its verdict: %w", wl.key(), err)
	}
	c.lastSummaries[wl.UID] = summary
	return nil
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
