// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	monitoring "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	appsv1 "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kaiv1 "github.com/kai-scheduler/api/kai/v1"
	db "github.com/kai-scheduler/api/usagedb"
)

var _ = Describe("SchedulingShardReconciler", Ordered, func() {
	BeforeAll(func() {
		Expect(kaiv1.AddToScheme(scheme.Scheme)).To(Succeed())
	})

	Context("fake client", func() {
		var (
			fakeClient client.Client
		)
		BeforeEach(func() {
			fakeClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).Build()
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
	})
})

func TestRequestShardsForAuth(t *testing.T) {
	g := NewWithT(t)
	ctx := context.Background()
	g.Expect(kaiv1.AddToScheme(scheme.Scheme)).To(Succeed())
	fakeClient := fake.NewClientBuilder().WithScheme(scheme.Scheme).Build()
	cfg := &kaiv1.Config{ObjectMeta: metav1.ObjectMeta{Name: "kai-config"}, Spec: kaiv1.ConfigSpec{Namespace: "kai-scheduler"}}
	g.Expect(fakeClient.Create(ctx, cfg)).To(Succeed())
	shard := &kaiv1.SchedulingShard{ObjectMeta: metav1.ObjectMeta{Name: "uses-auth"}}
	shard.Spec.UsageDBConfig = &db.UsageDBConfig{Auth: &db.Auth{
		Authorization: &monitoring.SafeAuthorization{Credentials: &core.SecretKeySelector{LocalObjectReference: core.LocalObjectReference{Name: "auth"}}},
		TLS:           &db.TLS{CA: &monitoring.SecretOrConfigMap{ConfigMap: &core.ConfigMapKeySelector{LocalObjectReference: core.LocalObjectReference{Name: "roots"}}}},
	}}
	g.Expect(fakeClient.Create(ctx, shard)).To(Succeed())
	g.Expect(fakeClient.Create(ctx, &kaiv1.SchedulingShard{ObjectMeta: metav1.ObjectMeta{Name: "other"}})).To(Succeed())
	r := NewSchedulingShardReconciler(fakeClient, scheme.Scheme)
	secret := &core.Secret{ObjectMeta: metav1.ObjectMeta{Name: "auth", Namespace: "kai-scheduler"}}
	g.Expect(fakeClient.Create(ctx, secret)).To(Succeed())
	want := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(shard)}
	g.Expect(r.requestShardsForAuth(ctx, secret)).To(ConsistOf(want))
	cm := &core.ConfigMap{ObjectMeta: secret.ObjectMeta}
	g.Expect(r.requestShardsForAuth(ctx, cm)).To(BeEmpty())
	cm.Name = "roots"
	g.Expect(r.requestShardsForAuth(ctx, cm)).To(ConsistOf(want))
	secret.Namespace = "other"
	g.Expect(r.requestShardsForAuth(ctx, secret)).To(BeEmpty())
}
