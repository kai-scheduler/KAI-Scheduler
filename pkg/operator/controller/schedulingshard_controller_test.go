// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kai-scheduler/KAI-scheduler/pkg/operator/operands/known_types"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
	kaiprometheus "github.com/kai-scheduler/api/kai/v1/prometheus"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	vpav1 "k8s.io/autoscaler/vertical-pod-autoscaler/pkg/apis/autoscaling.k8s.io/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("SchedulingShardReconciler", Ordered, func() {
	BeforeAll(func() {
		Expect(kaiv1.AddToScheme(scheme.Scheme)).To(Succeed())
		Expect(vpav1.AddToScheme(scheme.Scheme)).To(Succeed())
	})

	Context("fake client", func() {
		var (
			fakeClient client.Client
		)
		BeforeEach(func() {
			builder := fake.NewClientBuilder().
				WithScheme(scheme.Scheme).
				WithStatusSubresource(&kaiv1.SchedulingShard{})
			for _, collectable := range known_types.SchedulingShardRegisteredCollectable {
				if collectable.InitWithFakeClientBuilder != nil {
					collectable.InitWithFakeClientBuilder(builder)
				}
			}
			fakeClient = builder.Build()
		})
		DescribeTable(
			"Reconcile",
			func(
				request ctrl.Request, objects []client.Object,
				expectedError bool, expectedObjects []client.Object,
			) {
				for _, object := range objects {
					err := fakeClient.Create(context.Background(), object)
					Expect(err).NotTo(HaveOccurred())
				}
				controller := NewSchedulingShardReconciler(
					fakeClient, scheme.Scheme,
				)
				controller.SetOperands(OperandsForShard)

				_, err := controller.Reconcile(context.Background(), request)
				if expectedError {
					Expect(err).To(HaveOccurred())
				} else {
					Expect(err).NotTo(HaveOccurred())
				}

				for _, object := range expectedObjects {
					existingObject := object.DeepCopyObject().(client.Object)
					err := fakeClient.Get(context.Background(), client.ObjectKeyFromObject(object), existingObject)
					Expect(err).NotTo(HaveOccurred())
				}
			},
			Entry(
				"Empty Cluster",
				ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "kai-scheduler", Name: "test"}},
				[]client.Object{}, false, []client.Object{},
			),
			Entry(
				"Only Shard object in cluster, missing kaiConfig",
				ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "kai-scheduler", Name: "test"}},
				[]client.Object{&kaiv1.SchedulingShard{ObjectMeta: metav1.ObjectMeta{Namespace: "kai-scheduler", Name: "test"}}}, true, []client.Object{},
			),
			Entry(
				"Shard and kaiConfig Only",
				ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "kai-scheduler", Name: "test"}},
				[]client.Object{
					&kaiv1.SchedulingShard{ObjectMeta: metav1.ObjectMeta{Namespace: "kai-scheduler", Name: "test"}},
					&kaiv1.Config{ObjectMeta: metav1.ObjectMeta{Name: "kai-config"}, Spec: kaiv1.ConfigSpec{Namespace: "kai-scheduler"}},
				},
				false,
				[]client.Object{
					&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "kai-scheduler", Name: "kai-scheduler-test"}},
				},
			),
		)

		DescribeTable(
			"scheduler Service prometheus.io/scrape annotation",
			func(prometheusSpec *kaiprometheus.Prometheus, expected string) {
				ctx := context.Background()
				shard := &kaiv1.SchedulingShard{ObjectMeta: metav1.ObjectMeta{Name: "default"}}
				Expect(fakeClient.Create(ctx, shard)).To(Succeed())
				Expect(fakeClient.Create(ctx, &kaiv1.Config{
					ObjectMeta: metav1.ObjectMeta{Name: "kai-config"},
					Spec: kaiv1.ConfigSpec{
						Namespace:  "kai-scheduler",
						Prometheus: prometheusSpec,
					},
				})).To(Succeed())

				controller := NewSchedulingShardReconciler(fakeClient, scheme.Scheme)
				controller.SetOperands(OperandsForShard)
				_, err := controller.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(shard)})
				Expect(err).NotTo(HaveOccurred())

				service := &corev1.Service{}
				Expect(fakeClient.Get(ctx,
					client.ObjectKey{Namespace: "kai-scheduler", Name: "kai-scheduler-default"}, service)).To(Succeed())
				Expect(service.Annotations).To(HaveKeyWithValue("prometheus.io/scrape", expected))
			},
			Entry("no prometheus config", nil, "true"),
			Entry("prometheus disabled", &kaiprometheus.Prometheus{Enabled: ptr.To(false)}, "true"),
			Entry(
				"service monitors enabled without the KAI prometheus",
				&kaiprometheus.Prometheus{
					Enabled:        ptr.To(false),
					ServiceMonitor: &kaiprometheus.ServiceMonitor{Enabled: ptr.To(true)},
				},
				"false",
			),
			Entry("KAI prometheus enabled", &kaiprometheus.Prometheus{Enabled: ptr.To(true)}, "false"),
			Entry(
				"KAI prometheus enabled with service monitors disabled",
				&kaiprometheus.Prometheus{
					Enabled:        ptr.To(true),
					ServiceMonitor: &kaiprometheus.ServiceMonitor{Enabled: ptr.To(false)},
				},
				"true",
			),
		)
	})
})

func TestReconcileMissingConfigDoesNotSetReadyFalse(t *testing.T) {
	s := scheme.Scheme
	if err := kaiv1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}

	shard := &kaiv1.SchedulingShard{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "default",
			Generation: 1,
		},
	}
	fakeClient := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(&kaiv1.SchedulingShard{}).
		WithObjects(shard).
		Build()

	controller := NewSchedulingShardReconciler(fakeClient, s)
	controller.SetOperands(OperandsForShard)

	_, err := controller.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: shard.Name},
	})
	if err == nil {
		t.Fatal("expected NotFound so the controller requeues until Config exists")
	}
	if !apierrors.IsNotFound(err) {
		t.Fatalf("expected Config NotFound, got %v", err)
	}

	got := &kaiv1.SchedulingShard{}
	if err := fakeClient.Get(context.Background(), client.ObjectKeyFromObject(shard), got); err != nil {
		t.Fatal(err)
	}
	for _, condition := range got.Status.Conditions {
		if condition.Type == string(kaiv1.ConditionTypeReady) && condition.Status == metav1.ConditionFalse {
			t.Fatalf("Ready=False on missing Config blocks helm --wait: %+v", condition)
		}
		if condition.Reason == "reconcile_failed" {
			t.Fatalf("reconcile_failed status on missing Config blocks helm --wait: %+v", condition)
		}
	}
}
