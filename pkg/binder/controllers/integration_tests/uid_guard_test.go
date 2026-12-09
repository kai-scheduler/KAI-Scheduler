// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package integration_tests

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

var _ = Describe("UID guarded effects", func() {
	var namespace *v1.Namespace
	var original, replacement *v1.Pod
	var kubeClient kubernetes.Interface
	var ctx context.Context

	BeforeEach(func() {
		ctx = context.Background()
		kubeClient = kubernetes.NewForConfigOrDie(cfg)
		namespace = &v1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "uid-guard-"}}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, namespace))).To(Succeed()) })
		original = &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: namespace.Name},
			Spec:       v1.PodSpec{SchedulerName: "kai-scheduler", Containers: []v1.Container{{Name: "worker", Image: "test-image"}}},
		}
		Expect(k8sClient.Create(ctx, original)).To(Succeed())
		Expect(kubeClient.CoreV1().Pods(namespace.Name).Delete(ctx, original.Name,
			metav1.DeleteOptions{GracePeriodSeconds: ptr.To[int64](0)})).To(Succeed())
		Eventually(func() bool {
			_, err := kubeClient.CoreV1().Pods(namespace.Name).Get(ctx, original.Name, metav1.GetOptions{})
			return apierrors.IsNotFound(err)
		}, "5s", "20ms").Should(BeTrue())
		replacement = &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: original.Name, Namespace: namespace.Name}, Spec: original.Spec}
		Expect(k8sClient.Create(ctx, replacement)).To(Succeed())
		Expect(replacement.UID).NotTo(Equal(original.UID))
		DeferCleanup(func() {
			Expect(client.IgnoreNotFound(kubeClient.CoreV1().Pods(namespace.Name).Delete(ctx, replacement.Name,
				metav1.DeleteOptions{GracePeriodSeconds: ptr.To[int64](0)}))).To(Succeed())
		})
	})

	It("rejects stale UID label and status patches while allowing the current UID", func() {
		for _, status := range []bool{false, true} {
			var subresources []string
			payload := func(uid types.UID) []byte {
				return []byte(fmt.Sprintf(`{"metadata":{"uid":%q,"labels":{"placement":"node0"}}}`, uid))
			}
			if status {
				subresources = []string{"status"}
				payload = func(uid types.UID) []byte {
					return []byte(fmt.Sprintf(`{"metadata":{"uid":%q},"status":{"conditions":[{"type":"PodScheduled","status":"True","reason":"UIDGuardTest"}]}}`, uid))
				}
			}
			_, err := kubeClient.CoreV1().Pods(namespace.Name).Patch(ctx, replacement.Name,
				types.StrategicMergePatchType, payload(original.UID), metav1.PatchOptions{}, subresources...)
			Expect(err).To(HaveOccurred())
			Expect(apierrors.IsConflict(err) || apierrors.IsInvalid(err)).To(BeTrue(), "unexpected UID rejection: %v", err)
			unchanged, err := kubeClient.CoreV1().Pods(namespace.Name).Get(ctx, replacement.Name, metav1.GetOptions{})
			Expect(err).NotTo(HaveOccurred())
			if status {
				Expect(unchanged.Status.Conditions).To(BeEmpty())
			} else {
				Expect(unchanged.Labels).To(BeEmpty())
			}
			_, err = kubeClient.CoreV1().Pods(namespace.Name).Patch(ctx, replacement.Name,
				types.StrategicMergePatchType, payload(replacement.UID), metav1.PatchOptions{}, subresources...)
			Expect(err).NotTo(HaveOccurred())
		}
		updated, err := kubeClient.CoreV1().Pods(namespace.Name).Get(ctx, replacement.Name, metav1.GetOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(updated.UID).To(Equal(replacement.UID))
		Expect(updated.Labels).To(HaveKeyWithValue("placement", "node0"))
		Expect(updated.Status.Conditions).To(ContainElement(And(HaveField("Type", v1.PodScheduled), HaveField("Reason", "UIDGuardTest"))))
	})

	It("rejects deleting a same-name replacement using the original UID", func() {
		err := kubeClient.CoreV1().Pods(namespace.Name).Delete(ctx, replacement.Name,
			metav1.DeleteOptions{GracePeriodSeconds: ptr.To[int64](0), Preconditions: &metav1.Preconditions{UID: &original.UID}})
		Expect(apierrors.IsConflict(err)).To(BeTrue(), "unexpected UID Delete rejection: %v", err)
		unchanged, err := kubeClient.CoreV1().Pods(namespace.Name).Get(ctx, replacement.Name, metav1.GetOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(unchanged.UID).To(Equal(replacement.UID))
		Expect(unchanged.DeletionTimestamp).To(BeNil())
	})

	It("marks a stale-owner BindRequest terminal without touching its replacement Pod", func() {
		request := &schedulingv1alpha2.BindRequest{
			ObjectMeta: metav1.ObjectMeta{Name: "stale-request", Namespace: namespace.Name,
				OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "Pod", Name: original.Name, UID: original.UID}}},
			Spec: schedulingv1alpha2.BindRequestSpec{PodName: original.Name, SelectedNode: "missing-node",
				ReceivedResourceType: common.ReceivedTypeRegular, ReceivedGPU: &schedulingv1alpha2.ReceivedGPU{Count: 1, Portion: "0"},
				BackoffLimit: ptr.To[int32](5)},
		}
		Expect(k8sClient.Create(ctx, request)).To(Succeed())
		DeferCleanup(func() { Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, request))).To(Succeed()) })
		Eventually(func(g Gomega) {
			updated := &schedulingv1alpha2.BindRequest{}
			g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(request), updated)).To(Succeed())
			g.Expect(updated.Status.Phase).To(Equal(schedulingv1alpha2.BindRequestPhaseFailed))
			g.Expect(updated.Status.FailedAttempts).To(Equal(int32(5)))
			g.Expect(updated.Status.Reason).To(ContainSubstring("UID"))
		}, "5s", "20ms").Should(Succeed())
		unchanged, err := kubeClient.CoreV1().Pods(namespace.Name).Get(ctx, replacement.Name, metav1.GetOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(unchanged.UID).To(Equal(replacement.UID))
		Expect(unchanged.Spec.NodeName).To(BeEmpty())
		Expect(unchanged.Status.Conditions).To(BeEmpty())
	})
})
