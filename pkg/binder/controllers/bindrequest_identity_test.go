// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package controllers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	mock_binder "github.com/kai-scheduler/KAI-scheduler/pkg/binder/binding/mock"
	kubeaischedulerscheme "github.com/kai-scheduler/api/client/clientset/versioned/scheme"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func TestBindRequestIdentityFailureIsTerminal(t *testing.T) {
	tests := []struct {
		name       string
		mutate     func(*schedulingv1alpha2.BindRequest, *v1.Pod)
		missingPod bool
	}{
		{name: "missing Pod owner", mutate: func(br *schedulingv1alpha2.BindRequest, pod *v1.Pod) {
			br.OwnerReferences = nil
		}},
		{name: "replacement UID", mutate: func(br *schedulingv1alpha2.BindRequest, pod *v1.Pod) {
			pod.UID = "replacement"
		}},
		{name: "missing Pod", missingPod: true},
		{name: "already bound replacement UID", mutate: func(br *schedulingv1alpha2.BindRequest, pod *v1.Pod) {
			pod.UID = "replacement"
			pod.Spec.NodeName = "node"
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, v1.AddToScheme(scheme))
			require.NoError(t, kubeaischedulerscheme.AddToScheme(scheme))
			pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "default", UID: "original"}}
			br := &schedulingv1alpha2.BindRequest{
				ObjectMeta: metav1.ObjectMeta{Name: "request", Namespace: pod.Namespace,
					OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "Pod", Name: pod.Name, UID: pod.UID}}},
				Spec:   schedulingv1alpha2.BindRequestSpec{PodName: pod.Name, SelectedNode: "node", BackoffLimit: ptr.To[int32](5)},
				Status: schedulingv1alpha2.BindRequestStatus{Phase: schedulingv1alpha2.BindRequestPhasePending},
			}
			if tt.mutate != nil {
				tt.mutate(br, pod)
			}
			objects := []client.Object{br, &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node"}}}
			if !tt.missingPod {
				objects = append(objects, pod)
			}
			kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).
				WithStatusSubresource(&schedulingv1alpha2.BindRequest{}, &v1.Pod{}).Build()
			recorder := record.NewFakeRecorder(10)
			binder := mock_binder.NewMockInterface(gomock.NewController(t))
			reconciler := NewBindRequestReconciler(kubeClient, scheme, recorder, &ReconcilerParams{}, binder, nil)
			req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(br)}
			ctx := context.Background()
			result, err := reconciler.Reconcile(ctx, req)
			require.NoError(t, err)
			assert.Equal(t, ctrl.Result{}, result)
			stored := &schedulingv1alpha2.BindRequest{}
			require.NoError(t, kubeClient.Get(ctx, req.NamespacedName, stored))
			assert.Equal(t, schedulingv1alpha2.BindRequestPhaseFailed, stored.Status.Phase)
			assert.Equal(t, *br.Spec.BackoffLimit, stored.Status.FailedAttempts)
			assert.NotEmpty(t, stored.Status.Reason)
			firstFailure := stored.Status
			result, err = reconciler.Reconcile(ctx, req)
			require.NoError(t, err)
			assert.Equal(t, ctrl.Result{}, result)
			require.NoError(t, kubeClient.Get(ctx, req.NamespacedName, stored))
			assert.Equal(t, firstFailure, stored.Status, "terminal requests must not change on another reconcile")
			if !tt.missingPod {
				unchanged := &v1.Pod{}
				require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(pod), unchanged))
				assert.Equal(t, pod.Status, unchanged.Status, "identity failures must not update Pod conditions")
				assert.Equal(t, pod.Spec.NodeName, unchanged.Spec.NodeName)
			}
			select {
			case event := <-recorder.Events:
				t.Fatalf("identity failure emitted unexpected Event: %s", event)
			default:
			}
		})
	}
}
