// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package kueue

import (
	"fmt"
	"strconv"

	v1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kai-scheduler/KAI-scheduler/pkg/placementadvisor/render"
	podgrouperconstants "github.com/kai-scheduler/api/podgrouper/constants"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

// The subset of Kueue's v1beta2 API this controller reads. Kueue's Go module is not imported, to keep
// this module's Kubernetes dependencies independent of Kueue's.

const (
	checkStatePending = "Pending"
	checkStateReady   = "Ready"

	conditionQuotaReserved = "QuotaReserved"
	conditionAdmitted      = "Admitted"
	conditionFinished      = "Finished"
	conditionEvicted       = "Evicted"

	priorityClassKind = "PriorityClass"
)

type workload struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Spec              workloadSpec   `json:"spec"`
	Status            workloadStatus `json:"status"`
}

type workloadSpec struct {
	PodSets          []podSet          `json:"podSets"`
	PriorityClassRef *priorityClassRef `json:"priorityClassRef,omitempty"`
	Priority         *int32            `json:"priority,omitempty"`
	Active           *bool             `json:"active,omitempty"`
}

type podSet struct {
	Name     string             `json:"name"`
	Count    int32              `json:"count"`
	Template v1.PodTemplateSpec `json:"template"`
}

type priorityClassRef struct {
	Kind string `json:"kind,omitempty"`
	Name string `json:"name"`
}

type workloadStatus struct {
	Conditions      []metav1.Condition    `json:"conditions,omitempty"`
	AdmissionChecks []admissionCheckState `json:"admissionChecks,omitempty"`
}

type admissionCheckState struct {
	Name               string      `json:"name"`
	State              string      `json:"state"`
	Message            string      `json:"message"`
	LastTransitionTime metav1.Time `json:"lastTransitionTime"`
}

func workloadFromUnstructured(obj *unstructured.Unstructured) (*workload, error) {
	wl := &workload{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, wl); err != nil {
		return nil, fmt.Errorf("converting workload %s/%s: %w", obj.GetNamespace(), obj.GetName(), err)
	}
	return wl, nil
}

func (w *workload) key() string {
	return w.Namespace + "/" + w.Name
}

func (w *workload) hasCondition(conditionType string) bool {
	return apimeta.IsStatusConditionTrue(w.Status.Conditions, conditionType)
}

// hasPodGroup reports whether the workload's job already has its PodGroup. Kueue sets the Workload's owner to
// the job, and the podgrouper sets the PodGroup's owner to the same job. On a MultiKueue worker the Workload
// has no owner until MultiKueue creates the job there.
func (w *workload) hasPodGroup(podGroupOwners map[types.UID]bool) bool {
	for _, owner := range w.OwnerReferences {
		if podGroupOwners[owner.UID] {
			return true
		}
	}
	return false
}

func (w *workload) isActive() bool {
	return w.Spec.Active == nil || *w.Spec.Active
}

func (w *workload) check(name string) *admissionCheckState {
	for i := range w.Status.AdmissionChecks {
		if w.Status.AdmissionChecks[i].Name == name {
			return &w.Status.AdmissionChecks[i]
		}
	}
	return nil
}

type projectionOptions struct {
	queueLabelKey    string
	nodePoolLabelKey string
	preemptionDelay  *metav1.Duration
	// createdAt is the rendered PodGroup's creation time, which orders it among pending PodGroups and
	// anchors preemptionDelay.
	createdAt metav1.Time
}

// project builds the PodGroup the podgrouper is expected to create for the workload's batch Job.
// The gang size is read from the batch-min-member annotation on the pod template, since the Job
// itself may not exist yet in this cluster; without it, a Job's PodGroup has a minimum of one pod.
func (w *workload) project(options projectionOptions) (render.Job, error) {
	if len(w.Spec.PodSets) == 0 {
		return render.Job{}, fmt.Errorf("workload %s has no pod sets", w.key())
	}
	template := w.Spec.PodSets[0].Template

	job := render.Job{
		Namespace:         w.Namespace,
		Name:              w.Name,
		UID:               w.UID,
		Queue:             template.Labels[options.queueLabelKey],
		PriorityClassName: template.Spec.PriorityClassName,
		MinMember:         1,
		PreemptionDelay:   options.preemptionDelay,
		CreationTimestamp: options.createdAt,
	}
	if job.Queue == "" {
		return render.Job{}, fmt.Errorf("workload %s has no %s label on its pod template", w.key(), options.queueLabelKey)
	}
	if job.PriorityClassName == "" && w.Spec.PriorityClassRef != nil && w.Spec.PriorityClassRef.Kind == priorityClassKind {
		job.PriorityClassName = w.Spec.PriorityClassRef.Name
	}
	if value, found := template.Labels[podgrouperconstants.PreemptibilityLabelKey]; found {
		preemptibility, err := v2alpha2.ParsePreemptibility(value)
		if err != nil {
			return render.Job{}, fmt.Errorf("workload %s: %w", w.key(), err)
		}
		job.Preemptibility = preemptibility
	}
	if value, found := template.Annotations[podgrouperconstants.MinMemberOverrideKey]; found {
		minMember, err := strconv.ParseInt(value, 10, 32)
		if err != nil || minMember < 1 {
			return render.Job{}, fmt.Errorf("workload %s: invalid %s %q",
				w.key(), podgrouperconstants.MinMemberOverrideKey, value)
		}
		job.MinMember = int32(minMember)
	}
	if nodePool, found := template.Labels[options.nodePoolLabelKey]; found && options.nodePoolLabelKey != "" {
		job.NodePoolLabels = map[string]string{options.nodePoolLabelKey: nodePool}
	}

	for _, set := range w.Spec.PodSets {
		job.PodSets = append(job.PodSets, render.PodSet{Name: set.Name, Count: set.Count, Template: set.Template})
	}
	return job, nil
}
