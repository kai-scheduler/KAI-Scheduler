// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package status_updater

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	fakecorev1 "k8s.io/client-go/kubernetes/typed/core/v1/fake"
	faketesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/record"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	kubeaischedfake "github.com/kai-scheduler/api/client/clientset/versioned/fake"
	fakeschedulingv2alpha2 "github.com/kai-scheduler/api/client/clientset/versioned/typed/scheduling/v2alpha2/fake"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

const (
	nodePoolLabelKey = "kai.scheduler/node-pool"
)

func TestIsTerminalUpdateError(t *testing.T) {
	groupResource := schema.GroupResource{Group: "scheduling.run.ai", Resource: "podgroups"}
	terminal := []error{
		apierrors.NewNotFound(groupResource, "pg"),
		apierrors.NewConflict(groupResource, "pg", errors.New("modified")),
		apierrors.NewForbidden(groupResource, "pg", errors.New("denied")),
	}
	for _, err := range terminal {
		if !isTerminalUpdateError(err) {
			t.Fatalf("expected terminal error, got %v", err)
		}
	}
	retryable := []error{
		errors.New("temporary"),
		apierrors.NewTimeoutError("slow", 1),
	}
	for _, err := range retryable {
		if isTerminalUpdateError(err) {
			t.Fatalf("expected retryable error, got %v", err)
		}
	}
}

func TestConcurrency(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Status Updater Concurrency Suite")
}

var _ = Describe("Status Updater Concurrency - large scale: increase queue size", func() {
	var (
		kubeClient        *fake.Clientset
		kubeAiSchedClient *kubeaischedfake.Clientset
		statusUpdater     *defaultStatusUpdater
	)
	BeforeEach(func() {
		kubeClient = fake.NewSimpleClientset()
		kubeAiSchedClient = kubeaischedfake.NewSimpleClientset()
		recorder := record.NewFakeRecorder(100)
		statusUpdater = New(kubeClient, kubeAiSchedClient, recorder, 4, false,
			nodePoolLabelKey)
	})

	It("should increase queue size", func() {
		wg := sync.WaitGroup{}
		signalCh := make(chan struct{})
		kubeClient.CoreV1().(*fakecorev1.FakeCoreV1).PrependReactor("patch", "pods", func(action faketesting.Action) (handled bool, ret runtime.Object, err error) {
			<-signalCh
			wg.Done()
			return true, nil, nil
		})
		stopCh := make(chan struct{})
		statusUpdater.Run(stopCh)
		defer close(stopCh)

		for i := 0; i < 2000; i++ {
			wg.Add(1)
			statusUpdater.updatePodCondition(
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "pod-" + strconv.Itoa(i),
						Namespace: "default",
					},
				},
				&v1.PodCondition{
					Type:   v1.PodScheduled,
					Status: v1.ConditionTrue,
				},
			)
		}

		close(signalCh)
		wg.Wait()
	})

	It("updatePodGroup - No retry after conflict error", func() {
		updateStatusCalls := 0
		patchCalls := 0

		// Set up reactor to return conflict error on UpdateStatus calls
		kubeAiSchedClient.SchedulingV2alpha2().(*fakeschedulingv2alpha2.FakeSchedulingV2alpha2).PrependReactor(
			"update", "podgroups", func(action faketesting.Action) (handled bool, ret runtime.Object, err error) {
				if updateAction, ok := action.(faketesting.UpdateAction); ok {
					if updateAction.GetSubresource() == "status" {
						updateStatusCalls++
						// Return a conflict error to simulate resource version mismatch
						return true, nil, apierrors.NewConflict(
							schema.GroupResource{Group: "scheduling.run.ai", Resource: "podgroups"},
							"test-pg",
							errors.New("the object has been modified; please apply your changes to the latest version"),
						)
					}
				}
				return false, nil, nil
			},
		)

		// Track patch calls separately
		kubeAiSchedClient.SchedulingV2alpha2().(*fakeschedulingv2alpha2.FakeSchedulingV2alpha2).PrependReactor(
			"patch", "podgroups", func(action faketesting.Action) (handled bool, ret runtime.Object, err error) {
				patchCalls++
				return false, nil, nil
			},
		)

		job := &enginev2alpha2.PodGroup{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-pg",
				Namespace: "test-ns",
				UID:       "test-uid",
			},
			Status: enginev2alpha2.PodGroupStatus{
				SchedulingConditions: []enginev2alpha2.SchedulingCondition{
					{
						TransitionID: "1",
						Type:         enginev2alpha2.UnschedulableOnNodePool,
						NodePool:     "test",
						Reason:       "test",
						Message:      "test",
						Status:       v1.ConditionTrue,
					},
				},
			},
		}

		key := statusUpdater.keyForPodGroupPayload(job.Name, job.Namespace, job.UID)
		updateData := &inflightUpdate{
			object:       job,
			patchData:    nil, // No patch data, only status update
			updateStatus: true,
			subResources: nil,
		}

		// Store the inflight update
		statusUpdater.inFlightPodGroups.Store(key, updateData)

		statusUpdater.Run(make(chan struct{}))

		// Call updatePodGroup directly
		ctx := context.Background()
		statusUpdater.updatePodGroup(ctx, key, updateData)

		// Verify UpdateStatus was called once
		Expect(updateStatusCalls).To(Equal(1), "UpdateStatus should be called once")

		// Verify Patch was not called (no patchData provided)
		Expect(patchCalls).To(Equal(0), "Patch should not be called when no patchData is provided")

		// Verify it's not in the applied cache (since the update failed with conflict)
		_, appliedExists := statusUpdater.appliedPodGroupUpdates.Load(key)
		Expect(appliedExists).To(BeFalse(), "Update should not be in applied cache after conflict error")

		// The key behavior: Verify the queue is empty (no retry was queued)
		// When a conflict error occurs, the function returns early without calling pushToUpdateQueue
		select {
		case <-statusUpdater.updateQueueOut:
			Fail("Update queue should be empty - no retry should be queued for conflict errors")
		case <-time.After(100 * time.Millisecond):
			// Expected - queue is empty, meaning no retry was scheduled
		}
	})

	It("updatePodGroup - No retry after NotFound error on a deleted pod group", func() {
		patchCalls := 0

		notFound := func(action faketesting.Action) (handled bool, ret runtime.Object, err error) {
			return true, nil, apierrors.NewNotFound(
				schema.GroupResource{Group: "scheduling.run.ai", Resource: "podgroups"}, "test-pg")
		}
		kubeAiSchedClient.SchedulingV2alpha2().(*fakeschedulingv2alpha2.FakeSchedulingV2alpha2).PrependReactor(
			"update", "podgroups", notFound)
		kubeAiSchedClient.SchedulingV2alpha2().(*fakeschedulingv2alpha2.FakeSchedulingV2alpha2).PrependReactor(
			"patch", "podgroups", func(action faketesting.Action) (handled bool, ret runtime.Object, err error) {
				patchCalls++
				return notFound(action)
			},
		)

		job := &enginev2alpha2.PodGroup{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-pg",
				Namespace: "test-ns",
				UID:       "test-uid",
			},
		}

		key := statusUpdater.keyForPodGroupPayload(job.Name, job.Namespace, job.UID)
		updateData := &inflightUpdate{
			object:       job,
			patchData:    []byte(`[{"op":"add","path":"/metadata/annotations/foo","value":"bar"}]`),
			updateStatus: true,
			subResources: nil,
		}

		statusUpdater.inFlightPodGroups.Store(key, updateData)
		statusUpdater.Run(make(chan struct{}))

		ctx := context.Background()
		statusUpdater.updatePodGroup(ctx, key, updateData)

		Expect(patchCalls).To(Equal(1), "Patch should be attempted once")

		_, inFlightExists := statusUpdater.inFlightPodGroups.Load(key)
		Expect(inFlightExists).To(BeFalse(), "In-flight update should be dropped after NotFound error")
		_, appliedExists := statusUpdater.appliedPodGroupUpdates.Load(key)
		Expect(appliedExists).To(BeFalse(), "Update should not be in applied cache after NotFound error")

		select {
		case <-statusUpdater.updateQueueOut:
			Fail("Update queue should be empty - no retry should be queued for NotFound errors")
		case <-time.After(100 * time.Millisecond):
			// Expected - queue is empty, meaning no retry was scheduled
		}
	})

	It("updatePodGroup - No retry after Forbidden error", func() {
		updateStatusCalls := 0

		kubeAiSchedClient.SchedulingV2alpha2().(*fakeschedulingv2alpha2.FakeSchedulingV2alpha2).PrependReactor(
			"update", "podgroups", func(action faketesting.Action) (handled bool, ret runtime.Object, err error) {
				if updateAction, ok := action.(faketesting.UpdateAction); ok && updateAction.GetSubresource() == "status" {
					updateStatusCalls++
					return true, nil, apierrors.NewForbidden(
						schema.GroupResource{Group: "scheduling.run.ai", Resource: "podgroups"},
						"test-pg",
						errors.New("podgroups is forbidden"),
					)
				}
				return false, nil, nil
			},
		)

		job := &enginev2alpha2.PodGroup{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-pg",
				Namespace: "test-ns",
				UID:       "test-uid",
			},
		}
		key := statusUpdater.keyForPodGroupPayload(job.Name, job.Namespace, job.UID)
		updateData := &inflightUpdate{
			object:       job,
			updateStatus: true,
		}
		statusUpdater.inFlightPodGroups.Store(key, updateData)
		statusUpdater.Run(make(chan struct{}))

		statusUpdater.updatePodGroup(context.Background(), key, updateData)

		Expect(updateStatusCalls).To(Equal(1), "UpdateStatus should be called once")
		_, inFlightExists := statusUpdater.inFlightPodGroups.Load(key)
		Expect(inFlightExists).To(BeFalse(), "In-flight update should be dropped after Forbidden error")
		_, appliedExists := statusUpdater.appliedPodGroupUpdates.Load(key)
		Expect(appliedExists).To(BeFalse(), "Update should not be in applied cache after Forbidden error")

		select {
		case <-statusUpdater.updateQueueOut:
			Fail("Update queue should be empty - no retry should be queued for Forbidden errors")
		case <-time.After(100 * time.Millisecond):
		}
	})

	It("updatePod - Drops in-flight update after Forbidden error and does not retry", func() {
		previousInfraLogger := log.InfraLogger
		previousStatusLogger := log.StatusUpdaterLogger
		defer func() {
			log.InfraLogger = previousInfraLogger
			log.StatusUpdaterLogger = previousStatusLogger
		}()
		Expect(log.InitLoggers(6, false)).To(Succeed())
		patchCalls := 0
		kubeClient.CoreV1().(*fakecorev1.FakeCoreV1).PrependReactor(
			"patch", "pods", func(action faketesting.Action) (handled bool, ret runtime.Object, err error) {
				patchCalls++
				return true, nil, apierrors.NewForbidden(
					schema.GroupResource{Resource: "pods"}, "test-pod", errors.New("pods is forbidden"),
				)
			},
		)

		pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "test-ns",
			UID:       "test-uid",
		}}
		key := statusUpdater.keyForPodLabelsPayload(pod.Name, pod.Namespace, pod.UID)
		updateData := &inflightUpdate{object: pod, patchData: []byte(`{"metadata":{"labels":{"foo":"bar"}}}`)}
		statusUpdater.inFlightPods.Store(key, updateData)

		statusUpdater.updatePod(context.Background(), key, updateData)

		Expect(patchCalls).To(Equal(1), "Patch should be attempted once")
		_, inFlightExists := statusUpdater.inFlightPods.Load(key)
		Expect(inFlightExists).To(BeFalse(), "In-flight update should be dropped after Forbidden error")
	})

	It("updatePodGroup - annotation removal queued after an unapplied add does not fail on the server", func() {
		server := &enginev2alpha2.PodGroup{
			ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "ns", UID: "uid", ResourceVersion: "1"},
		}
		kubeAiSchedClient = kubeaischedfake.NewSimpleClientset(server)
		statusUpdater = New(kubeClient, kubeAiSchedClient, record.NewFakeRecorder(100), 1, false, nodePoolLabelKey)

		// Update A (stale add) is replaced in the in-flight map before reaching the server.
		staleJob := &podgroup_info.PodGroupInfo{PodGroup: server.DeepCopy()}
		staleAt := time.Now()
		staleJob.StalenessInfo.TimeStamp = &staleAt
		patchA, err := statusUpdater.updatePodGroupAnnotations(staleJob)
		Expect(err).NotTo(HaveOccurred())
		key := statusUpdater.keyForPodGroupPayload(server.Name, server.Namespace, server.UID)
		statusUpdater.inFlightPodGroups.Store(key, &inflightUpdate{object: staleJob.PodGroup, patchData: patchA})

		// Next session: the sync overlays A's annotation, and the job is no longer stale (remove).
		live := server.DeepCopy()
		statusUpdater.SyncPodGroupsWithPendingUpdates([]*enginev2alpha2.PodGroup{live})
		job := &podgroup_info.PodGroupInfo{}
		job.SetPodGroup(live)
		job.StalenessInfo.TimeStamp = nil
		patchB, err := statusUpdater.updatePodGroupAnnotations(job)
		Expect(err).NotTo(HaveOccurred())
		Expect(patchB).NotTo(BeNil())
		updateB := &inflightUpdate{object: job.PodGroup, patchData: patchB}
		statusUpdater.inFlightPodGroups.Store(key, updateB)
		statusUpdater.Run(make(chan struct{}))

		statusUpdater.updatePodGroup(context.Background(), key, updateB)

		_, inFlightExists := statusUpdater.inFlightPodGroups.Load(key)
		Expect(inFlightExists).To(BeFalse(), "patch must apply instead of being retried")
		select {
		case <-statusUpdater.updateQueueOut:
			Fail("patch must not be re-queued")
		case <-time.After(100 * time.Millisecond):
		}
	})

	It("updatePod - Drops in-flight update after NotFound error on a deleted pod", func() {
		kubeClient.CoreV1().(*fakecorev1.FakeCoreV1).PrependReactor(
			"patch", "pods", func(action faketesting.Action) (handled bool, ret runtime.Object, err error) {
				return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "test-pod")
			},
		)

		pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "test-ns",
			UID:       "test-uid",
		}}
		key := statusUpdater.keyForPodLabelsPayload(pod.Name, pod.Namespace, pod.UID)
		updateData := &inflightUpdate{object: pod, patchData: []byte(`{"metadata":{"labels":{"foo":"bar"}}}`)}
		statusUpdater.inFlightPods.Store(key, updateData)

		statusUpdater.updatePod(context.Background(), key, updateData)

		_, inFlightExists := statusUpdater.inFlightPods.Load(key)
		Expect(inFlightExists).To(BeFalse(), "In-flight update should be dropped after NotFound error")
	})

	It("updatePod - Retry after transient error", func() {
		patchCalls := 0
		kubeClient.CoreV1().(*fakecorev1.FakeCoreV1).PrependReactor(
			"patch", "pods", func(action faketesting.Action) (handled bool, ret runtime.Object, err error) {
				patchCalls++
				return true, nil, errors.New("transient API server error")
			},
		)

		pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "test-ns",
			UID:       "test-uid",
		}}
		key := statusUpdater.keyForPodStatusPayload(pod.Name, pod.Namespace, pod.UID)
		updateData := &inflightUpdate{
			object:       pod,
			patchData:    []byte(`{"status":{"conditions":[{"type":"PodScheduled","status":"False","reason":"Unschedulable"}]}}`),
			subResources: []string{"status"},
		}
		statusUpdater.inFlightPods.Store(key, updateData)
		stopCh := make(chan struct{})
		defer close(stopCh)
		go statusUpdater.queueBufferWorker(stopCh)

		statusUpdater.updatePod(context.Background(), key, updateData)

		Expect(patchCalls).To(Equal(1), "Patch should be called once")
		Expect(updateData.retries).To(Equal(1))
		_, exists := statusUpdater.inFlightPods.Load(key)
		Expect(exists).To(BeTrue(), "In-flight update should remain after transient error")

		select {
		case payload := <-statusUpdater.updateQueueOut:
			Expect(payload.key).To(Equal(key))
			Expect(payload.objectType).To(Equal(podType))
		case <-time.After(100 * time.Millisecond):
			Fail("Expected retry payload in the update queue after transient error")
		}
	})

	It("updatePod - Stops retrying after maxUpdateRetries", func() {
		var patchCalls atomic.Int32
		kubeClient.CoreV1().(*fakecorev1.FakeCoreV1).PrependReactor(
			"patch", "pods", func(action faketesting.Action) (handled bool, ret runtime.Object, err error) {
				patchCalls.Add(1)
				return true, nil, errors.New("transient API server error")
			},
		)
		stopCh := make(chan struct{})
		statusUpdater.Run(stopCh)
		defer close(stopCh)

		pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "test-ns",
			UID:       "test-uid",
		}}
		key := statusUpdater.keyForPodLabelsPayload(pod.Name, pod.Namespace, pod.UID)
		statusUpdater.pushToUpdateQueue(
			&updatePayload{key: key, objectType: podType},
			&inflightUpdate{object: pod, patchData: []byte(`{"metadata":{"labels":{"foo":"bar"}}}`)},
		)

		Eventually(func() bool {
			_, exists := statusUpdater.inFlightPods.Load(key)
			return exists
		}, time.Second, 5*time.Millisecond).Should(BeFalse(), "In-flight update should be dropped after the retry limit")
		Consistently(patchCalls.Load, 100*time.Millisecond, 10*time.Millisecond).
			Should(BeEquivalentTo(maxUpdateRetries+1), "Patch should be attempted once plus maxUpdateRetries retries")
	})

	It("updatePodGroup - Drops update at the retry limit", func() {
		updateStatusCalls := 0
		kubeAiSchedClient.SchedulingV2alpha2().(*fakeschedulingv2alpha2.FakeSchedulingV2alpha2).PrependReactor(
			"update", "podgroups", func(action faketesting.Action) (handled bool, ret runtime.Object, err error) {
				updateStatusCalls++
				return true, nil, errors.New("transient API server error")
			},
		)

		job := &enginev2alpha2.PodGroup{ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pg",
			Namespace: "test-ns",
			UID:       "test-uid",
		}}
		key := statusUpdater.keyForPodGroupPayload(job.Name, job.Namespace, job.UID)
		updateData := &inflightUpdate{object: job, updateStatus: true, retries: maxUpdateRetries}
		statusUpdater.inFlightPodGroups.Store(key, updateData)
		statusUpdater.Run(make(chan struct{}))

		statusUpdater.updatePodGroup(context.Background(), key, updateData)

		Expect(updateStatusCalls).To(Equal(1), "UpdateStatus should be called once")
		_, inFlightExists := statusUpdater.inFlightPodGroups.Load(key)
		Expect(inFlightExists).To(BeFalse(), "In-flight update should be dropped at the retry limit")
		_, appliedExists := statusUpdater.appliedPodGroupUpdates.Load(key)
		Expect(appliedExists).To(BeFalse(), "Update should not be in applied cache after a failed update")

		select {
		case <-statusUpdater.updateQueueOut:
			Fail("Update queue should be empty - no retry should be queued at the retry limit")
		case <-time.After(100 * time.Millisecond):
		}
	})

	It("updatePod - Retry limit does not drop a newer in-flight update", func() {
		kubeClient.CoreV1().(*fakecorev1.FakeCoreV1).PrependReactor(
			"patch", "pods", func(action faketesting.Action) (handled bool, ret runtime.Object, err error) {
				return true, nil, errors.New("transient API server error")
			},
		)

		pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "test-ns",
			UID:       "test-uid",
		}}
		key := statusUpdater.keyForPodLabelsPayload(pod.Name, pod.Namespace, pod.UID)
		exhausted := &inflightUpdate{object: pod, retries: maxUpdateRetries}
		newer := &inflightUpdate{object: pod}
		statusUpdater.inFlightPods.Store(key, newer)

		statusUpdater.updatePod(context.Background(), key, exhausted)

		stored, exists := statusUpdater.inFlightPods.Load(key)
		Expect(exists).To(BeTrue(), "Newer in-flight update should be kept")
		Expect(stored).To(BeIdenticalTo(newer))
	})

	Context("updatePodGroup - status patch", func() {
		var (
			snapshot   *enginev2alpha2.PodGroup
			updateData *inflightUpdate
			key        updatePayloadKey
		)

		BeforeEach(func() {
			stored := &enginev2alpha2.PodGroup{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-pg",
					Namespace: "test-ns",
					UID:       "test-uid",
					Labels:    map[string]string{nodePoolLabelKey: "pool-a"},
				},
				Status: enginev2alpha2.PodGroupStatus{
					ResourcesStatus: enginev2alpha2.PodGroupResourcesStatus{
						Allocated: v1.ResourceList{v1.ResourceCPU: resource.MustParse("1")},
					},
				},
			}
			_, err := kubeAiSchedClient.SchedulingV2alpha2().PodGroups(stored.Namespace).Create(
				context.Background(), stored, metav1.CreateOptions{})
			Expect(err).To(Succeed())

			snapshot = stored.DeepCopy()
			oldStatus := snapshot.Status
			Expect(setPodGroupSchedulingCondition(snapshot, &enginev2alpha2.SchedulingCondition{
				Type:     enginev2alpha2.UnschedulableOnNodePool,
				NodePool: "pool-a",
				Reason:   "test",
				Message:  "test",
				Status:   v1.ConditionTrue,
			})).To(BeTrue())
			statusPatch, err := getPodGroupStatusPatch(snapshot, oldStatus, nodePoolLabelKey)
			Expect(err).To(Succeed())

			key = statusUpdater.keyForPodGroupPayload(snapshot.Name, snapshot.Namespace, snapshot.UID)
			updateData = &inflightUpdate{object: snapshot, updateStatus: true, statusPatch: statusPatch}
			statusUpdater.inFlightPodGroups.Store(key, updateData)
		})

		It("keeps a status write made after the snapshot", func() {
			podGroups := kubeAiSchedClient.SchedulingV2alpha2().PodGroups(snapshot.Namespace)
			live, err := podGroups.Get(context.Background(), snapshot.Name, metav1.GetOptions{})
			Expect(err).To(Succeed())
			live.Status.ResourcesStatus.Allocated = v1.ResourceList{v1.ResourceCPU: resource.MustParse("2")}
			_, err = podGroups.UpdateStatus(context.Background(), live, metav1.UpdateOptions{})
			Expect(err).To(Succeed())

			statusUpdater.updatePodGroup(context.Background(), key, updateData)

			updated, err := podGroups.Get(context.Background(), snapshot.Name, metav1.GetOptions{})
			Expect(err).To(Succeed())
			Expect(updated.Status.SchedulingConditions).To(HaveLen(1))
			Expect(updated.Status.SchedulingConditions[0].NodePool).To(Equal("pool-a"))
			Expect(updated.Status.ResourcesStatus.Allocated[v1.ResourceCPU]).To(Equal(resource.MustParse("2")))
			_, appliedExists := statusUpdater.appliedPodGroupUpdates.Load(key)
			Expect(appliedExists).To(BeTrue())
		})

		It("falls back to update when the patch test fails", func() {
			updateStatusCalls := 0
			kubeAiSchedClient.SchedulingV2alpha2().(*fakeschedulingv2alpha2.FakeSchedulingV2alpha2).PrependReactor(
				"patch", "podgroups", func(action faketesting.Action) (handled bool, ret runtime.Object, err error) {
					return true, nil, apierrors.NewGenericServerResponse(http.StatusUnprocessableEntity, "patch",
						schema.GroupResource{Group: "scheduling.run.ai", Resource: "podgroups"}, "test-pg",
						"testing value /status/schedulingConditions failed", 0, false)
				},
			)
			kubeAiSchedClient.SchedulingV2alpha2().(*fakeschedulingv2alpha2.FakeSchedulingV2alpha2).PrependReactor(
				"update", "podgroups", func(action faketesting.Action) (handled bool, ret runtime.Object, err error) {
					updateStatusCalls++
					return true, nil, apierrors.NewConflict(
						schema.GroupResource{Group: "scheduling.run.ai", Resource: "podgroups"}, "test-pg",
						errors.New("the object has been modified"))
				},
			)

			statusUpdater.updatePodGroup(context.Background(), key, updateData)

			Expect(updateStatusCalls).To(Equal(1))
			_, inFlightExists := statusUpdater.inFlightPodGroups.Load(key)
			Expect(inFlightExists).To(BeFalse())
			_, appliedExists := statusUpdater.appliedPodGroupUpdates.Load(key)
			Expect(appliedExists).To(BeFalse())
		})
	})
})
