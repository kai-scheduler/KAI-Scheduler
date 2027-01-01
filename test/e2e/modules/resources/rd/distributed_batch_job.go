// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package rd

import (
	"context"
	"fmt"
	"maps"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
	runtimeClient "sigs.k8s.io/controller-runtime/pkg/client"

	pgconstants "github.com/kai-scheduler/api/podgrouper/constants"
	v2 "github.com/kai-scheduler/api/scheduling/v2"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

const (
	// JobNameLabel is the label the k8s Job controller sets on every pod it creates.
	JobNameLabel = "batch.kubernetes.io/job-name"

	defaultJobWaitTimeout = 30 * time.Second
	podGroupFetchPoll     = 250 * time.Millisecond
)

// DistributedBatchJobOptions configures CreateDistributedBatchJob. Every field is optional
// — pass DistributedBatchJobOptions{} to get a single-pod gang Job with no resource requests.
type DistributedBatchJobOptions struct {
	// WaitTimeout applies separately to PodGroup creation and pod creation in
	// CreateDistributedBatchJob. Defaults to 30 seconds per step.
	WaitTimeout time.Duration
	// Parallelism is the number of pods the Job spawns. nil means 1.
	Parallelism *int32
	// MinMember is the PodGroup MinAvailable. nil means Parallelism (gang).
	//   Gang:    MinMember == Parallelism
	//   Elastic: 1 <= MinMember < Parallelism
	MinMember *int32
	// Resources applied to each pod. Zero value means no requests/limits.
	Resources v1.ResourceRequirements
	// NamePrefix is prepended to the generated Job name.
	NamePrefix string
	// TopologyConstraint is propagated to the auto-created PodGroup via annotations.
	TopologyConstraint *v2alpha2.TopologyConstraint
	// PriorityClassName is set on the pod template; the podgrouper reads it onto the PodGroup.
	PriorityClassName string
	// Preemptibility is set as a Job label; the podgrouper reads it onto the PodGroup.
	Preemptibility v2alpha2.Preemptibility
	// JobLabels are merged into Job labels.
	JobLabels map[string]string
	// ExtraLabels are merged into pod template labels (e.g. for test filtering).
	ExtraLabels map[string]string
	// PodSpecMutator is applied to the pod template spec after defaults are set. Scale
	// tests use this to inject KWOK tolerations/affinity without importing scale into rd.
	PodSpecMutator func(*v1.PodSpec)
	// NonReplacing makes evicted pods stay gone instead of being recreated, while
	// letting surviving pods keep running. Set for partial reclaim/preemption tests:
	// the scheduler deletes some pods and the test asserts the remaining count.
	// Implemented as an Indexed Job with BackoffLimitPerIndex=0, so each evicted
	// pod-index fails without a replacement and without failing the whole Job. A
	// global BackoffLimit=0 would instead mark the Job Failed on the first deletion
	// and terminate the surviving pods too.
	NonReplacing bool
}

// JobResult contains a distributed Job and resources created for it.
type JobResult struct {
	Job      *batchv1.Job
	PodGroup *v2alpha2.PodGroup
	Pods     []*v1.Pod
}

// CreateDistributedBatchJob submits a batch Job annotated with kai.scheduler/batch-min-member
// so the podgrouper produces a single PodGroup with MinAvailable=opts.MinMember. Returns a
// JobResult once the podgrouper creates the PodGroup and the Job spawns its pods.
func CreateDistributedBatchJob(
	ctx context.Context,
	kubeClient runtimeClient.Client,
	jobQueue *v2.Queue,
	opts DistributedBatchJobOptions,
) (*JobResult, error) {
	job, err := SubmitDistributedBatchJob(ctx, kubeClient, jobQueue, opts)
	if err != nil {
		return nil, err
	}

	timeout := opts.WaitTimeout
	if timeout <= 0 {
		timeout = defaultJobWaitTimeout
	}
	return waitForDistributedBatchJob(ctx, kubeClient, job, timeout)
}

// SubmitDistributedBatchJob submits a batch Job annotated with kai.scheduler/batch-min-member.
func SubmitDistributedBatchJob(
	ctx context.Context,
	kubeClient runtimeClient.Client,
	jobQueue *v2.Queue,
	opts DistributedBatchJobOptions,
) (*batchv1.Job, error) {
	parallelism := ptr.Deref(opts.Parallelism, 1)
	minMember := ptr.Deref(opts.MinMember, parallelism)

	job := buildDistributedBatchJob(jobQueue, opts, parallelism, minMember)
	if err := CreateObjectWithRetries(ctx, kubeClient, job); err != nil {
		return nil, fmt.Errorf("create Job: %w", err)
	}

	return job, nil
}

func waitForDistributedBatchJob(
	ctx context.Context,
	kubeClient runtimeClient.Client,
	job *batchv1.Job,
	timeout time.Duration,
) (*JobResult, error) {
	podGroup, err := waitForPodGroup(ctx, kubeClient, job, timeout)
	if err != nil {
		return &JobResult{Job: job}, err
	}

	pods, err := waitForJobPods(ctx, kubeClient, job, ptr.Deref(job.Spec.Parallelism, 1), timeout)
	if err != nil {
		return &JobResult{Job: job, PodGroup: podGroup}, err
	}

	return &JobResult{Job: job, PodGroup: podGroup, Pods: pods}, nil
}

func buildDistributedBatchJob(
	jobQueue *v2.Queue, opts DistributedBatchJobOptions, parallelism, minMember int32,
) *batchv1.Job {
	job := CreateBatchJobObject(jobQueue, opts.Resources)
	job.Name = opts.NamePrefix + job.Name
	job.Spec.Parallelism = ptr.To(parallelism)
	job.Spec.Completions = ptr.To(parallelism)
	if opts.NonReplacing {
		job.Spec.CompletionMode = ptr.To(batchv1.IndexedCompletion)
		job.Spec.BackoffLimitPerIndex = ptr.To(int32(0))
	}

	if job.Annotations == nil {
		job.Annotations = map[string]string{}
	}
	job.Annotations[pgconstants.MinMemberOverrideKey] = fmt.Sprintf("%d", minMember)

	if tc := opts.TopologyConstraint; tc != nil {
		if tc.Topology != "" {
			job.Annotations[pgconstants.TopologyKey] = tc.Topology
		}
		if tc.RequiredTopologyLevel != "" {
			job.Annotations[pgconstants.TopologyRequiredPlacementKey] = tc.RequiredTopologyLevel
		}
		if tc.PreferredTopologyLevel != "" {
			job.Annotations[pgconstants.TopologyPreferredPlacementKey] = tc.PreferredTopologyLevel
		}
	}

	if opts.Preemptibility != "" {
		job.Labels[pgconstants.PreemptibilityLabelKey] = string(opts.Preemptibility)
	}
	maps.Copy(job.Labels, opts.JobLabels)

	if opts.PriorityClassName != "" {
		job.Spec.Template.Spec.PriorityClassName = opts.PriorityClassName
	}

	maps.Copy(job.Spec.Template.ObjectMeta.Labels, opts.ExtraLabels)

	if opts.PodSpecMutator != nil {
		opts.PodSpecMutator(&job.Spec.Template.Spec)
	}

	return job
}

func waitForPodGroup(
	ctx context.Context, kubeClient runtimeClient.Client, job *batchv1.Job, timeout time.Duration,
) (*v2alpha2.PodGroup, error) {
	name := PodGroupNameForJob(job)
	pg := &v2alpha2.PodGroup{}
	key := types.NamespacedName{Namespace: job.Namespace, Name: name}

	err := wait.PollUntilContextTimeout(ctx, podGroupFetchPoll, timeout, true,
		func(ctx context.Context) (bool, error) {
			err := kubeClient.Get(ctx, key, pg)
			if errors.IsNotFound(err) {
				return false, nil
			}
			return err == nil, err
		})
	if err != nil {
		return nil, fmt.Errorf("wait for PodGroup %s: %w", name, err)
	}
	return pg, nil
}

func waitForJobPods(
	ctx context.Context,
	kubeClient runtimeClient.Client,
	job *batchv1.Job,
	expected int32,
	timeout time.Duration,
) ([]*v1.Pod, error) {
	var pods []*v1.Pod
	err := wait.PollUntilContextTimeout(ctx, podGroupFetchPoll, timeout, true,
		func(ctx context.Context) (bool, error) {
			list := &v1.PodList{}
			err := kubeClient.List(ctx, list,
				runtimeClient.InNamespace(job.Namespace),
				runtimeClient.MatchingLabels{JobNameLabel: job.Name},
			)
			if err != nil {
				return false, err
			}
			livePods := make([]*v1.Pod, 0, len(list.Items))
			for i := range list.Items {
				pod := &list.Items[i]
				if pod.DeletionTimestamp != nil {
					continue
				}
				livePods = append(livePods, pod)
			}
			if int32(len(livePods)) < expected {
				return false, nil
			}
			pods = livePods
			return true, nil
		})
	if err != nil {
		return nil, fmt.Errorf("wait for %d pods of Job %s: %w", expected, job.Name, err)
	}
	return pods, nil
}

// PodGroupNameForJob returns the deterministic name the podgrouper uses for a Job-owned PodGroup.
func PodGroupNameForJob(job *batchv1.Job) string {
	return fmt.Sprintf("%s-%s-%s", pgconstants.PodGroupNamePrefix, job.Name, job.UID)
}
