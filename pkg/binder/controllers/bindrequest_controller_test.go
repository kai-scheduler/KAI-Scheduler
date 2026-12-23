// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package controllers

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"

	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/binding"
	mock_binder "github.com/kai-scheduler/KAI-scheduler/pkg/binder/binding/mock"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/binding/resourcereservation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins"
	mockplugins "github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins/mock"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings/testutil"
)

const (
	resourceReservationNameSpace      = "kai-resource-reservation"
	resourceReservationServiceAccount = resourceReservationNameSpace
	resourceReservationAppLabelValue  = resourceReservationNameSpace
	scalingPodsNamespace              = "kai-scale-adjust"
)

func TestBindRequest(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Binder Controller Suite")
}

var baseRequest *schedulingv1alpha2.BindRequest = &schedulingv1alpha2.BindRequest{
	ObjectMeta: metav1.ObjectMeta{
		Name:      "test",
		Namespace: "default",
	},
	Status: schedulingv1alpha2.BindRequestStatus{
		Phase: schedulingv1alpha2.BindRequestPhasePending,
	},
}

var _ = Describe("BindRequest Controller", func() {
	var (
		fakeClient        client.WithWatch
		reconciler        *BindRequestReconciler
		fakeEventRecorder *record.FakeRecorder
		fakePlugin        *mockplugins.MockPlugin
	)
	BeforeEach(func() {
		testScheme := runtime.NewScheme()
		Expect(v1.AddToScheme(testScheme)).Should(Succeed())
		fakeClient = fake.NewClientBuilder().WithScheme(testScheme).
			WithIndex(&v1.Pod{}, resourcereservation.PodNodeNameIndex, resourcereservation.PodNodeName).
			WithIndex(&v1.Pod{}, resourcereservation.PodGPUGroupIndex, resourcereservation.PodGPUGroups).
			Build()
		fakeEventRecorder = record.NewFakeRecorder(100)

		binderPlugins := plugins.New()
		fakePlugin = mockplugins.NewMockPlugin(gomock.NewController(GinkgoT()))
		binderPlugins.RegisterPlugin(fakePlugin)

		rrs := resourcereservation.NewService(false, fakeClient, "", 40*time.Second,
			resourceReservationNameSpace, resourceReservationServiceAccount, resourceReservationAppLabelValue, scalingPodsNamespace, "",
			nil, nil, nil, false)
		binder := binding.NewBinder(fakeClient, fakeClient, rrs, binderPlugins)
		reconciler = NewBindRequestReconciler(fakeClient, fakeEventRecorder, binder)
	})

	Describe("Reconcile", func() {
		DescribeTable("recovers missing results without losing Pod reports",
			func(writeFailure string, bindingFails, withBackoff bool) {
				ctx, cancel := context.WithCancel(context.Background())
				DeferCleanup(cancel)
				pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "status-pod", Namespace: "default", UID: "status-pod"}}
				node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "status-node"}}
				Expect(fakeClient.Create(ctx, pod)).To(Succeed())
				Expect(fakeClient.Create(ctx, node)).To(Succeed())
				bindRequest := baseRequest.DeepCopy()
				bindRequest.Spec.PodName = pod.Name
				bindRequest.Spec.SelectedNode = node.Name
				if withBackoff {
					bindRequest.Spec.BackoffLimit = ptr.To(int32(3))
				}
				wire := testutil.New()
				wire.StartServer(ctx)
				clientCtx, disconnect := context.WithCancel(ctx)
				DeferCleanup(disconnect)
				go wire.Client.Run(clientCtx)
				Expect(wire.Submit(pod, bindRequest)).To(Succeed())
				Eventually(func(g Gomega) {
					_, err := wire.Match(pod)
					g.Expect(err).NotTo(HaveOccurred())
				}).Should(Succeed())
				var bindErr error
				phase, conditionStatus, eventReason := schedulingv1alpha2.BindRequestPhaseSucceeded, v1.ConditionTrue, "Normal Bound"
				bindCalls := 1
				if bindingFails {
					bindErr = errors.New("temporary binding failure")
					phase, conditionStatus, eventReason = schedulingv1alpha2.BindRequestPhaseFailed, v1.ConditionFalse, "Warning BindingError"
					if writeFailure == "before commit" || withBackoff {
						bindCalls++
					}
				}
				mockBinder := mock_binder.NewMockInterface(gomock.NewController(GinkgoT()))
				mockBinder.EXPECT().Bind(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(ctx context.Context, pod *v1.Pod, node *v1.Node, _ *schedulingv1alpha2.BindRequest) error {
						if bindErr == nil {
							pod.Spec.NodeName = node.Name
							return fakeClient.Update(ctx, pod)
						}
						return bindErr
					}).Times(bindCalls)
				if bindingFails {
					mockBinder.EXPECT().Rollback(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(bindCalls)
				}
				reconciler.binder = mockBinder
				// A worker that exits before publishing its result leaves the original
				// decision to be retried. A lost reply after publication is recovered
				// from the binder by a fresh scheduler without rerunning terminal work.
				process := reconciler.Process(fakeClient, "")
				if writeFailure == "before commit" {
					copy := wire.Server.Get(pod.UID)
					process(ctx, copy)
					Expect(copy.Status.Phase).To(Equal(phase))
					Expect(wire.Server.Get(pod.UID).Status).To(BeZero())
				}
				if writeFailure == "after commit" {
					disconnect()
					Eventually(wire.Client.Ready).Should(BeFalse())
				}
				// Limit this test to the two attempts under examination. Block the retry
				// until the test has observed the first failure on both peers.
				retry := make(chan struct{})
				go wire.Server.Run(ctx, func(ctx context.Context, r *schedulingv1alpha2.BindRequest) time.Duration {
					if r.Status.FailedAttempts > 0 {
						select {
						case <-ctx.Done():
							return 0
						case <-retry:
						}
					}
					delay := process(ctx, r)
					if delay > 0 && r.Status.FailedAttempts == 1 && writeFailure != "before commit" {
						return time.Millisecond
					}
					return 0
				})
				Eventually(func() string { return wire.Server.Get(pod.UID).Status.Phase }).Should(Equal(phase))
				if writeFailure == "after commit" {
					fresh := testutil.Connect(wire.Listener, "")
					wire.Client = fresh
					go fresh.Run(ctx)
					Eventually(fresh.Ready).Should(BeTrue())
				}
				storedPod := &v1.Pod{}
				Expect(fakeClient.Get(ctx, client.ObjectKeyFromObject(pod), storedPod)).To(Succeed())
				Expect(storedPod.Status.Conditions).To(ContainElement(And(HaveField("Type", v1.PodConditionType(podBoundCondition)), HaveField("Status", conditionStatus))))
				Expect(fakeEventRecorder.Events).To(Receive(ContainSubstring(eventReason)))
				Eventually(func(g Gomega) {
					stored, err := wire.Match(pod)
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(stored.Status.Phase).To(Equal(phase))
					if bindingFails && withBackoff {
						g.Expect(stored.Status.FailedAttempts).To(Equal(int32(1)))
					}
				}).Should(Succeed())
				close(retry)
				if bindingFails && withBackoff && writeFailure != "before commit" {
					Eventually(func(g Gomega) {
						stored, err := wire.Match(pod)
						g.Expect(err).NotTo(HaveOccurred())
						g.Expect(stored.Status.FailedAttempts).To(Equal(int32(2)))
						g.Expect(stored.Status.Reason).To(Equal(bindErr.Error()))
					}).Should(Succeed())
				}
				if writeFailure == "before commit" || bindCalls == 2 {
					Expect(fakeEventRecorder.Events).To(Receive(ContainSubstring(eventReason)))
				}
				Expect(fakeEventRecorder.Events).To(BeEmpty())
			},
			Entry("successful binding, worker stopped before publication", "before commit", false, false),
			Entry("failed binding without retry budget, worker stopped before publication", "before commit", true, false),
			Entry("failed binding with retry budget, worker stopped before publication", "before commit", true, true),
			Entry("successful binding, scheduler disconnected before reply", "after commit", false, false),
			Entry("failed binding without retry budget, scheduler disconnected before reply", "after commit", true, false),
			Entry("failed binding with retry budget, scheduler disconnected before reply", "after commit", true, true),
			Entry("successful binding, ordinary reply", "none", false, false),
			Entry("failed binding without retry budget, ordinary reply", "none", true, false),
			Entry("failed binding with retry budget, ordinary reply", "none", true, true),
		)

		var (
			pod = &v1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name: "pod", UID: "pod",
					Namespace: "default",
				},
			}
			node = &v1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node",
				},
			}
		)

		DescribeTable(
			"reconcile single pod",
			func(objects []client.Object, bindRequest *schedulingv1alpha2.BindRequest, expectedError, expectedRequeue, expectBinding bool) {
				for _, object := range objects {
					Expect(fakeClient.Create(context.TODO(), object)).Should(Succeed())
				}

				bindRequest.OwnerReferences = []metav1.OwnerReference{{Kind: "Pod", Name: pod.Name, UID: pod.UID}}
				mockBinder := mock_binder.NewMockInterface(gomock.NewController(GinkgoT()))
				if expectBinding {
					mockBinder.EXPECT().Bind(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
				}
				reconciler.binder = mockBinder

				delay, err := reconciler.attempt(context.TODO(), bindRequest, fakeClient, "")
				if expectedError {
					Expect(err).To(HaveOccurred())
				} else {
					Expect(err).NotTo(HaveOccurred())
				}
				Expect(delay != 0).To(Equal(expectedRequeue))
				for _, obj := range objects {
					if p, ok := obj.(*v1.Pod); ok && p.Spec.NodeName != "" && p.Spec.NodeName != bindRequest.Spec.SelectedNode {
						Expect(fakeEventRecorder.Events).To(BeEmpty())
					}
				}
			},
			Entry(
				"sanity test",
				[]client.Object{pod.DeepCopy(), node.DeepCopy()},
				func() *schedulingv1alpha2.BindRequest {
					bindRequest := baseRequest.DeepCopy()
					bindRequest.Spec.PodName = pod.Name
					bindRequest.Spec.SelectedNode = node.Name
					return bindRequest
				}(),
				false, false, true,
			),
			Entry(
				"no node",
				[]client.Object{pod.DeepCopy()},
				func() *schedulingv1alpha2.BindRequest {
					bindRequest := baseRequest.DeepCopy()
					bindRequest.Spec.PodName = pod.Name
					bindRequest.Spec.SelectedNode = node.Name
					return bindRequest
				}(),
				true, false, false,
			),
			Entry(
				"no pod",
				[]client.Object{node.DeepCopy()},
				func() *schedulingv1alpha2.BindRequest {
					bindRequest := baseRequest.DeepCopy()
					bindRequest.Spec.PodName = pod.Name
					bindRequest.Spec.SelectedNode = node.Name
					return bindRequest
				}(),
				true, false, false,
			),
			Entry(
				"pod already bound to node",
				[]client.Object{
					node.DeepCopy(),
					func() *v1.Pod {
						pod := pod.DeepCopy()
						pod.Spec.NodeName = node.Name
						return pod
					}(),
				},
				func() *schedulingv1alpha2.BindRequest {
					bindRequest := baseRequest.DeepCopy()
					bindRequest.Spec.PodName = pod.Name
					bindRequest.Spec.SelectedNode = node.Name
					bindRequest.Spec.BackoffLimit = ptr.To(int32(1))
					return bindRequest
				}(),
				false, false, false,
			),
			Entry(
				"pod already bound to another node",
				[]client.Object{
					node.DeepCopy(),
					func() *v1.Pod {
						pod := pod.DeepCopy()
						pod.Spec.NodeName = node.Name + "-other"
						return pod
					}(),
				},
				func() *schedulingv1alpha2.BindRequest {
					bindRequest := baseRequest.DeepCopy()
					bindRequest.Spec.PodName = pod.Name
					bindRequest.Spec.SelectedNode = node.Name
					return bindRequest
				}(),
				false, false, false,
			),
			Entry(
				"missing node but backoff limit not reached",
				[]client.Object{
					pod.DeepCopy(),
				},
				func() *schedulingv1alpha2.BindRequest {
					bindRequest := baseRequest.DeepCopy()
					bindRequest.Spec.PodName = pod.Name
					bindRequest.Spec.SelectedNode = node.Name
					bindRequest.Spec.BackoffLimit = ptr.To(int32(1))
					return bindRequest
				}(),
				true, true, false,
			),
			Entry(
				"missing node but backoff limit already reached",
				[]client.Object{
					pod.DeepCopy(),
				},
				func() *schedulingv1alpha2.BindRequest {
					bindRequest := baseRequest.DeepCopy()
					bindRequest.Spec.PodName = pod.Name
					bindRequest.Spec.SelectedNode = node.Name
					bindRequest.Spec.BackoffLimit = ptr.To(int32(2))
					bindRequest.Status.FailedAttempts = int32(2)
					return bindRequest
				}(),
				true, false, false,
			),
		)

		Context("multiple pods", func() {
			It("handles multiple pods concurrently", func() {
				Expect(fakeClient.Create(context.TODO(), node)).Should(Succeed())

				ctx, cancel := context.WithCancel(context.Background())
				DeferCleanup(cancel)
				wire := testutil.New()
				wire.StartServer(ctx)
				go wire.Client.Run(ctx)
				const numberOfPods = 10
				mockBinder := mock_binder.NewMockInterface(gomock.NewController(GinkgoT()))
				mockBinder.EXPECT().Bind(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(numberOfPods)
				reconciler.binder = mockBinder
				var pods []*v1.Pod
				for i := range numberOfPods {
					p := pod.DeepCopy()
					p.Name = fmt.Sprintf("pod-%d", i)
					p.UID = types.UID(p.Name)
					Expect(fakeClient.Create(ctx, p)).To(Succeed())
					pods = append(pods, p)
					request := baseRequest.DeepCopy()
					request.Name = fmt.Sprintf("bind-request-%d", i)
					request.Spec.PodName = p.Name
					request.Spec.SelectedNode = node.Name
					Expect(wire.Submit(p, request)).To(Succeed())
					go wire.Server.Run(ctx, reconciler.Process(fakeClient, ""))
				}
				for i := range pods {
					Eventually(func(g Gomega) {
						updated, err := wire.Match(pods[i])
						g.Expect(err).NotTo(HaveOccurred())
						g.Expect(updated.Status.Phase).To(Equal(schedulingv1alpha2.BindRequestPhaseSucceeded))
					}).Should(Succeed())
					updatedPod := &v1.Pod{}
					Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(pods[i]), updatedPod)).Should(Succeed())

					foundCondition := false
					for _, condition := range updatedPod.Status.Conditions {
						if condition.Type == podBoundCondition {
							Expect(condition.Status).To(Equal(v1.ConditionTrue))
							Expect(condition.Reason).To(Equal("Bound"))
							foundCondition = true
						}
					}
					Expect(foundCondition).To(BeTrue())
				}
			})
		})

		Context("repeated bind failure", func() {
			It("persists consecutive failures and stops binding at the backoff limit", func() {
				ctx := context.Background()
				retryPod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "retry-pod", Namespace: "default", UID: "retry-pod"}}
				retryNode := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "retry-node"}}
				Expect(fakeClient.Create(ctx, retryPod)).To(Succeed())
				Expect(fakeClient.Create(ctx, retryNode)).To(Succeed())

				bindRequest := baseRequest.DeepCopy()
				bindRequest.Spec.PodName = retryPod.Name
				bindRequest.Spec.SelectedNode = retryNode.Name
				bindRequest.Spec.BackoffLimit = ptr.To(int32(2))
				bindRequest.OwnerReferences = []metav1.OwnerReference{{Kind: "Pod", Name: retryPod.Name, UID: retryPod.UID}}

				bindErr := errors.New("temporary binding failure")
				mockBinder := mock_binder.NewMockInterface(gomock.NewController(GinkgoT()))
				mockBinder.EXPECT().Bind(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(bindErr).Times(2)
				mockBinder.EXPECT().Rollback(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil).Times(2)
				reconciler.binder = mockBinder

				for attempt := int32(1); attempt <= 2; attempt++ {
					result, err := reconciler.attempt(ctx, bindRequest, fakeClient, "")
					stored := bindRequest
					Expect(stored.Status.Phase).To(Equal(schedulingv1alpha2.BindRequestPhaseFailed))
					Expect(stored.Status.FailedAttempts).To(Equal(attempt))
					Expect(stored.Status.Reason).To(Equal(bindErr.Error()))
					Expect(err).To(MatchError(bindErr))
					Expect(result).To(Equal((1 << (attempt - 1)) * time.Second))
				}

				result, err := reconciler.attempt(ctx, bindRequest, fakeClient, "")
				Expect(err).NotTo(HaveOccurred())
				Expect(result).To(BeZero())
				Expect(fakeEventRecorder.Events).To(HaveLen(2))
				for range 2 {
					event := <-fakeEventRecorder.Events
					Expect(event).To(ContainSubstring("BindingError"))
					Expect(event).NotTo(ContainSubstring("bound successfully"))
				}
			})

			It("stops retrying after a successful bind without repeating the Bound event", func() {
				ctx := context.Background()
				retryPod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "retry-pod", Namespace: "default", UID: "retry-pod"}}
				retryNode := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "retry-node"}}
				Expect(fakeClient.Create(ctx, retryPod)).To(Succeed())
				Expect(fakeClient.Create(ctx, retryNode)).To(Succeed())

				bindRequest := baseRequest.DeepCopy()
				bindRequest.Spec.PodName = retryPod.Name
				bindRequest.Spec.SelectedNode = retryNode.Name
				bindRequest.Spec.BackoffLimit = ptr.To(int32(2))
				bindRequest.OwnerReferences = []metav1.OwnerReference{{Kind: "Pod", Name: retryPod.Name, UID: retryPod.UID}}

				bindErr := errors.New("temporary binding failure")
				mockBinder := mock_binder.NewMockInterface(gomock.NewController(GinkgoT()))
				gomock.InOrder(
					mockBinder.EXPECT().Bind(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(bindErr),
					mockBinder.EXPECT().Rollback(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil),
					mockBinder.EXPECT().Bind(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil),
				)
				reconciler.binder = mockBinder

				_, err := reconciler.attempt(ctx, bindRequest, fakeClient, "")
				Expect(err).To(MatchError(bindErr))

				result, err := reconciler.attempt(ctx, bindRequest, fakeClient, "")
				Expect(err).NotTo(HaveOccurred())
				Expect(result).To(BeZero())
				stored := bindRequest
				Expect(stored.Status.Phase).To(Equal(schedulingv1alpha2.BindRequestPhaseSucceeded))
				Expect(stored.Status.FailedAttempts).To(Equal(int32(1)))

				result, err = reconciler.attempt(ctx, bindRequest, fakeClient, "")
				Expect(err).NotTo(HaveOccurred())
				Expect(result).To(BeZero())
				Expect(fakeEventRecorder.Events).To(HaveLen(2))
				Expect(<-fakeEventRecorder.Events).To(ContainSubstring("BindingError"))
				Expect(<-fakeEventRecorder.Events).To(ContainSubstring("Normal Bound Pod bound successfully"))
			})

			It("report BindingError num of FailedAttempts 1 in this case) and stop reconciling the bindingrequest", func() {
				repeatFailurePod := &v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name: "repeat-failure-pod", UID: "repeat-failure-pod",
						Namespace: "default",
					},
				}
				repeatFailureNode := &v1.Node{
					ObjectMeta: metav1.ObjectMeta{
						Name: "repeat-failure-node",
					},
				}
				Expect(fakeClient.Create(context.TODO(), repeatFailureNode)).Should(Succeed())
				Expect(fakeClient.Create(context.TODO(), repeatFailurePod)).Should(Succeed())

				bindRequest := baseRequest.DeepCopy()
				bindRequest.Spec.PodName = repeatFailurePod.Name
				bindRequest.Spec.SelectedNode = repeatFailureNode.Name
				bindRequest.OwnerReferences = []metav1.OwnerReference{{Kind: "Pod", Name: repeatFailurePod.Name, UID: repeatFailurePod.UID}}

				mockBinder := mock_binder.NewMockInterface(gomock.NewController(GinkgoT()))
				mockBinder.EXPECT().Bind(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(errors.New("admission webhook denied the request")).Times(1)
				mockBinder.EXPECT().Rollback(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
				reconciler.binder = mockBinder

				// first reconcile: Pending -> Failed, a real phase change
				_, err := reconciler.attempt(context.TODO(), bindRequest, fakeClient, "")
				Expect(err).Should(HaveOccurred())

				// second reconcile on the same, due to the phase being failed and no binding backoffs left, the reconciler returns early without updating the status
				_, err = reconciler.attempt(context.TODO(), bindRequest, fakeClient, "")
				Expect(err).Should(BeNil())

				close(fakeEventRecorder.Events)
				var events []string
				for event := range fakeEventRecorder.Events {
					events = append(events, event)
				}
				Expect(events).To(HaveLen(1))
				for _, event := range events {
					Expect(event).NotTo(ContainSubstring("bound successfully"))
					Expect(event).To(ContainSubstring("BindingError"))
				}
			})
		})
	})

	Describe("binding status", func() {
		Context("no error", func() {
			It("leaves FailedAttempts unchanged", func() {
				bindRequest := baseRequest.DeepCopy()
				bindRequest.Status.FailedAttempts = int32(1)

				recordStatus(bindRequest, nil)
				Expect(bindRequest.Status.FailedAttempts).To(Equal(int32(1)))
			})

			It("Set Phase to Succeeded", func() {
				bindRequest := baseRequest.DeepCopy()

				recordStatus(bindRequest, nil)
				Expect(bindRequest.Status.Phase).To(Equal(schedulingv1alpha2.BindRequestPhaseSucceeded))
			})
		})

		Context("error", func() {
			It("Sets Phase to Failed", func() {
				bindRequest := baseRequest.DeepCopy()

				recordStatus(bindRequest, errors.New("error"))
				Expect(bindRequest.Status.Phase).To(Equal(schedulingv1alpha2.BindRequestPhaseFailed))
			})

			Context("Backoff Limit set", func() {
				It("persists the latest retry failure and returns its error when the phase is unchanged", func() {
					ctx := context.Background()
					pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "default", UID: "pod"}}
					node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node"}}
					Expect(fakeClient.Create(ctx, pod)).To(Succeed())
					Expect(fakeClient.Create(ctx, node)).To(Succeed())
					stored := baseRequest.DeepCopy()
					stored.OwnerReferences = []metav1.OwnerReference{{Kind: "Pod", Name: pod.Name, UID: pod.UID}}
					stored.Spec.PodName = pod.Name
					stored.Spec.SelectedNode = node.Name
					stored.Spec.BackoffLimit = ptr.To(int32(3))
					stored.Status = schedulingv1alpha2.BindRequestStatus{Phase: schedulingv1alpha2.BindRequestPhaseFailed, FailedAttempts: 1, Reason: "first binding failure"}
					bindErr := errors.New("another temporary binding failure")
					mockBinder := mock_binder.NewMockInterface(gomock.NewController(GinkgoT()))
					mockBinder.EXPECT().Bind(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(bindErr)
					mockBinder.EXPECT().Rollback(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
					reconciler.binder = mockBinder
					delay, err := reconciler.attempt(ctx, stored, fakeClient, "")
					Expect(err).To(MatchError(bindErr))
					Expect(delay).To(Equal(2 * time.Second))
					Expect(stored.Status.Phase).To(Equal(schedulingv1alpha2.BindRequestPhaseFailed))
					Expect(stored.Status.FailedAttempts).To(Equal(int32(2)))
					Expect(stored.Status.Reason).To(Equal(bindErr.Error()))
				})

				It("Increments FailedAttempts if less than BackoffLimit", func() {
					bindRequest := baseRequest.DeepCopy()
					bindRequest.Spec.BackoffLimit = ptr.To(int32(5))
					bindRequest.Status.FailedAttempts = int32(0)

					recordStatus(bindRequest, errors.New("error"))
					Expect(bindRequest.Status.FailedAttempts).To(Equal(int32(1)))
				})

				It("Sets delayed requeue if less than BackoffLimit", func() {
					bindRequest := baseRequest.DeepCopy()
					bindRequest.Spec.BackoffLimit = ptr.To(int32(5))
					bindRequest.Status.FailedAttempts = int32(3)

					res := recordStatus(bindRequest, errors.New("error"))

					Expect(bindRequest.Status.FailedAttempts).To(Equal(int32(4)))
					Expect(res).To(Equal((8) * time.Second))
				})
			})
		})

	})
	Describe("updatePodCondition", func() {
		var (
			pod         *v1.Pod
			bindRequest *schedulingv1alpha2.BindRequest
		)
		BeforeEach(func() {
			bindRequest = baseRequest.DeepCopy()
			bindRequest.Spec = schedulingv1alpha2.BindRequestSpec{
				PodName:      "pod-1",
				SelectedNode: "node-1",
			}
			pod = &v1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: bindRequest.Namespace,
					Name:      bindRequest.Spec.PodName,
				},
			}
		})
		Context("success", func() {
			BeforeEach(func() {
				bindRequest.Status.Phase = schedulingv1alpha2.BindRequestPhaseSucceeded
			})

			It("updates pod condition", func() {
				Expect(fakeClient.Create(context.TODO(), pod)).Should(Succeed())

				reconciler.updatePodCondition(context.TODO(), bindRequest, pod)

				updatedPod := &v1.Pod{}
				Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(pod), updatedPod)).Should(Succeed())

				Expect(updatedPod.Status.Conditions).To(HaveLen(1))
				Expect(string(updatedPod.Status.Conditions[0].Type)).To(Equal(podBoundCondition))
				Expect(updatedPod.Status.Conditions[0].Status).To(Equal(v1.ConditionTrue))
				Expect(updatedPod.Status.Conditions[0].Reason).To(Equal("Bound"))
				Expect(updatedPod.Status.Conditions[0].Message).To(Equal("Pod bound successfully to node node-1"))
			})

			It("publishes an event on the pod", func() {
				Expect(fakeClient.Create(context.TODO(), pod)).Should(Succeed())

				reconciler.updatePodCondition(context.TODO(), bindRequest, pod)

				close(fakeEventRecorder.Events)

				Expect(fakeEventRecorder.Events).To(HaveLen(1))
				for event := range fakeEventRecorder.Events {
					Expect(event).To(ContainSubstring("Bound"))
					Expect(event).To(ContainSubstring("Pod bound successfully to node node-1"))
				}
			})
		})

		Context("error", func() {
			var (
				expectedFailMsg string
			)
			BeforeEach(func() {
				bindRequest.Status.Phase = schedulingv1alpha2.BindRequestPhaseFailed
				bindRequest.Status.Reason = "error"
				expectedFailMsg = fmt.Sprintf("Failed to bind pod %s/%s to node %s: error", pod.Namespace, pod.Name, bindRequest.Spec.SelectedNode)
			})

			It("updates pod condition", func() {
				Expect(fakeClient.Create(context.TODO(), pod)).Should(Succeed())

				reconciler.updatePodCondition(context.TODO(), bindRequest, pod)

				updatedPod := &v1.Pod{}
				Expect(fakeClient.Get(context.TODO(), client.ObjectKeyFromObject(pod), updatedPod)).Should(Succeed())

				Expect(updatedPod.Status.Conditions).To(HaveLen(1))
				Expect(string(updatedPod.Status.Conditions[0].Type)).To(Equal(podBoundCondition))
				Expect(updatedPod.Status.Conditions[0].Status).To(Equal(v1.ConditionFalse))
				Expect(updatedPod.Status.Conditions[0].Reason).To(Equal("BindingError"))
				Expect(updatedPod.Status.Conditions[0].Message).To(Equal(expectedFailMsg))
			})

			It("publishes an event on the pod", func() {
				Expect(fakeClient.Create(context.TODO(), pod)).Should(Succeed())

				reconciler.updatePodCondition(context.TODO(), bindRequest, pod)

				close(fakeEventRecorder.Events)

				Expect(fakeEventRecorder.Events).To(HaveLen(1))
				for event := range fakeEventRecorder.Events {
					Expect(event).To(ContainSubstring("BindingError"))
					Expect(event).To(ContainSubstring(expectedFailMsg))
				}
			})
		})
	})
})
