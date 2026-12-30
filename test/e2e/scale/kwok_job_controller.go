// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	batchinformers "k8s.io/client-go/informers/batch/v1"
	"k8s.io/client-go/kubernetes"
	batchlisters "k8s.io/client-go/listers/batch/v1"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/metadata/metadatainformer"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/klog/v2"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd"
)

const (
	scaleJobManager = "kai.scheduler/kwok-jobs"
	scaleRunLabel   = "kai.scheduler/kwok-run"
)

// Only Jobs submitted through the scale runner use the local controller.
// The runner Job itself, real-node fillers and direct Pods stay untouched.
type scaleJobClient struct {
	client.WithWatch
	run string
}

func (c scaleJobClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	job, ok := obj.(*batchv1.Job)
	if !ok || job.Labels[rd.BatchJobAppLabel] == "" || job.Spec.Template.Labels[rd.BatchJobAppLabel] == "" ||
		ptr.Deref(job.Spec.ManagedBy, scaleJobManager) != scaleJobManager {
		return c.WithWatch.Create(ctx, obj, opts...)
	}
	job.Spec.ManagedBy = ptr.To(scaleJobManager)
	job.Labels[scaleRunLabel] = c.run
	job.Spec.Template.Labels[scaleRunLabel] = c.run
	if err := c.WithWatch.Create(ctx, job, opts...); apierrors.IsAlreadyExists(err) {
		// Recover the server-assigned UID after a lost Job create response.
		if err := c.Get(ctx, client.ObjectKeyFromObject(job), job); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if ptr.Deref(job.Spec.ManagedBy, "") != scaleJobManager || job.Labels[scaleRunLabel] != c.run {
		return fmt.Errorf("Job %s/%s is not managed by this scale run, check spec.managedBy support", job.Namespace, job.Name)
	}
	return nil
}

// Each scale Job has fixed parallelism and a long-lived Pod per slot.
// The queue key stays stable across replacements so only one worker owns a slot.
type podSlot struct {
	namespace, job string
	uid            types.UID
	index          int32
}

type scaleJobController struct {
	client kubernetes.Interface
	jobs   batchlisters.JobLister
	queue  workqueue.TypedRateLimitingInterface[podSlot]

	// Keep the same name for retries of a POST, including after a lost response.
	// Only the deletion of the current Pod advances its slot to a fresh name.
	podNames sync.Map // podSlot -> string
	nextID   atomic.Uint64
}

func startScaleJobController(ctx context.Context, config *rest.Config, run string) (func(), error) {
	// Separate the controller's Pod traffic from the runner's Job submission budget.
	cfg := rest.CopyConfig(config)
	cfg.QPS, cfg.Burst = 200, 300
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	meta, err := metadata.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	filter := func(opts *metav1.ListOptions) { opts.LabelSelector = scaleRunLabel + "=" + run }
	jobs := batchinformers.NewFilteredJobInformer(cs, metav1.NamespaceAll, 0, nil, filter)
	// Only deletion matters for reclaim. Pod status never feeds back into Job status.
	pods := metadatainformer.NewFilteredMetadataInformer(meta, v1.SchemeGroupVersion.WithResource("pods"),
		metav1.NamespaceAll, 0, nil, filter).Informer()
	c := &scaleJobController{
		client: cs,
		jobs:   batchlisters.NewJobLister(jobs.GetIndexer()),
		queue:  workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[podSlot]()),
	}
	if _, err = jobs.AddEventHandler(cache.ResourceEventHandlerFuncs{AddFunc: c.addJob, DeleteFunc: c.deleteJob}); err != nil {
		c.queue.ShutDown()
		return nil, err
	}
	if _, err = pods.AddEventHandler(cache.ResourceEventHandlerFuncs{DeleteFunc: c.deletePod}); err != nil {
		c.queue.ShutDown()
		return nil, err
	}

	// BeforeAll's context expires before the first spec. DeferCleanup stops the workers.
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var wg sync.WaitGroup
	stop := func() {
		cancel()
		c.queue.ShutDown()
		wg.Wait()
	}
	wg.Go(func() { jobs.RunWithContext(lifetime) })
	wg.Go(func() { pods.RunWithContext(lifetime) })
	startup, done := context.WithTimeout(ctx, time.Minute)
	defer done()
	if !cache.WaitForCacheSync(startup.Done(), jobs.HasSynced, pods.HasSynced) {
		stop()
		return nil, fmt.Errorf("sync scale Job and Pod caches: %w", startup.Err())
	}
	for range 32 {
		wg.Go(func() { c.worker(lifetime) })
	}
	return stop, nil
}

func (c *scaleJobController) addJob(obj any) {
	job := obj.(*batchv1.Job)
	if ptr.Deref(job.Spec.ManagedBy, "") != scaleJobManager || job.DeletionTimestamp != nil {
		return
	}
	for i := range ptr.Deref(job.Spec.Parallelism, 1) {
		slot := podSlot{job.Namespace, job.Name, job.UID, i}
		if _, loaded := c.podNames.LoadOrStore(slot, c.newPodName(slot)); !loaded {
			c.queue.Add(slot)
		}
	}
}

func (c *scaleJobController) newPodName(slot podSlot) string {
	return fmt.Sprintf("%s-%d-%d", slot.job, slot.index, c.nextID.Add(1))
}

func (c *scaleJobController) deleteJob(obj any) {
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = tombstone.Obj
	}
	job, ok := obj.(*batchv1.Job)
	if !ok {
		return
	}
	for i := range ptr.Deref(job.Spec.Parallelism, 1) {
		c.podNames.Delete(podSlot{job.Namespace, job.Name, job.UID, i})
	}
}

func (c *scaleJobController) deletePod(obj any) {
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = tombstone.Obj
	}
	pod, ok := obj.(*metav1.PartialObjectMetadata)
	if !ok {
		return
	}
	owner := metav1.GetControllerOf(pod)
	if owner == nil || owner.Kind != "Job" || owner.APIVersion != "batch/v1" {
		return
	}
	if trace := currentReclaim.Load(); trace != nil {
		trace.observe("controller_deleted", time.Now())
	}
	suffix, found := strings.CutPrefix(pod.Name, owner.Name+"-")
	if !found {
		return
	}
	indexText, _, _ := strings.Cut(suffix, "-")
	index, err := strconv.ParseInt(indexText, 10, 32)
	if err != nil || index < 0 {
		return
	}
	slot := podSlot{pod.Namespace, owner.Name, owner.UID, int32(index)}
	// The previous Pod's BindRequest can outlive the Pod. Reusing its name
	// would make the scheduler charge the replacement to the old node.
	if c.podNames.CompareAndSwap(slot, pod.Name, c.newPodName(slot)) {
		c.queue.Add(slot)
	}
}

func (c *scaleJobController) worker(ctx context.Context) {
	for {
		slot, shutdown := c.queue.Get()
		if shutdown || ctx.Err() != nil {
			return
		}
		if err := c.ensurePod(ctx, slot); err != nil && ctx.Err() == nil {
			klog.ErrorS(err, "Creating scale Pod", "job", slot.job, "slot", slot.index)
			c.queue.AddRateLimited(slot)
		} else {
			c.queue.Forget(slot)
		}
		c.queue.Done(slot)
	}
}

func (c *scaleJobController) ensurePod(ctx context.Context, slot podSlot) error {
	job, err := c.jobs.Jobs(slot.namespace).Get(slot.job)
	if err != nil {
		return client.IgnoreNotFound(err)
	}
	// A deletion from a previous Job must never create a Pod for a new owner.
	if job.UID != slot.uid || job.DeletionTimestamp != nil || ptr.Deref(job.Spec.ManagedBy, "") != scaleJobManager ||
		slot.index >= ptr.Deref(job.Spec.Parallelism, 1) {
		return nil
	}
	name, ok := c.podNames.Load(slot)
	if !ok {
		return nil
	}
	template := job.Spec.Template.DeepCopy()
	ref := metav1.NewControllerRef(job, batchv1.SchemeGroupVersion.WithKind("Job"))
	ref.BlockOwnerDeletion = nil
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:            name.(string),
			Namespace:       job.Namespace,
			Labels:          template.Labels,
			Annotations:     template.Annotations,
			OwnerReferences: []metav1.OwnerReference{*ref},
		},
		Spec: template.Spec,
	}
	pods := c.client.CoreV1().Pods(job.Namespace)
	_, err = pods.Create(ctx, pod, metav1.CreateOptions{})
	if trace := currentReclaim.Load(); trace != nil && err == nil {
		trace.observe("controller_created", time.Now())
	}
	if apierrors.IsAlreadyExists(err) {
		current, getErr := pods.Get(ctx, pod.Name, metav1.GetOptions{})
		if getErr != nil {
			return getErr
		}
		if metav1.IsControlledBy(current, job) {
			return nil
		}
	}
	return err
}
