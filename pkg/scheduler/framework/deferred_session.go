// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"reflect"
	"slices"
	"sort"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

type actionJournal struct {
	opening                map[common_info.PodID]openingPodState
	initial                map[common_info.PodID]*podBaseline
	initialStartTimestamps map[common_info.PodGroupID]*time.Time
	effects                map[common_info.PodID]*sessionAction
	order                  []common_info.PodID
	closed                 bool
	nextSequence           int
	nextBatch              int
	startBatches           map[int]common_info.PodGroupID
}

type openingPodState struct {
	status         pod_status.PodStatus
	hasBindRequest bool
}

type podBaseline struct {
	taskState
	acceptedGPU       resource_info.GpuResourceRequirement
	acceptedResources resource_info.ResourceVector
	receivedType      pod_info.ResourceReceivedType
	extendedClaim     *pod_info.ExtendedResourceClaim
}

type sessionAction struct {
	kind          string
	actionName    string
	sequence      int
	batch         int
	plannedAt     time.Time
	task          *pod_info.PodInfo
	request       *schedulingv1alpha2.BindRequest
	message       string
	metadata      eviction_info.EvictionMetadata
	previous      *sessionAction
	previousState *taskState
}

func freezeTask(task *pod_info.PodInfo) *pod_info.PodInfo {
	clone := task.Clone()
	clone.Pod = task.Pod.DeepCopy()
	clone.FractionalGpuGroups = cloneFractionalGpuGroups(task.FractionalGpuGroups)
	clone.ExtendedResourceClaim = copyExtendedClaim(task.ExtendedResourceClaim)
	if task.BindRequest != nil {
		clone.BindRequest = bindrequest_info.NewBindRequestInfo(task.BindRequest.BindRequest.DeepCopy())
	}
	return clone
}

func copyExtendedClaim(claim *pod_info.ExtendedResourceClaim) *pod_info.ExtendedResourceClaim {
	if claim == nil {
		return nil
	}
	return &pod_info.ExtendedResourceClaim{UID: claim.UID, Allocation: claim.Allocation.DeepCopy()}
}

// CapturePlacementBaseline saves the original state before planning changes a task.
func (ssn *Session) CapturePlacementBaseline(task *pod_info.PodInfo) {
	if ssn.ClusterInfo == nil {
		return
	}
	ssn.initActionJournal()
	opening, exists := ssn.actionJournal.opening[task.UID]
	if !exists || task.IsResizeStandIn || ssn.actionJournal.initial[task.UID] != nil {
		return
	}
	state := captureTaskState(task)
	state.status = opening.status
	ssn.actionJournal.initial[task.UID] = &podBaseline{
		taskState:         *state,
		acceptedGPU:       *task.AcceptedGpuRequirement.Clone(),
		acceptedResources: slices.Clone(task.AcceptedResourceVector),
		receivedType:      task.ResourceReceivedType,
		extendedClaim:     copyExtendedClaim(task.ExtendedResourceClaim),
	}
}

// SetOpeningNUMAPlacement updates a baseline captured before the NUMA opening hook.
func (ssn *Session) SetOpeningNUMAPlacement(task *pod_info.PodInfo) {
	if ssn.actionJournal == nil {
		return
	}
	if initial := ssn.actionJournal.initial[task.UID]; initial != nil && initial.nodeName == task.NodeName {
		initial.numaPlacement = task.NUMAPlacement.Clone()
	}
}

func (ssn *Session) initActionJournal() {
	if ssn.actionJournal != nil {
		return
	}
	ssn.actionJournal = &actionJournal{opening: map[common_info.PodID]openingPodState{}, initial: map[common_info.PodID]*podBaseline{}, effects: map[common_info.PodID]*sessionAction{}}
	ssn.actionJournal.initialStartTimestamps = map[common_info.PodGroupID]*time.Time{}
	ssn.actionJournal.startBatches = map[int]common_info.PodGroupID{}
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		ssn.actionJournal.initialStartTimestamps[job.UID] = nil
		if job.LastStartTimestamp != nil {
			stamp := *job.LastStartTimestamp
			ssn.actionJournal.initialStartTimestamps[job.UID] = &stamp
		}
		for id, task := range job.GetAllPodsMap() {
			key := bindrequest_info.NewKey(task.Namespace, task.Name)
			ssn.actionJournal.opening[id] = openingPodState{
				status:         task.Status,
				hasBindRequest: task.BindRequest != nil || ssn.ClusterInfo.BindRequests[key] != nil,
			}
		}
	}
}

func (ssn *Session) isCancellable(task *pod_info.PodInfo) bool {
	opening, exists := ssn.actionJournal.opening[task.UID]
	return exists && opening.status == pod_status.Pending && !opening.hasBindRequest
}

func (s *Statement) validatePlacement(task *pod_info.PodInfo, hostname string, pipelined bool) error {
	s.ssn.initActionJournal()
	if s.ssn.actionJournal.closed {
		return fmt.Errorf("session action journal is closed")
	}
	node := s.ssn.ClusterInfo.Nodes[hostname]
	if task.IsResizeStandIn {
		return fmt.Errorf("cannot place resize stand-in %s", task.Name)
	}
	if node == nil || s.ssn.ClusterInfo.PodGroupInfos[task.Job] == nil {
		return fmt.Errorf("unknown node or job for %s", task.Name)
	}
	if task.Status != pod_status.Pending && task.Status != pod_status.Releasing {
		return fmt.Errorf("cannot place task %s in status %s", task.Name, task.Status)
	}
	if initial, exists := s.ssn.actionJournal.opening[task.UID]; exists && initial.status != pod_status.Pending {
		if !pipelined {
			return fmt.Errorf("cannot bind active Pod %s under the same UID", task.Name)
		}
	}
	if task.Status == pod_status.Releasing && !s.ssn.isCancellable(task) && !pipelined {
		return fmt.Errorf("cannot allocate releasing Pod %s", task.Name)
	}
	return nil
}

func (ssn *Session) acceptAction(op Operation, actionName string, batch int) {
	id := op.TaskInfo().UID
	if op.Name() == undo {
		return
	}
	old, exists := ssn.actionJournal.effects[id]
	if !exists {
		ssn.actionJournal.order = append(ssn.actionJournal.order, id)
	}
	ssn.actionJournal.nextSequence++
	action := &sessionAction{
		kind:       op.Name(),
		task:       freezeTask(op.TaskInfo()),
		actionName: actionName,
		sequence:   ssn.actionJournal.nextSequence,
		batch:      batch,
		plannedAt:  time.Now(),
	}
	switch operation := op.(type) {
	case evictOperation:
		action.message, action.metadata = operation.message, operation.evictionMetadata
		if action.metadata.Preemptor != nil {
			copy := *action.metadata.Preemptor
			action.metadata.Preemptor = &copy
		}
		if action.metadata.Action != "" {
			action.actionName = action.metadata.Action
		}
		action.previous, action.previousState = old, operation.previousState
	case pipelineOperation:
		action.message = operation.message
		if old != nil && old.kind == evict && !ssn.isCancellable(action.task) {
			// The moved victim models its replacement, not a rebind of this UID.
			metrics.RecordSessionAction(action.kind, action.actionName, "planned")
			metrics.RecordSessionAction(action.kind, action.actionName, "canceled")
			return
		}
	case restoreOperation:
		if old != nil {
			metrics.RecordSessionAction(old.kind, old.actionName, "canceled")
		}
		ssn.actionJournal.effects[id] = operation.effect
		return
	}
	metrics.RecordSessionAction(action.kind, action.actionName, "planned")
	if old != nil && action.kind != evict {
		metrics.RecordSessionAction(old.kind, old.actionName, "canceled")
		if old.kind == evict && ssn.isCancellable(action.task) && old.previous != nil {
			metrics.RecordSessionAction(old.previous.kind, old.previous.actionName, "canceled")
		}
	}
	ssn.actionJournal.effects[id] = action
}

func (ssn *Session) restoresOriginalPlacement(task *pod_info.PodInfo, hostname string) bool {
	initial := ssn.actionJournal.initial[task.UID]
	return initial != nil && initial.status != pod_status.Pending && hostname == initial.nodeName &&
		reflect.DeepEqual(task.FractionalGpuGroups, initial.fractionalGpuGroups) &&
		task.NUMAPlacement.Equal(initial.numaPlacement) &&
		reflect.DeepEqual(task.ResourceClaimInfo, initial.resourceClaimInfo) &&
		reflect.DeepEqual(task.ExtendedResourceClaim, initial.extendedClaim)
}

// FlushActions joins every worker before publishing results or releasing session state.
func (ssn *Session) FlushActions(ctx context.Context) error {
	drainStart := time.Now()
	defer metrics.ObserveSessionActionDuration("all", "all", "drain", drainStart)
	ssn.initActionJournal()
	if ssn.actionJournal.closed {
		return nil
	}
	ssn.actionJournal.closed = true
	if ctx == nil {
		ctx = context.Background()
	}
	actions := make([]*sessionAction, 0, len(ssn.actionJournal.effects))
	pipelines := make([]*sessionAction, 0)
	allocatedJobs := map[common_info.PodGroupID]bool{}
	for _, id := range ssn.actionJournal.order {
		action := ssn.actionJournal.effects[id]
		if action == nil {
			continue
		}
		job := ssn.ClusterInfo.PodGroupInfos[action.task.Job]
		task := job.GetAllPodsMap()[id]
		if action.kind == evict && ssn.isCancellable(task) {
			metrics.RecordSessionAction(action.kind, action.actionName, "canceled")
			log.InfraLogger.V(4).Infof("Session action sequence=%d kind=%s action=%s pod=%s/%s uid=%s resolution=canceled-virtual-placement", action.sequence, action.kind, action.actionName, task.Namespace, task.Name, task.UID)
			if action.previous != nil {
				metrics.RecordSessionAction(action.previous.kind, action.previous.actionName, "canceled")
			}
			initial := ssn.actionJournal.initial[id]
			_ = job.UpdateTaskStatus(task, initial.status)
			task.NodeName = initial.nodeName
			task.FractionalGpuGroups = cloneFractionalGpuGroups(initial.fractionalGpuGroups)
			task.NUMAPlacement = initial.numaPlacement.Clone()
			task.ResourceClaimInfo = initial.resourceClaimInfo.Clone()
			task.AcceptedGpuRequirement = *initial.acceptedGPU.Clone()
			task.AcceptedResourceVector = slices.Clone(initial.acceptedResources)
			task.ResourceReceivedType = initial.receivedType
			task.ExtendedResourceClaim = copyExtendedClaim(initial.extendedClaim)
			task.IsVirtualStatus = initial.isVirtualStatus
			continue
		}
		if action.kind == pipeline {
			metrics.RecordSessionAction(action.kind, action.actionName, "surviving")
			pipelines = append(pipelines, action)
			continue
		}
		actions = append(actions, action)
		if action.kind == allocate {
			allocatedJobs[task.Job] = true
		}
		metrics.RecordSessionAction(action.kind, action.actionName, "surviving")
		log.InfraLogger.V(4).Infof("Session action sequence=%d kind=%s action=%s pod=%s/%s uid=%s resolution=dispatch", action.sequence, action.kind, action.actionName, action.task.Namespace, action.task.Name, action.task.UID)
	}
	for id := range ssn.actionJournal.initialStartTimestamps {
		if !allocatedJobs[id] {
			ssn.ClusterInfo.PodGroupInfos[id].LastStartTimestamp = ssn.actionJournal.initialStartTimestamps[id]
		}
	}
	for _, action := range actions {
		if action.kind == allocate {
			annotations := ssn.MutateBindRequestAnnotations(action.task, action.task.NodeName)
			node := ssn.ClusterInfo.Nodes[action.task.NodeName]
			numa := cache.NUMAPrediction{Zones: numaPlacementToZones(action.task, node), MemoryGroups: numaPlacementToMemoryGroups(action.task, node)}
			action.request = ssn.Cache.PrepareBindRequest(action.task, action.task.NodeName, annotations, numa).DeepCopy()
			if ctx.Err() == nil {
				ssn.Cache.PreBind(action.task.Pod)
			}
		}
	}
	type result struct {
		action     *sessionAction
		request    *schedulingv1alpha2.BindRequest
		err        error
		publishErr error
		deleted    bool
		completed  time.Time
	}
	queue := make(chan *sessionAction, len(actions))
	results := make(chan result, len(actions))
	for _, action := range actions {
		queue <- action
	}
	close(queue)
	var workers sync.WaitGroup
	workerCount := min(max(1, ssn.ActionWorkerCount), len(actions))
	metrics.SetSessionActionQueue(len(actions), workerCount)
	defer metrics.SetSessionActionQueue(0, 0)
	for range workerCount {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for action := range queue {
				metrics.ObserveSessionActionDuration(action.kind, action.actionName, "queue", action.plannedAt)
				started := time.Now()
				out := result{action: action}
				if ctx.Err() == nil {
					metrics.RecordSessionAction(action.kind, action.actionName, "dispatched")
				}
				out.err = retryAction(ctx, func() error {
					metrics.RecordSessionAction(action.kind, action.actionName, "api_attempt")
					if action.kind == allocate {
						var err error
						out.request, err = ssn.Cache.CreateBindRequest(ctx, action.request.DeepCopy())
						if !apierrors.IsAlreadyExists(err) {
							return err
						}
						out.request, err = ssn.Cache.GetBindRequest(ctx, action.request.Namespace, action.request.Name)
						if err != nil {
							return err
						}
						if !sameBindIntent(action.request, out.request) {
							metrics.RecordSessionAction(action.kind, action.actionName, "intent_conflict")
							return fmt.Errorf("BindRequest %s/%s has a different intent", action.request.Namespace, action.request.Name)
						}
						if out.request.DeletionTimestamp != nil || bindrequest_info.NewBindRequestInfo(out.request).IsFailed() {
							return fmt.Errorf("BindRequest %s/%s no longer protects a placement", action.request.Namespace, action.request.Name)
						}
						return nil
					}
					err := ssn.Cache.DeletePod(ctx, action.task.Pod.DeepCopy())
					out.deleted = err == nil
					if err == nil || apierrors.IsNotFound(err) {
						return nil
					}
					if !retryableActionError(err) && !apierrors.IsConflict(err) {
						return err
					}
					if apierrors.IsConflict(err) {
						metrics.RecordSessionAction(action.kind, action.actionName, "identity_conflict")
					}
					pod, getErr := ssn.Cache.KubeClient().CoreV1().Pods(action.task.Namespace).Get(ctx, action.task.Name, metav1.GetOptions{})
					if apierrors.IsNotFound(getErr) || getErr == nil && pod.UID != action.task.Pod.UID {
						return nil
					}
					return err
				}, func(err error) {
					outcome := "retry"
					if apierrors.IsTooManyRequests(err) {
						outcome = "throttled"
					}
					metrics.RecordSessionAction(action.kind, action.actionName, outcome)
				})
				out.completed = time.Now()
				if out.err == nil && action.kind == allocate {
					out.publishErr = ssn.Cache.PublishBindRequest(out.request)
					if out.publishErr != nil {
						metrics.RecordSessionAction(action.kind, action.actionName, "publish_failed")
						log.InfraLogger.Errorf("Failed to publish BindRequest for %s/%s: %v", action.task.Namespace, action.task.Name, out.publishErr)
					}
				}
				metrics.ObserveSessionActionDuration(action.kind, action.actionName, "api", started)
				results <- out
			}
		}()
	}
	workers.Wait()
	close(results)
	var failures []error
	type evictionEventKey struct {
		batch    int
		podGroup common_info.PodGroupID
		action   string
	}
	committedEvictions := map[evictionEventKey]struct{}{}
	type startResult struct {
		completed time.Time
		failed    bool
	}
	starts := map[int]startResult{}
	for out := range results {
		action := out.action
		if jobID, tracksStart := ssn.actionJournal.startBatches[action.batch]; tracksStart && action.kind == allocate && action.task.Job == jobID {
			start := starts[action.batch]
			start.failed = start.failed || out.err != nil
			if out.completed.After(start.completed) {
				start.completed = out.completed
			}
			starts[action.batch] = start
		}
		job := ssn.ClusterInfo.PodGroupInfos[action.task.Job]
		task := job.GetAllPodsMap()[action.task.UID]
		if out.err != nil {
			metrics.RecordSessionAction(action.kind, action.actionName, "failed")
			if action.kind == allocate && !errors.Is(out.err, context.Canceled) && !errors.Is(out.err, context.DeadlineExceeded) {
				if err := ssn.Cache.FinalizeBindRequest(action.task, action.task.NodeName, out.err); err != nil {
					failures = append(failures, err)
				}
			}
			failures = append(failures, out.err)
			log.InfraLogger.Errorf("Failed deferred %s for %s/%s: %v", action.kind, task.Namespace, task.Name, out.err)
			continue
		}
		if action.kind == allocate {
			if out.publishErr != nil {
				failures = append(failures, out.publishErr)
				continue
			}
			if err := ssn.updatePodOnSession(task, pod_status.Binding); err != nil {
				failures = append(failures, err)
			}
			task.IsVirtualStatus = false
			if err := ssn.Cache.FinalizeBindRequest(action.task, action.task.NodeName, nil); err != nil {
				failures = append(failures, err)
			}
			metrics.UpdateTaskScheduleDuration(metrics.Duration(task.Pod.CreationTimestamp.Time))
		} else {
			task.IsVirtualStatus = false
			if out.deleted {
				committedEvictions[evictionEventKey{action.batch, action.task.Job, action.metadata.Action}] = struct{}{}
				now := time.Now()
				job.LastEvictionTimestamp = &now
				if err := ssn.Cache.FinalizeEviction(action.task.Pod.DeepCopy(), job, action.metadata, action.message); err != nil {
					failures = append(failures, err)
				}
			}
		}
		metrics.RecordSessionAction(action.kind, action.actionName, "succeeded")
	}
	for key := range committedEvictions {
		ssn.Cache.RecordPodGroupEvictionEvent(ssn.ClusterInfo.PodGroupInfos[key.podGroup], key.action)
	}
	firstStarts := map[common_info.PodGroupID]time.Time{}
	for batch, start := range starts {
		if start.failed {
			continue
		}
		jobID := ssn.actionJournal.startBatches[batch]
		if first := firstStarts[jobID]; first.IsZero() || start.completed.Before(first) {
			firstStarts[jobID] = start.completed
		}
	}
	for id, completed := range firstStarts {
		job := ssn.ClusterInfo.PodGroupInfos[id]
		if job.LastStartTimestamp == nil && !job.CreationTimestamp.IsZero() {
			if queue := ssn.ClusterInfo.Queues[job.Queue]; queue != nil {
				metrics.ObservePodGroupTimeToFirstAllocation(queue.Name, string(queue.UID), queue.DisplayName,
					completed.Sub(job.CreationTimestamp.Time))
			}
		}
		job.LastStartTimestamp = &completed
	}
	for _, action := range pipelines {
		if ctx.Err() != nil {
			metrics.RecordSessionAction(action.kind, action.actionName, "failed")
			continue
		}
		ssn.Cache.TaskPipelined(action.task, action.message)
		metrics.RecordSessionAction(action.kind, action.actionName, "succeeded")
	}
	if len(actions) == 0 && ctx.Err() != nil {
		failures = append(failures, ctx.Err())
	}
	return errors.Join(failures...)
}

func sameBindIntent(want, got *schedulingv1alpha2.BindRequest) bool {
	if want == nil || got == nil {
		return false
	}
	if uid := bindRequestPodUID(want); uid == "" || uid != bindRequestPodUID(got) {
		return false
	}
	for key, value := range want.Labels {
		if actual, ok := got.Labels[key]; !ok || actual != value {
			return false
		}
	}
	for key, value := range want.Annotations {
		if actual, ok := got.Annotations[key]; !ok || actual != value {
			return false
		}
	}
	w, g := want.DeepCopy(), got.DeepCopy()
	w.Spec.BackoffLimit, g.Spec.BackoffLimit = nil, nil
	// ResourceClaimInfo is a map; stable ordering makes ambiguous Creates idempotent.
	sort.Slice(w.Spec.ResourceClaimAllocations, func(i, j int) bool {
		return w.Spec.ResourceClaimAllocations[i].Name < w.Spec.ResourceClaimAllocations[j].Name
	})
	sort.Slice(g.Spec.ResourceClaimAllocations, func(i, j int) bool {
		return g.Spec.ResourceClaimAllocations[i].Name < g.Spec.ResourceClaimAllocations[j].Name
	})
	wantSpec, err := json.Marshal(w.Spec)
	if err != nil {
		return false
	}
	gotSpec, err := json.Marshal(g.Spec)
	return err == nil && string(wantSpec) == string(gotSpec)
}

func bindRequestPodUID(request *schedulingv1alpha2.BindRequest) types.UID {
	for _, owner := range request.OwnerReferences {
		if owner.Kind == "Pod" {
			return owner.UID
		}
	}
	return ""
}

func retryableActionError(err error) bool {
	var networkError net.Error
	return apierrors.IsTimeout(err) || apierrors.IsServerTimeout(err) || apierrors.IsTooManyRequests(err) ||
		apierrors.IsServiceUnavailable(err) || apierrors.IsInternalError(err) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &networkError)
}

func retryAction(ctx context.Context, call func() error, onRetry ...func(error)) error {
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err = call()
		if err == nil || !retryableActionError(err) || attempt == 4 {
			return err
		}
		for _, record := range onRetry {
			record(err)
		}
		timer := time.NewTimer(time.Duration(float64(20*time.Millisecond<<attempt) * (1 + rand.Float64()*0.2)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return err
}

type restoreOperation struct {
	task             *pod_info.PodInfo
	effect           *sessionAction
	reverseOperation ReverseOperation
}

func (op restoreOperation) Name() string                { return "restore" }
func (op restoreOperation) TaskInfo() *pod_info.PodInfo { return op.task }
func (op restoreOperation) Reverse() error              { return op.reverseOperation() }
