// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	batchlisters "k8s.io/client-go/listers/batch/v1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	testcontext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd"
	v2 "github.com/kai-scheduler/api/scheduling/v2"
)

func TestScaleJobSlots(t *testing.T) {
	index := cache.NewIndexer(cache.MetaNamespaceKeyFunc, nil)
	c := scaleJobController{
		client: fake.NewClientset(),
		jobs:   batchlisters.NewJobLister(index),
		queue:  workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[podSlot]()),
	}
	defer c.queue.ShutDown()
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "job", UID: "first"}}
	c.addJob(job)
	require.Zero(t, c.queue.Len(), "leave native Jobs to Kubernetes")
	job.Spec.ManagedBy = ptr.To(scaleJobManager)
	require.NoError(t, index.Add(job))
	c.addJob(job)
	require.Equal(t, 1, c.queue.Len(), "default parallelism is one")
	slot, _ := c.queue.Get()
	c.queue.Done(slot)
	require.NoError(t, c.ensurePod(t.Context(), slot))
	require.NoError(t, c.ensurePod(t.Context(), slot), "retry after a lost create response")
	pods := c.client.CoreV1().Pods("ns")
	list, err := pods.List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	pod := list.Items[0]
	require.True(t, metav1.IsControlledBy(&pod, job))
	require.NoError(t, pods.Delete(t.Context(), pod.Name, metav1.DeleteOptions{}))
	c.deletePod(cache.DeletedFinalStateUnknown{Obj: &metav1.PartialObjectMetadata{ObjectMeta: pod.ObjectMeta}})
	require.Equal(t, 1, c.queue.Len())
	deleted, _ := c.queue.Get()
	c.queue.Done(deleted)
	require.Equal(t, slot, deleted)
	require.NoError(t, c.ensurePod(t.Context(), slot))
	require.NoError(t, c.ensurePod(t.Context(), slot), "retry the replacement after a lost create response")
	list, err = pods.List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	replacement := list.Items[0]
	require.NotEqual(t, pod.Name, replacement.Name, "the old BindRequest may still be visible")
	require.True(t, metav1.IsControlledBy(&replacement, job))

	c.deletePod(&metav1.PartialObjectMetadata{ObjectMeta: pod.ObjectMeta})
	require.Zero(t, c.queue.Len(), "ignore a replayed deletion")
	c.addJob(job)
	require.NoError(t, c.ensurePod(t.Context(), slot))
	list, err = pods.List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, list.Items, 1, "a repeated Job event must preserve the current name")
	require.Equal(t, replacement.Name, list.Items[0].Name)

	require.NoError(t, pods.Delete(t.Context(), replacement.Name, metav1.DeleteOptions{}))
	c.deletePod(&metav1.PartialObjectMetadata{ObjectMeta: replacement.ObjectMeta})
	require.Equal(t, 1, c.queue.Len())
	require.NoError(t, index.Delete(job))
	require.NoError(t, c.ensurePod(t.Context(), slot))
	next := job.DeepCopy()
	next.UID = "second"
	require.NoError(t, index.Add(next))
	require.NoError(t, c.ensurePod(t.Context(), slot))
	terminating := job.DeepCopy()
	terminating.DeletionTimestamp = ptr.To(metav1.Now())
	require.NoError(t, index.Update(terminating))
	require.NoError(t, c.ensurePod(t.Context(), slot))
	list, err = pods.List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Empty(t, list.Items, "cleanup and stale events must not resurrect Pods")
	c.deleteJob(cache.DeletedFinalStateUnknown{Obj: job})
	_, found := c.podNames.Load(slot)
	require.False(t, found, "discard slot state when the Job is deleted")
}

// Exercise real API defaulting, the two filtered watches and replacement after eviction.
func TestScaleJobControllerAPI(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("requires Kubernetes 1.34 envtest binaries")
	}
	ctx := t.Context()
	env := &envtest.Environment{}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	raw, err := client.NewWithWatch(cfg, client.Options{})
	require.NoError(t, err)
	stop, err := startScaleJobController(ctx, cfg, "suite")
	require.NoError(t, err)
	t.Cleanup(stop)
	testCtx := &testcontext.TestContext{ControllerClient: scaleJobClient{WithWatch: raw, run: "suite"}}
	queue := &v2.Queue{ObjectMeta: metav1.ObjectMeta{Name: "scale"}}
	namespace := rd.CreateBatchJobObject(queue, SingleGPURequirement).Namespace
	require.NoError(t, raw.Create(ctx, &v1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}))
	batch := map[string]string{distributedJobBatchLabel: "distributed"}
	job, err := submitDistributedJobForKwok(ctx, testCtx, queue, SingleGPURequirement, 3, batch, batch, nil)
	require.NoError(t, err)
	require.Equal(t, scaleJobManager, ptr.Deref(job.Spec.ManagedBy, ""))
	single, err := createJobObjectForKwok(ctx, testCtx, queue, SingleGPURequirement, nil)
	require.NoError(t, err)
	other := rd.CreateBatchJobObject(queue, SingleGPURequirement)
	require.NoError(t, (scaleJobClient{WithWatch: raw, run: "other"}).Create(ctx, other))
	var pods v1.PodList
	require.EventuallyWithT(t, func(check *assert.CollectT) {
		require.NoError(check, raw.List(ctx, &pods, client.InNamespace(namespace)))
		require.Len(check, pods.Items, 4)
	}, 10*time.Second, 50*time.Millisecond)
	counts := map[string]int{}
	for i := range pods.Items {
		pod := &pods.Items[i]
		owner := metav1.GetControllerOf(pod)
		require.NotNil(t, owner)
		require.Equal(t, "Job", owner.Kind)
		require.Equal(t, owner.Name, pod.Labels[rd.JobNameLabel])
		require.Equal(t, string(owner.UID), pod.Labels[batchv1.ControllerUidLabel])
		require.Equal(t, "suite", pod.Labels[scaleRunLabel])
		require.Equal(t, job.Spec.Template.Spec.SchedulerName, pod.Spec.SchedulerName)
		require.Equal(t, job.Spec.Template.Spec.Affinity, pod.Spec.Affinity)
		require.NotContains(t, pod.Finalizers, batchv1.JobTrackingFinalizer)
		if owner.UID == job.UID {
			require.Equal(t, "distributed", pod.Labels[distributedJobBatchLabel])
		}
		counts[owner.Name]++
	}
	require.Equal(t, map[string]int{single.Name: 1, job.Name: 3}, counts)
	// Repeatedly evict one slot of a multi-Pod Job. Its siblings must stay put.
	var victim *v1.Pod
	seen := map[string]bool{}
	for i := range pods.Items {
		pod := &pods.Items[i]
		seen[pod.Name] = true
		if metav1.IsControlledBy(pod, job) {
			victim = pod
		}
	}
	require.NotNil(t, victim)
	for range 2 {
		require.NoError(t, raw.Delete(ctx, victim, client.GracePeriodSeconds(0)))
		var replacement *v1.Pod
		require.EventuallyWithT(t, func(check *assert.CollectT) {
			var current v1.PodList
			replacement = nil
			require.NoError(check, raw.List(ctx, &current, client.InNamespace(namespace)))
			require.Len(check, current.Items, 4)
			for i := range current.Items {
				pod := &current.Items[i]
				require.NotEqual(check, victim.Name, pod.Name)
				if !seen[pod.Name] {
					require.Nil(check, replacement, "only the evicted slot should change")
					require.NotEqual(check, victim.UID, pod.UID)
					require.True(check, metav1.IsControlledBy(pod, job))
					replacement = pod
				}
			}
			require.NotNil(check, replacement)
		}, 10*time.Second, 50*time.Millisecond)
		seen[replacement.Name] = true
		victim = replacement
	}
	updated := &batchv1.Job{}
	require.NoError(t, raw.Get(ctx, client.ObjectKeyFromObject(job), updated))
	require.Equal(t, job.ResourceVersion, updated.ResourceVersion)
	require.Empty(t, updated.Status)
}
