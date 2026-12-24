// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package integration_tests

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings"
	"github.com/kai-scheduler/api/constants"
	scheudlingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
)

const (
	namespaceName = "my-ns"
)

var _ = Describe("BindRequestReconciler", Ordered, func() {
	BeforeAll(func() {
		Expect(scheudlingv1alpha2.AddToScheme(scheme.Scheme)).To(Succeed())
	})

	Context("envtest", Ordered, func() {
		var (
			pod = &v1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: namespaceName,
					Name:      "my-pod",
				},
				Spec: v1.PodSpec{
					SchedulerName: "kai-scheduler",
					Containers: []v1.Container{
						{
							Name:  "my-container",
							Image: "my-image",
						},
					},
				},
			}
			namespace = &v1.Namespace{
				ObjectMeta: metav1.ObjectMeta{
					Name: namespaceName,
				},
			}
			node = &v1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "my-node-1",
				},
			}
			bindRequest = &scheudlingv1alpha2.BindRequest{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: namespaceName,
					Name:      "my-bind-request",
				},
				Spec: scheudlingv1alpha2.BindRequestSpec{
					PodName:              pod.Name,
					SelectedNode:         node.Name,
					ReceivedResourceType: common.ReceivedTypeRegular,
					ReceivedGPU:          &scheudlingv1alpha2.ReceivedGPU{Count: 1, Portion: "0"},
				},
			}
		)

		BeforeAll(func() {
			Expect(k8sClient.Create(context.Background(), node)).To(Succeed())
			Expect(k8sClient.Create(context.Background(), namespace)).To(Succeed())
		})

		It("Binds a cpu only pod with bind request", func() {
			Expect(k8sClient.Create(context.Background(), pod)).To(Succeed())
			Expect(wire.Submit(pod, bindRequest.DeepCopy())).To(Succeed())

			Eventually(func(g Gomega) {
				updatedBindRequest, err := wire.Match(pod)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(updatedBindRequest.Spec).To(Equal(bindRequest.Spec))
				g.Expect(updatedBindRequest.Status.Phase).To(Equal(scheudlingv1alpha2.BindRequestPhaseSucceeded))

				updatedPod := &v1.Pod{}
				g.Expect(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(pod), updatedPod)).To(Succeed())
				g.Expect(updatedPod.Spec.NodeName).To(Equal(node.Name))
				g.Expect(updatedPod.Annotations[constants.ReceivedResourceType]).To(Equal(bindRequest.Spec.ReceivedResourceType))
				g.Expect(updatedPod.Annotations[bindings.AllocatedAt]).To(Equal(updatedBindRequest.CreationTimestamp.UTC().Format(time.RFC3339Nano)))

			}, "3s", "20ms").Should(Succeed())
		})

		It("rejects a stale Pod UID, reports failure and accepts a new decision for the live Pod", func() {
			ctx := context.Background()
			live := pod.DeepCopy()
			live.ResourceVersion, live.UID, live.Name = "", "", "retry-pod"
			Expect(k8sClient.Create(ctx, live)).To(Succeed())
			stale := live.DeepCopy()
			stale.UID = "old-uid"
			request := bindRequest.DeepCopy()
			request.Spec.PodName = live.Name
			Expect(wire.Submit(stale, request)).To(Succeed())
			Eventually(func(g Gomega) {
				result, err := wire.Match(stale)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(result.Status.Phase).To(Equal(scheudlingv1alpha2.BindRequestPhaseFailed))
				g.Expect(result.Status.Reason).To(ContainSubstring("no longer applies"))
			}, "3s").Should(Succeed())

			request.Spec.SelectedNode = "missing-node"
			Expect(wire.Submit(live, request)).To(Succeed())
			Eventually(func(g Gomega) {
				result, err := wire.Match(live)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(result.Status.Phase).To(Equal(scheudlingv1alpha2.BindRequestPhaseFailed))
				g.Expect(result.Status.Reason).To(ContainSubstring("missing-node"))
			}, "3s").Should(Succeed())
			current := &v1.Pod{}
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(live), current)).To(Succeed())
			Expect(current.Spec.NodeName).To(BeEmpty())
			request.Spec.SelectedNode = node.Name
			Expect(wire.Submit(live, request)).To(Succeed())
			Eventually(func(g Gomega) {
				result, err := wire.Match(live)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(result.Generation).To(Equal(int64(2)))
				g.Expect(result.Spec).To(Equal(request.Spec))
				g.Expect(result.Status.Phase).To(Equal(scheudlingv1alpha2.BindRequestPhaseSucceeded))
				g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(live), current)).To(Succeed())
				g.Expect(current.Spec.NodeName).To(Equal(node.Name))
			}, "3s").Should(Succeed())
		})

		It("Binds multiple pods with bind request", func() {
			numberOfPods := 10
			pods := make([]*v1.Pod, numberOfPods)
			bindRequests := make([]*scheudlingv1alpha2.BindRequest, numberOfPods)

			for i := 0; i < numberOfPods; i++ {
				newPod := pod.DeepCopy()
				newPod.ResourceVersion = ""
				newPod.UID = ""
				newPod.Name = fmt.Sprintf("%s-%d", pod.Name, i)
				pods[i] = newPod
				Expect(k8sClient.Create(context.Background(), newPod)).To(Succeed())

				newBindRequest := bindRequest.DeepCopy()
				newBindRequest.Name = fmt.Sprintf("%s-%d", bindRequest.Name, i)
				newBindRequest.Spec.PodName = newPod.Name
				bindRequests[i] = newBindRequest
			}

			for i := 0; i < numberOfPods; i++ {
				Expect(wire.Submit(pods[i], bindRequests[i])).To(Succeed())
			}

			Eventually(func(g Gomega) {
				for i := 0; i < numberOfPods; i++ {
					updatedBindRequest, err := wire.Match(pods[i])
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(updatedBindRequest.Spec).To(Equal(bindRequests[i].Spec))
					g.Expect(updatedBindRequest.Status.Phase).To(Equal(scheudlingv1alpha2.BindRequestPhaseSucceeded))

					updatedPod := &v1.Pod{}
					g.Expect(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(pods[i]), updatedPod)).To(Succeed())
					g.Expect(updatedPod.Spec.NodeName).To(Equal(node.Name))
				}
			}, "3s", "20ms").Should(Succeed())
		})

		AfterAll(func() {

			Expect(k8sClient.Delete(context.Background(), pod)).To(Succeed())
			Expect(k8sClient.Delete(context.Background(), node)).To(Succeed())
		})
	})
})
