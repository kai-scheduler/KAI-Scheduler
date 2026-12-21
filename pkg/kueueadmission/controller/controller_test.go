// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/kai-scheduler/KAI-scheduler/pkg/kueueadmission/shadow"
)

const (
	testCheck          = "kai"
	testControllerName = "kai.scheduler/kueue-admission"
	testNamespace      = "team-a"
)

type evaluation struct {
	candidate string
	committed []string
}

type scriptedEvaluator struct {
	verdicts    map[string]shadow.VerdictKind
	evaluations []evaluation
}

func (e *scriptedEvaluator) Evaluate(candidate shadow.ProjectedJob, committed []shadow.ProjectedJob) (shadow.Verdict, error) {
	names := []string{}
	for _, job := range committed {
		names = append(names, job.Name)
	}
	e.evaluations = append(e.evaluations, evaluation{candidate: candidate.Name, committed: names})
	kind := e.verdicts[candidate.Name]
	verdict := shadow.Verdict{Kind: kind, Placement: map[string]int{"node-1": 1}}
	if kind == shadow.FitsWithEviction {
		verdict.PlacedBy = "preempt"
		verdict.Victims = []shadow.Victim{{Namespace: testNamespace, PodGroup: "low", Pod: "low-0", GPUs: 8}}
	}
	if kind == shadow.NoFit {
		verdict.Placement = nil
		verdict.Reason = "0/2 nodes are available"
	}
	return verdict, nil
}

func admissionCheck(active bool) *unstructured.Unstructured {
	check := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kueue.x-k8s.io/v1beta2",
		"kind":       "AdmissionCheck",
		"metadata":   map[string]any{"name": testCheck},
		"spec":       map[string]any{"controllerName": testControllerName},
	}}
	if active {
		check.Object["status"] = map[string]any{"conditions": []any{map[string]any{
			"type": "Active", "status": "True", "reason": "Active", "message": "",
			"lastTransitionTime": "2026-12-16T10:00:00Z",
		}}}
	}
	return check
}

func pendingWorkload(name string, priority int64, created time.Time, state string, conditions ...string) *unstructured.Unstructured {
	conditionList := []any{}
	for _, condition := range conditions {
		conditionList = append(conditionList, map[string]any{
			"type": condition, "status": "True", "reason": condition, "message": "",
			"lastTransitionTime": created.UTC().Format(time.RFC3339),
		})
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kueue.x-k8s.io/v1beta2",
		"kind":       "Workload",
		"metadata": map[string]any{
			"name": name, "namespace": testNamespace, "uid": "uid-" + name,
			"creationTimestamp": created.UTC().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"priority": priority,
			"podSets": []any{map[string]any{
				"name": "main", "count": int64(1),
				"template": map[string]any{
					"metadata": map[string]any{"labels": map[string]any{"kai.scheduler/queue": "team-a"}},
					"spec": map[string]any{
						"priorityClassName": "high",
						"containers":        []any{map[string]any{"name": "main", "image": "busybox"}},
					},
				},
			}},
		},
		"status": map[string]any{
			"conditions": conditionList,
			"admissionChecks": []any{map[string]any{
				"name": testCheck, "state": state, "message": "",
				"lastTransitionTime": created.UTC().Format(time.RFC3339),
			}},
		},
	}}
}

func newTestController(evaluator Evaluator, allowEvictions bool, objects ...runtime.Object) (*Controller, *dynamicfake.FakeDynamicClient) {
	scheme := runtime.NewScheme()
	listKinds := map[schema.GroupVersionResource]string{
		{Group: "kueue.x-k8s.io", Version: "v1beta2", Resource: "workloads"}:       "WorkloadList",
		{Group: "kueue.x-k8s.io", Version: "v1beta2", Resource: "admissionchecks"}: "AdmissionCheckList",
	}
	dynamicClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme, listKinds, objects...)
	controller := New(dynamicClient, kubefake.NewSimpleClientset(), evaluator, Options{
		ControllerName:  testControllerName,
		KueueAPIVersion: "v1beta2",
		AllowEvictions:  allowEvictions,
		CommittedTTL:    time.Minute,
		QueueLabelKey:   "kai.scheduler/queue",
	})
	return controller, dynamicClient
}

func getWorkload(t *testing.T, client *dynamicfake.FakeDynamicClient, name string) *workload {
	t.Helper()
	gvr := schema.GroupVersionResource{Group: "kueue.x-k8s.io", Version: "v1beta2", Resource: "workloads"}
	obj, err := client.Resource(gvr).Namespace(testNamespace).Get(context.Background(), name, metav1.GetOptions{})
	require.NoError(t, err)
	wl, err := workloadFromUnstructured(obj)
	require.NoError(t, err)
	return wl
}

func TestPass(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name           string
		verdict        shadow.VerdictKind
		allowEvictions bool
		expectedState  string
	}{
		{name: "free fit is admitted", verdict: shadow.FitsFree, expectedState: checkStateReady},
		{name: "eviction fit is admitted when evictions are allowed", verdict: shadow.FitsWithEviction,
			allowEvictions: true, expectedState: checkStateReady},
		{name: "eviction fit waits when evictions are not allowed", verdict: shadow.FitsWithEviction,
			expectedState: checkStatePending},
		{name: "no fit waits", verdict: shadow.NoFit, expectedState: checkStatePending},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			evaluator := &scriptedEvaluator{verdicts: map[string]shadow.VerdictKind{"train": test.verdict}}
			controller, client := newTestController(evaluator, test.allowEvictions,
				admissionCheck(true), pendingWorkload("train", 1000, now, checkStatePending, conditionQuotaReserved))

			require.NoError(t, controller.Pass(context.Background()))

			wl := getWorkload(t, client, "train")
			check := wl.check(testCheck)
			assert.Equal(t, test.expectedState, check.State)
			assert.NotEmpty(t, check.Message)
			assert.Contains(t, wl.Annotations[VerdictAnnotation], string(test.verdict))
		})
	}
}

func TestPassSkipsWorkloadsWithoutQuota(t *testing.T) {
	evaluator := &scriptedEvaluator{verdicts: map[string]shadow.VerdictKind{"train": shadow.FitsFree}}
	controller, client := newTestController(evaluator, true,
		admissionCheck(true), pendingWorkload("train", 1000, time.Now(), checkStatePending))

	require.NoError(t, controller.Pass(context.Background()))

	assert.Empty(t, evaluator.evaluations)
	assert.Equal(t, checkStatePending, getWorkload(t, client, "train").check(testCheck).State)
}

func TestPassOrdersByPriorityAndCommitsAdmittedWorkloads(t *testing.T) {
	now := time.Now()
	evaluator := &scriptedEvaluator{verdicts: map[string]shadow.VerdictKind{
		"low": shadow.FitsFree, "high": shadow.FitsFree, "late": shadow.NoFit,
	}}
	controller, _ := newTestController(evaluator, true,
		admissionCheck(true),
		pendingWorkload("low", 100, now.Add(-2*time.Minute), checkStatePending, conditionQuotaReserved),
		pendingWorkload("high", 1000, now.Add(-time.Minute), checkStatePending, conditionQuotaReserved),
		pendingWorkload("late", 1000, now, checkStatePending, conditionQuotaReserved),
		pendingWorkload("started", 1000, now.Add(-time.Hour), checkStateReady, conditionQuotaReserved),
	)

	require.NoError(t, controller.Pass(context.Background()))

	assert.Equal(t, []evaluation{
		{candidate: "high", committed: []string{"started"}},
		{candidate: "late", committed: []string{"started", "high"}},
		{candidate: "low", committed: []string{"started", "high"}},
	}, evaluator.evaluations)
}

func TestPassActivatesAdmissionCheck(t *testing.T) {
	controller, client := newTestController(&scriptedEvaluator{}, true, admissionCheck(false))

	require.NoError(t, controller.Pass(context.Background()))

	gvr := schema.GroupVersionResource{Group: "kueue.x-k8s.io", Version: "v1beta2", Resource: "admissionchecks"}
	check, err := client.Resource(gvr).Get(context.Background(), testCheck, metav1.GetOptions{})
	require.NoError(t, err)
	conditions, err := conditionsOf(check)
	require.NoError(t, err)
	require.Len(t, conditions, 1)
	assert.Equal(t, metav1.ConditionTrue, conditions[0].Status)
}
