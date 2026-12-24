// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package known_types

import (
	"context"
	"fmt"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	vpav1 "k8s.io/autoscaler/vertical-pod-autoscaler/pkg/apis/autoscaling.k8s.io/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kaiv1 "github.com/kai-scheduler/api/kai/v1"
)

func TestGetCurrentVPAState(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{kaiv1.AddToScheme, vpav1.AddToScheme, apiextensionsv1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}

	config := &kaiv1.Config{ObjectMeta: metav1.ObjectMeta{Name: "kai-config", UID: "config-uid"}}
	config.SetGroupVersionKind(kaiv1.GroupVersion.WithKind("Config"))
	controller := true
	owned := &vpav1.VerticalPodAutoscaler{ObjectMeta: metav1.ObjectMeta{
		Name: "scheduler", Namespace: "kai-scheduler",
		OwnerReferences: []metav1.OwnerReference{{
			APIVersion: kaiv1.GroupVersion.String(), Kind: "Config", Name: "kai-config", UID: "config-uid", Controller: &controller,
		}},
	}}
	other := &vpav1.VerticalPodAutoscaler{ObjectMeta: metav1.ObjectMeta{Name: "unrelated", Namespace: "default"}}
	crd := &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: "verticalpodautoscalers.autoscaling.k8s.io"}}

	for _, ownerIndexed := range []bool{true, false} {
		t.Run(fmt.Sprintf("ownerIndexed=%v", ownerIndexed), func(t *testing.T) {
			builder := fake.NewClientBuilder().WithScheme(scheme).WithObjects(crd, config, owned, other)
			if ownerIndexed {
				builder.WithIndex(&vpav1.VerticalPodAutoscaler{}, CollectableOwnerKey, vpaIndexer)
			}

			result, err := getCurrentVPAState(context.Background(), builder.Build(), config, ownerIndexed)
			if err != nil {
				t.Fatalf("getCurrentVPAState: %v", err)
			}
			if len(result) != 1 {
				t.Fatalf("got %d VPAs, want only the one the Config owns: %v", len(result), result)
			}
			for _, obj := range result {
				if obj.GetName() != "scheduler" {
					t.Errorf("got VPA %s, want scheduler", obj.GetName())
				}
			}
		})
	}
}
