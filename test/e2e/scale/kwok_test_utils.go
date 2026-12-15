// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale

import (
	"context"
	stderrors "errors"
	"fmt"
	"math"
	"net/url"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	batchv1 "k8s.io/api/batch/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	runtimeClient "sigs.k8s.io/controller-runtime/pkg/client"

	testcontext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd/queue"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/testconfig"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/wait"
	v2 "github.com/kai-scheduler/api/scheduling/v2"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

const (
	kwokNodeAnnotationKey = "kwok.x-k8s.io/node"
	kwokNodeAnnotationVal = "fake"
)

var (
	kwokTaint = v1.Taint{
		Key:    kwokNodeAnnotationKey,
		Value:  kwokNodeAnnotationVal,
		Effect: v1.TaintEffectNoSchedule,
	}
)

// A collection delete can partially succeed before etcd throttles writes.
// Only retry operations that are safe to repeat against the remaining objects.
func retryScaleWrite(ctx context.Context, operation func() error) error {
	delay := 250 * time.Millisecond
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := operation()
		if err == nil || attempt == 10 {
			return err
		}
		// An interrupted HTTP request has no API status, even if the server
		// already deleted some of the collection.
		var requestErr *url.Error
		if !stderrors.As(err, &requestErr) && !errors.IsTooManyRequests(err) && !errors.IsServerTimeout(err) &&
			!errors.IsTimeout(err) && !errors.IsServiceUnavailable(err) && !errors.IsInternalError(err) {
			return err
		}
		seconds, _ := errors.SuggestsClientDelay(err)
		backoff := max(delay, time.Duration(seconds)*time.Second)
		GinkgoLogr.Info("Retrying scale write", "attempt", attempt, "backoff", backoff, "error", err)
		sleepOrDone(ctx, backoff)
		delay = min(2*delay, 10*time.Second)
	}
}

func deleteObjectWithRetries(
	ctx context.Context, kubeClient runtimeClient.Client,
	obj runtimeClient.Object, opts ...runtimeClient.DeleteOption) error {
	return retryScaleWrite(ctx, func() error {
		return runtimeClient.IgnoreNotFound(kubeClient.Delete(ctx, obj, opts...))
	})
}

func deleteAllOfWithRetries(
	ctx context.Context, kubeClient runtimeClient.Client,
	obj runtimeClient.Object, opts ...runtimeClient.DeleteAllOfOption,
) error {
	return retryScaleWrite(ctx, func() error {
		return kubeClient.DeleteAllOf(ctx, obj, opts...)
	})
}

func getPodScheduledTime(pod *v1.Pod) (time.Time, error) {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == v1.PodScheduled && condition.Status == v1.ConditionTrue {
			return condition.LastTransitionTime.Time, nil
		}
	}

	return time.Time{}, fmt.Errorf("pod %s is not scheduled", pod.Name)
}

func addKWOKTaintsAndAffinity(podSpec *v1.PodSpec) {
	podSpec.Tolerations = []v1.Toleration{
		{
			Key:    kwokTaint.Key,
			Value:  kwokTaint.Value,
			Effect: v1.TaintEffectNoSchedule,
		},
	}
	podSpec.Affinity = &v1.Affinity{
		NodeAffinity: &v1.NodeAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: &v1.NodeSelector{
				NodeSelectorTerms: []v1.NodeSelectorTerm{
					{
						MatchExpressions: []v1.NodeSelectorRequirement{
							{
								Key:      "type",
								Operator: v1.NodeSelectorOpIn,
								Values:   []string{"kwok"},
							},
						},
					},
				},
			},
		},
	}
}

func cleanupTestQueue(ctx context.Context, testCtx *testcontext.TestContext, queueToClean *v2.Queue) {
	namespace := runtimeClient.InNamespace(queue.GetConnectedNamespaceToQueue(queueToClean))
	labels := runtimeClient.MatchingLabels{"app": "engine-e2e"}
	client := testCtx.ControllerClient
	pollInterval := podsPollIntervalSeconds * time.Second

	// Wait for Jobs to disappear before deleting remaining Pods, so a Job
	// controller cannot replace those Pods while cleanup is in progress.
	Expect(deleteAllOfWithRetries(ctx, client, &batchv1.Job{}, namespace, labels,
		runtimeClient.PropagationPolicy(metav1.DeletePropagationBackground))).To(Succeed())
	Eventually(ctx, func(g Gomega) {
		var jobs batchv1.JobList
		g.Expect(client.List(ctx, &jobs, namespace, labels)).To(Succeed())
		g.Expect(jobs.Items).To(BeEmpty())
	}).WithPolling(pollInterval).Should(Succeed(), "waiting for Jobs in %s to be deleted", namespace)

	Expect(deleteAllOfWithRetries(ctx, client, &v1.Pod{}, namespace, labels)).To(Succeed())
	wait.ForPodsToBeDeleted(ctx, client, namespace, labels)

	Expect(deleteAllOfWithRetries(ctx, client, &v2alpha2.PodGroup{}, namespace, labels)).To(Succeed())
	Eventually(ctx, func(g Gomega) {
		var podGroups v2alpha2.PodGroupList
		g.Expect(client.List(ctx, &podGroups, namespace, labels)).To(Succeed())
		g.Expect(podGroups.Items).To(BeEmpty())
	}).WithPolling(pollInterval).Should(Succeed(), "waiting for PodGroups in %s to be deleted", namespace)
}

func waitForAllJobsToSchedule(
	ctx context.Context, testCtx *testcontext.TestContext,
	testQueue *v2.Queue, expectedNumberOfPods int,
) time.Time {
	queueLabelKey := testconfig.GetConfig().QueueLabelKey
	selector := metav1.LabelSelector{
		MatchLabels: map[string]string{
			queueLabelKey: testQueue.Name,
		},
	}
	wait.ForAtLeastNPodCreation(ctx, testCtx.ControllerClient, selector, expectedNumberOfPods)

	namespace := queue.GetConnectedNamespaceToQueue(testQueue)
	podsList := &v1.PodList{}

	Eventually(func(g Gomega) {
		err := testCtx.ControllerClient.List(ctx, podsList,
			runtimeClient.InNamespace(namespace),
			runtimeClient.MatchingLabels(map[string]string{
				queueLabelKey: testQueue.Name,
			}))
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(len(podsList.Items)).To(Equal(expectedNumberOfPods))

		for _, pod := range podsList.Items {
			if !rd.IsPodScheduled(&pod) {
				GinkgoLogr.Info("Pod is not scheduled", "pod", pod.Name)
			}
			g.Expect(rd.IsPodScheduled(&pod)).To(BeTrue())
		}
	}, maxFlowTimeoutMinutes*time.Minute, podsPollIntervalSeconds*time.Second).Should(Succeed())

	lastScheduledTime, err := getPodScheduledTime(&podsList.Items[0])
	if err != nil {
		Fail(fmt.Sprintf("Expected all pods to be scheduled but pod %s is not scheduled", podsList.Items[0].Name))
	}

	for _, pod := range podsList.Items[1:] {
		scheduledTime, err := getPodScheduledTime(&pod)
		if err != nil {
			Fail(fmt.Sprintf("Expected all pods to be scheduled but pod %s is not scheduled", pod.Name))
		}
		if lastScheduledTime.Before(scheduledTime) {
			lastScheduledTime = scheduledTime
		}
	}

	return lastScheduledTime
}

func deleteJobsFromAllNodes(ctx context.Context, testCtx *testcontext.TestContext, testQueue *v2.Queue, nodes int) {
	// The fill waits for PodScheduled. With fast binding, many of those Pods
	// can still be Pending when we select the five victims on each node.
	pods := waitForFillerLayout(ctx, testCtx, testQueue, nodes, gpusPerNode)
	podsToDeletePerNode := int(math.Floor(math.Min(gpusPerNode, (gpusPerNode/2.0)+1)))
	deletedPerNode := make(map[string]int)
	for i := range pods {
		pod := &pods[i]
		if deletedPerNode[pod.Spec.NodeName] == podsToDeletePerNode {
			continue
		}
		owner := metav1.GetControllerOf(pod)
		Expect(owner).NotTo(BeNil(), "filler pod %s has no controller", pod.Name)
		Expect(owner.Kind).To(Equal("Job"))
		job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: owner.Name, Namespace: pod.Namespace}}
		Expect(deleteObjectWithRetries(ctx, testCtx.ControllerClient, job,
			runtimeClient.PropagationPolicy(metav1.DeletePropagationBackground))).To(Succeed())
		deletedPerNode[pod.Spec.NodeName]++
	}

	// Job deletion is asynchronous. Measure consolidation only after every
	// node has exactly the intended amount of fragmented free capacity.
	waitForFillerLayout(ctx, testCtx, testQueue, nodes, gpusPerNode-podsToDeletePerNode)
}

func waitForFillerLayout(
	ctx context.Context, testCtx *testcontext.TestContext, testQueue *v2.Queue, nodes, perNode int,
) []v1.Pod {
	var pods v1.PodList
	Eventually(func(g Gomega) {
		g.Expect(testCtx.ControllerClient.List(ctx, &pods,
			runtimeClient.InNamespace(queue.GetConnectedNamespaceToQueue(testQueue)),
			runtimeClient.MatchingLabels{testconfig.GetConfig().QueueLabelKey: testQueue.Name},
		)).To(Succeed())
		g.Expect(checkFillerLayout(pods.Items, nodes, perNode)).To(Succeed())
	}, maxFlowTimeoutMinutes*time.Minute, podsPollIntervalSeconds*time.Second).Should(Succeed())
	GinkgoLogr.Info("Verified consolidation layout", "nodes", nodes, "runningPodsPerNode", perNode)
	return pods.Items
}

func checkFillerLayout(pods []v1.Pod, nodes, perNode int) error {
	if len(pods) != nodes*perNode {
		return fmt.Errorf("found %d filler pods, expected %d", len(pods), nodes*perNode)
	}
	counts := make(map[string]int, nodes)
	for i := range pods {
		pod := &pods[i]
		if pod.Spec.NodeName == "" || !rd.IsPodRunning(pod) || pod.DeletionTimestamp != nil {
			return fmt.Errorf("filler pod %s is not running on a node or is terminating", pod.Name)
		}
		counts[pod.Spec.NodeName]++
	}
	if len(counts) != nodes {
		return fmt.Errorf("found filler pods on %d nodes, expected %d", len(counts), nodes)
	}
	for node, count := range counts {
		if count != perNode {
			return fmt.Errorf("node %s has %d filler pods, expected %d", node, count, perNode)
		}
	}
	return nil
}
