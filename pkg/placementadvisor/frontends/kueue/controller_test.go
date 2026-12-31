// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package kueue

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/kai-scheduler/KAI-scheduler/pkg/placementadvisor/core"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

const (
	testCheck          = "kai"
	testControllerName = "kai.scheduler/kueue-admission"
	testNamespace      = "team-a"
	testPeriod         = 30 * time.Second
)

type scriptedEvaluator struct {
	verdicts map[string]core.VerdictKind
	batches  [][]core.Request
}

func (e *scriptedEvaluator) Evaluate(_ context.Context, reqs []core.Request) (map[string]core.Verdict, error) {
	e.batches = append(e.batches, reqs)
	verdicts := map[string]core.Verdict{}
	for _, req := range reqs {
		verdict := core.Verdict{Kind: e.verdicts[req.ID], SnapshotTime: time.Now()}
		if verdict.Kind == core.NoFit {
			verdict.Reason = "0/2 nodes are available"
		}
		verdicts[req.ID] = verdict
	}
	return verdicts, nil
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

func ownedBy(wl *unstructured.Unstructured, ownerUID string) *unstructured.Unstructured {
	wl.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: wl.GetName(), UID: types.UID(ownerUID)}})
	return wl
}

func podGroupOwnedBy(name, ownerUID string) *unstructured.Unstructured {
	podGroup := &unstructured.Unstructured{}
	podGroup.SetGroupVersionKind(v2alpha2.GroupVersion.WithKind("PodGroup"))
	podGroup.SetNamespace(testNamespace)
	podGroup.SetName(name)
	podGroup.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: name, UID: types.UID(ownerUID)}})
	return podGroup
}

func newTestClient(objects ...*unstructured.Unstructured) client.Client {
	k := newKinds("v1beta2")
	mapper := apimeta.NewDefaultRESTMapper(nil)
	mapper.Add(k.workload, apimeta.RESTScopeNamespace)
	mapper.Add(k.admissionCheck, apimeta.RESTScopeRoot)
	mapper.Add(v2alpha2.GroupVersion.WithKind("PodGroup"), apimeta.RESTScopeNamespace)

	builder := fake.NewClientBuilder().WithScheme(runtime.NewScheme()).WithRESTMapper(mapper)
	for _, obj := range objects {
		builder = builder.WithObjects(obj).WithStatusSubresource(obj)
	}
	return builder.Build()
}

func newWorkloadReconciler(c client.Client, evaluator core.Evaluator, allowEvictions bool, now time.Time) *workloadReconciler {
	return &workloadReconciler{
		client:    c,
		evaluator: evaluator,
		kinds:     newKinds("v1beta2"),
		now:       func() time.Time { return now },
		options: Options{
			ControllerName: testControllerName,
			APIVersion:     "v1beta2",
			Period:         testPeriod,
			AllowEvictions: allowEvictions,
			SchedulerName:  "kai-scheduler",
			QueueLabelKey:  "kai.scheduler/queue",
		},
	}
}

func runPass(t *testing.T, r *workloadReconciler) ctrl.Result {
	t.Helper()
	result, err := r.Reconcile(context.Background(), passKey)
	require.NoError(t, err)
	return result
}

func getWorkload(t *testing.T, c client.Client, name string) *workload {
	t.Helper()
	obj := newKinds("v1beta2").newObject(newKinds("v1beta2").workload)
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: name}, obj))
	wl, err := workloadFromUnstructured(obj)
	require.NoError(t, err)
	return wl
}

func TestReconcileWorkload(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name           string
		verdict        core.VerdictKind
		allowEvictions bool
		expectedState  string
		expectRequeue  bool
	}{
		{name: "free fit is admitted", verdict: core.FitsFree, expectedState: checkStateReady},
		{name: "eviction fit is admitted when evictions are allowed", verdict: core.FitsWithEviction,
			allowEvictions: true, expectedState: checkStateReady},
		{name: "eviction fit waits when evictions are not allowed", verdict: core.FitsWithEviction,
			expectedState: checkStatePending, expectRequeue: true},
		{name: "no fit waits", verdict: core.NoFit, expectedState: checkStatePending, expectRequeue: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			evaluator := &scriptedEvaluator{verdicts: map[string]core.VerdictKind{testNamespace + "/train": test.verdict}}
			c := newTestClient(admissionCheck(true), pendingWorkload("train", 1000, now, checkStatePending, conditionQuotaReserved))

			result := runPass(t, newWorkloadReconciler(c, evaluator, test.allowEvictions, now))

			check := getWorkload(t, c, "train").check(testCheck)
			assert.Equal(t, test.expectedState, check.State)
			assert.Contains(t, check.Message, string(test.verdict))
			if test.expectRequeue {
				assert.Equal(t, testPeriod, result.RequeueAfter)
			} else {
				assert.Zero(t, result.RequeueAfter)
			}

			require.Len(t, evaluator.batches, 1)
			require.Len(t, evaluator.batches[0], 1)
			req := evaluator.batches[0][0]
			assert.Equal(t, "team-a", req.PodGroup.Spec.Queue)
			require.Len(t, req.Pods, 1)
			assert.Equal(t, "kai-scheduler", req.Pods[0].Spec.SchedulerName)
		})
	}
}

func TestReconcileWorkloadSkipsWorkloadsWithoutQuota(t *testing.T) {
	evaluator := &scriptedEvaluator{}
	c := newTestClient(admissionCheck(true), pendingWorkload("train", 1000, time.Now(), checkStatePending))

	result := runPass(t, newWorkloadReconciler(c, evaluator, true, time.Now()))

	assert.Empty(t, evaluator.batches)
	assert.Zero(t, result.RequeueAfter)
	assert.Equal(t, checkStatePending, getWorkload(t, c, "train").check(testCheck).State)
}

func TestPassWithOnlyReadyWorkloadsEvaluatesNothing(t *testing.T) {
	evaluator := &scriptedEvaluator{}
	c := newTestClient(admissionCheck(true), pendingWorkload("train", 1000, time.Now(), checkStateReady, conditionQuotaReserved))

	runPass(t, newWorkloadReconciler(c, evaluator, true, time.Now()))

	assert.Empty(t, evaluator.batches)
}

func TestPassBatchesPendingAndCommittedWorkloads(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	evaluator := &scriptedEvaluator{verdicts: map[string]core.VerdictKind{
		testNamespace + "/first":  core.FitsFree,
		testNamespace + "/second": core.NoFit,
	}}
	c := newTestClient(admissionCheck(true),
		pendingWorkload("first", 1000, now.Add(-time.Minute), checkStatePending, conditionQuotaReserved),
		pendingWorkload("second", 1000, now.Add(-time.Minute), checkStatePending, conditionQuotaReserved),
		pendingWorkload("committed", 1000, now.Add(-2*time.Minute), checkStateReady, conditionQuotaReserved, conditionAdmitted),
		ownedBy(pendingWorkload("job-created", 1000, now.Add(-2*time.Minute), checkStateReady, conditionQuotaReserved, conditionAdmitted), "job-uid-1"),
		ownedBy(pendingWorkload("running", 1000, now.Add(-2*time.Minute), checkStateReady, conditionQuotaReserved, conditionAdmitted), "job-uid-2"),
		podGroupOwnedBy("pg-running", "job-uid-2"),
		pendingWorkload("evicted", 1000, now.Add(-2*time.Minute), checkStateReady, conditionQuotaReserved, conditionEvicted),
		pendingWorkload("finished", 1000, now.Add(-2*time.Minute), checkStateReady, conditionQuotaReserved, conditionFinished),
	)
	r := newWorkloadReconciler(c, evaluator, true, now)
	r.options.PreemptionDelay = &metav1.Duration{Duration: 5 * time.Minute}

	result := runPass(t, r)

	require.Len(t, evaluator.batches, 1, "one pass evaluates one batch")
	byID := map[string]core.Request{}
	for _, req := range evaluator.batches[0] {
		byID[req.ID] = req
	}
	require.Len(t, byID, 4)
	assert.NotContains(t, byID, testNamespace+"/evicted")
	assert.NotContains(t, byID, testNamespace+"/finished")
	assert.Contains(t, byID, testNamespace+"/job-created", "a job without its PodGroup still holds capacity")
	assert.NotContains(t, byID, testNamespace+"/running", "the real PodGroup carries the demand")

	pending := byID[testNamespace+"/first"]
	assert.Equal(t, now, pending.PodGroup.CreationTimestamp.Time, "a pending workload is ordered as if created now")
	assert.Equal(t, 4*time.Minute, pending.PodGroup.Spec.PreemptionDelay.Duration, "the delay counts from the workload's creation")

	committed := byID[testNamespace+"/committed"]
	assert.Equal(t, now.Add(-2*time.Minute), committed.PodGroup.CreationTimestamp.Time, "a committed workload is ordered from its admission")
	assert.Nil(t, committed.PodGroup.Spec.PreemptionDelay)

	assert.Equal(t, checkStateReady, getWorkload(t, c, "first").check(testCheck).State)
	assert.Equal(t, checkStatePending, getWorkload(t, c, "second").check(testCheck).State)
	assert.Equal(t, checkStateReady, getWorkload(t, c, "committed").check(testCheck).State)
	assert.Empty(t, getWorkload(t, c, "committed").check(testCheck).Message, "committed workloads get no new verdict")
	assert.Equal(t, testPeriod, result.RequeueAfter)
}

func TestReconcileWorkloadReportsRenderErrors(t *testing.T) {
	evaluator := &scriptedEvaluator{}
	wl := pendingWorkload("train", 1000, time.Now(), checkStatePending, conditionQuotaReserved)
	unstructured.RemoveNestedField(wl.Object, "spec", "podSets")
	c := newTestClient(admissionCheck(true), wl)

	result := runPass(t, newWorkloadReconciler(c, evaluator, true, time.Now()))

	assert.Empty(t, evaluator.batches)
	assert.Equal(t, testPeriod, result.RequeueAfter)
	assert.Contains(t, getWorkload(t, c, "train").check(testCheck).Message, "no pod sets")
}

func TestReconcileAdmissionCheckActivates(t *testing.T) {
	c := newTestClient(admissionCheck(false))
	r := &checkReconciler{client: c, kinds: newKinds("v1beta2"), options: Options{ControllerName: testControllerName}}

	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: testCheck}})
	require.NoError(t, err)

	check := newKinds("v1beta2").newObject(newKinds("v1beta2").admissionCheck)
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: testCheck}, check))
	conditions, err := conditionsOf(check)
	require.NoError(t, err)
	require.Len(t, conditions, 1)
	assert.Equal(t, metav1.ConditionTrue, conditions[0].Status)
}
