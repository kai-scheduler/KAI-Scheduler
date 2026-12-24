// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package dynamicresources

import (
	"context"
	"errors"
	"github.com/kai-scheduler/api/scheduling/v1alpha2"
	corev1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kt "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
	"testing"
)

func TestSharedClaimBindingOrder(t *testing.T) {
	for _, scenario := range []string{"second-pod-first", "first-pod-fails-second-succeeds-first-retries", "rollback-first-after-second-bound"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			claim := &resourceapi.ResourceClaim{ObjectMeta: metav1.ObjectMeta{Name: "shared", Namespace: "test", UID: "claim-uid"}}
			podA := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "test", UID: "a-uid"}, Spec: corev1.PodSpec{ResourceClaims: []corev1.PodResourceClaim{{Name: "ref", ResourceClaimName: ptr.To("shared")}}}}
			podB := podA.DeepCopy()
			podB.Name = "b"
			podB.UID = "b-uid"
			client := fake.NewClientset(claim, podA, podB)
			plugin := &dynamicResourcesPlugin{client: client, bindTimeout: 5}
			request := &v1alpha2.BindRequest{Spec: v1alpha2.BindRequestSpec{ResourceClaimAllocations: []v1alpha2.ResourceClaimAllocation{{Name: "ref", Allocation: &resourceapi.AllocationResult{Devices: resourceapi.DeviceAllocationResult{Results: []resourceapi.DeviceRequestAllocationResult{{Request: "req", Driver: "example.com", Pool: "node0", Device: "dev0"}}}}}}}}
			bind := func(p *corev1.Pod) error { return plugin.Bind(ctx, p, request.DeepCopy(), nil) }
			if scenario == "first-pod-fails-second-succeeds-first-retries" {
				fail := true
				client.PrependReactor("update", "resourceclaims", func(action kt.Action) (bool, runtime.Object, error) {
					if action.GetSubresource() == "status" && fail {
						fail = false
						return true, nil, errors.New("injected API failure")
					}
					return false, nil, nil
				})
				if err := bind(podA); err == nil {
					t.Fatal("expected injected failure")
				}
				plugin.UnAllocate(ctx, podA, "node0", nil)
			}
			if err := bind(podB); err != nil {
				t.Fatal(err)
			}
			afterB, err := client.ResourceV1().ResourceClaims("test").Get(ctx, "shared", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if afterB.Status.Allocation == nil || len(afterB.Status.ReservedFor) != 1 || afterB.Status.ReservedFor[0].UID != podB.UID {
				t.Fatalf("B must independently persist allocation and own reservation before A: %v", afterB.Status)
			}
			if err := bind(podA); err != nil {
				t.Fatal(err)
			}
			if scenario == "rollback-first-after-second-bound" {
				plugin.UnAllocate(ctx, podA, "node0", nil)
			}
			got, err := client.ResourceV1().ResourceClaims("test").Get(ctx, "shared", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got.Status.Allocation == nil {
				t.Fatal("allocation missing")
			}
			if got.Status.Allocation.Devices.Results[0].Device != "dev0" {
				t.Fatal("allocation changed")
			}
			if len(got.Status.ReservedFor) != 2 {
				t.Fatalf("expected both consumers, got %v", got.Status.ReservedFor)
			}
			t.Log("shared allocation retained with both consumers")
		})
	}
}
