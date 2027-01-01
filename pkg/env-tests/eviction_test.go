// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package env_tests

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/env-tests/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/evictor"
)

var _ = Describe("Pod eviction", func() {
	var (
		kubeClient *kubernetes.Clientset
		pod        *v1.Pod
	)

	BeforeEach(func(ctx context.Context) {
		var err error
		kubeClient, err = kubernetes.NewForConfig(cfg)
		Expect(err).NotTo(HaveOccurred())
		pod = utils.CreatePodObject(metav1.NamespaceDefault, "", v1.ResourceRequirements{})
		pod.GenerateName = "eviction-"
		Expect(ctrlClient.Create(ctx, pod)).To(Succeed())
	})

	expectUntouched := func(ctx context.Context, expected *v1.Pod) {
		GinkgoHelper()
		DeferCleanup(func(ctx context.Context) {
			Expect(client.IgnoreNotFound(ctrlClient.Delete(ctx, expected, client.Preconditions{UID: &expected.UID}))).To(Succeed())
		})
		live := &v1.Pod{}
		Expect(ctrlClient.Get(ctx, client.ObjectKeyFromObject(expected), live)).To(Succeed())
		Expect(live.UID).To(Equal(expected.UID))
		Expect(live.DeletionTimestamp).To(BeNil())
		Expect(live.Status.Conditions).To(Equal(expected.Status.Conditions))
	}

	It("does not mark or delete a Pod when the eviction has no UID", func(ctx context.Context) {
		selected := pod.DeepCopy()
		selected.UID = ""
		err := evictor.New(kubeClient, true).Evict(selected, "preemption")
		expectUntouched(ctx, pod)
		Expect(err).To(MatchError(ContainSubstring("UID")))
	})

	DescribeTable("leaves a same-name replacement Pod untouched", func(ctx context.Context, updateCondition bool) {
		Expect(ctrlClient.Delete(ctx, pod)).To(Succeed())
		replacement := utils.CreatePodObject(pod.Namespace, pod.Name, v1.ResourceRequirements{})
		Expect(ctrlClient.Create(ctx, replacement)).To(Succeed())
		Expect(replacement.UID).NotTo(Equal(pod.UID))

		err := evictor.New(kubeClient, updateCondition).Evict(pod, "preemption")
		expectUntouched(ctx, replacement)
		Expect(apierrors.IsConflict(err) || apierrors.IsInvalid(err)).To(BeTrue(), "unexpected eviction result: %v", err)
	},
		Entry("when deleting directly", false),
		Entry("when marking the Pod for disruption first", true),
	)

	It("marks and deletes the selected Pod even if its resource version has changed", func(ctx context.Context) {
		// Keep the Pod readable after DELETE to inspect the merged conditions.
		updated := pod.DeepCopy()
		updated.Finalizers = []string{"example.org/hold"}
		Expect(ctrlClient.Update(ctx, updated)).To(Succeed())
		updated.Status.Conditions = []v1.PodCondition{{Type: v1.PodReady, Status: v1.ConditionTrue}}
		Expect(ctrlClient.Status().Update(ctx, updated)).To(Succeed())
		Expect(updated.ResourceVersion).NotTo(Equal(pod.ResourceVersion))
		DeferCleanup(func(ctx context.Context) {
			Expect(ctrlClient.Get(ctx, client.ObjectKeyFromObject(pod), updated)).To(Succeed())
			updated.Finalizers = nil
			Expect(ctrlClient.Update(ctx, updated)).To(Succeed())
		})

		Expect(evictor.New(kubeClient, true).Evict(pod, "preemption")).To(Succeed())

		live := &v1.Pod{}
		Expect(ctrlClient.Get(ctx, client.ObjectKeyFromObject(pod), live)).To(Succeed())
		Expect(live.UID).To(Equal(pod.UID))
		Expect(live.DeletionTimestamp).NotTo(BeNil())
		Expect(live.Status.Conditions).To(ContainElement(updated.Status.Conditions[0]))
		Expect(live.Status.Conditions).To(ContainElement(SatisfyAll(
			HaveField("Type", v1.DisruptionTarget),
			HaveField("Status", v1.ConditionTrue),
			HaveField("Reason", v1.PodReasonPreemptionByScheduler),
		)))
		Expect(pod.Status.Conditions).To(BeEmpty())
	})
})
