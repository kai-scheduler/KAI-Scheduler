// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package status_updater

import (
	"context"
	"hash/fnv"
	"slices"

	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func (su *defaultStatusUpdater) Run(stopCh <-chan struct{}) {
	for i := 0; i < su.numberOfWorkers; i++ {
		go su.updateWorker(stopCh)
	}
	go su.queueBufferWorker(stopCh)
}

func (su *defaultStatusUpdater) keyForPodGroupPayload(name, namespace string, uid types.UID) updatePayloadKey {
	return updatePayloadKey(types.NamespacedName{Name: name, Namespace: namespace}.String() + "_" + string(uid))
}

func (su *defaultStatusUpdater) keyForPodStatusPayload(name, namespace string, uid types.UID) updatePayloadKey {
	return updatePayloadKey(types.NamespacedName{Name: name, Namespace: namespace}.String() + "_" + string(uid) + "-Status")
}

func (su *defaultStatusUpdater) keyForPodLabelsPayload(name, namespace string, uid types.UID) updatePayloadKey {
	return updatePayloadKey(types.NamespacedName{Name: name, Namespace: namespace}.String() + "_" + string(uid) + "-Labels")
}

func (su *defaultStatusUpdater) processPayload(ctx context.Context, payload *updatePayload) {
	if payload.objectType == podGroupType {
		hash := fnv.New32a()
		_, _ = hash.Write([]byte(payload.key))
		lock := &su.podGroupUpdateLocks[hash.Sum32()%uint32(len(su.podGroupUpdateLocks))]
		lock.Lock()
		defer lock.Unlock()
	}
	updateData, found := su.loadInflightUpdate(payload)
	if !found {
		return
	}

	switch payload.objectType {
	case podType:
		su.updatePod(ctx, payload.key, updateData.patchData, updateData.subResources, updateData.object)
	case podGroupType:
		su.updatePodGroup(ctx, payload.key, updateData)
	}
}

func (su *defaultStatusUpdater) loadInflightUpdate(payload *updatePayload) (*inflightUpdate, bool) {
	var data any
	var found bool
	switch {
	case payload.objectType == podType:
		data, found = su.inFlightPods.Load(payload.key)
	case payload.objectType == podGroupType:
		data, found = su.inFlightPodGroups.Load(payload.key)
	}

	if !found {
		return nil, false
	}
	return data.(*inflightUpdate), true
}

func (su *defaultStatusUpdater) updatePod(
	ctx context.Context, key updatePayloadKey, patchData []byte, subResources []string, object runtime.Object,
) {
	pod := object.(*v1.Pod)
	_, err := su.kubeClient.CoreV1().Pods(pod.Namespace).Patch(
		ctx, pod.Name, types.StrategicMergePatchType, patchData, metav1.PatchOptions{}, subResources...,
	)

	if err != nil {
		if isTerminalUpdateError(err) {
			log.StatusUpdaterLogger.V(5).Do(func() {
				log.StatusUpdaterLogger.V(5).Infof("Dropping non-retryable pod patch %s/%s: %v", pod.Namespace, pod.Name, err)
			})
			su.inFlightPods.Delete(key)
			return
		}
		log.StatusUpdaterLogger.V(1).Errorf("Failed to patch pod %s/%s: %v", pod.Namespace, pod.Name, err)
		return
	}

	su.inFlightPods.Delete(key)
}

// +kubebuilder:rbac:groups="scheduling.run.ai",resources=podgroups,verbs=update;patch
// +kubebuilder:rbac:groups="scheduling.run.ai",resources=podgroups/status,verbs=create;delete;update;patch;get;list;watch

func (su *defaultStatusUpdater) updatePodGroup(
	ctx context.Context, key updatePayloadKey, updateData *inflightUpdate,
) {
	originalUpdate := updateData
	copyUpdate := *updateData
	copyUpdate.writtenResourceVersions = slices.Clone(updateData.writtenResourceVersions)
	updateData = &copyUpdate
	podGroup := updateData.object.(*enginev2alpha2.PodGroup)

	var statusErr, patchErr error
	if updateData.updateStatus {
		var updated *enginev2alpha2.PodGroup
		if su.podGroupStatusSSA {
			updated, statusErr = su.applyPodGroupStatus(ctx, podGroup, updateData.baseStatus)
		} else {
			updated, statusErr = su.updatePodGroupStatus(ctx, podGroup, updateData.statusPatch)
		}
		if statusErr == nil {
			updateData.writtenResourceVersions = append(updateData.writtenResourceVersions, updated.ResourceVersion)
		}
	}

	if len(updateData.patchData) > 0 {
		var patched *enginev2alpha2.PodGroup
		patched, patchErr = su.kaiClient.SchedulingV2alpha2().PodGroups(podGroup.Namespace).Patch(
			ctx, podGroup.Name, types.MergePatchType, updateData.patchData, metav1.PatchOptions{}, updateData.subResources...,
		)
		if patchErr == nil {
			updateData.writtenResourceVersions = append(updateData.writtenResourceVersions, patched.ResourceVersion)
		}
	}

	if statusErr != nil || patchErr != nil {
		// Terminal errors can never succeed on retry. Drop the update; a fresh one is
		// enqueued next scheduling cycle if still required.
		statusRetryable := statusErr != nil && !isTerminalUpdateError(statusErr) &&
			!(su.podGroupStatusSSA && (apierrors.IsInvalid(statusErr) || apierrors.IsBadRequest(statusErr)))
		patchRetryable := patchErr != nil && !isTerminalUpdateError(patchErr)

		if !statusRetryable && !patchRetryable {
			if statusErr != nil {
				log.StatusUpdaterLogger.V(5).Do(func() {
					log.StatusUpdaterLogger.V(5).Infof("Dropping non-retryable pod group status update %s/%s: %v", podGroup.Namespace, podGroup.Name, statusErr)
				})
			}
			if patchErr != nil {
				log.StatusUpdaterLogger.V(5).Do(func() {
					log.StatusUpdaterLogger.V(5).Infof("Dropping non-retryable pod group patch %s/%s: %v", podGroup.Namespace, podGroup.Name, patchErr)
				})
			}
			su.inFlightPodGroups.CompareAndDelete(key, originalUpdate)
			return
		}

		if statusErr != nil {
			log.StatusUpdaterLogger.V(1).Errorf("Failed to update pod group status %s/%s: %v",
				podGroup.Namespace, podGroup.Name, statusErr)
		}
		if patchErr != nil {
			log.StatusUpdaterLogger.V(1).Errorf("Failed to patch pod group %s/%s: %v",
				podGroup.Namespace, podGroup.Name, patchErr)
		}

		if su.inFlightPodGroups.CompareAndSwap(key, originalUpdate, updateData) {
			su.updateQueueIn <- &updatePayload{key: key, objectType: podGroupType}
		}

		return
	}

	// Move the update to the applied cache
	su.appliedPodGroupUpdates.Store(key, updateData)
	loaded := su.inFlightPodGroups.CompareAndDelete(key, originalUpdate)
	if !loaded {
		su.appliedPodGroupUpdates.Delete(key)
	}
}

// updatePodGroupStatus patches the status so a write to unrelated fields since the snapshot doesn't
// conflict. A failed patch test (422) falls back to updating the snapshot, which still conflicts if the
// pod group really changed but goes through if the test only failed on a serialization difference.
func (su *defaultStatusUpdater) updatePodGroupStatus(
	ctx context.Context, podGroup *enginev2alpha2.PodGroup, statusPatch []byte,
) (*enginev2alpha2.PodGroup, error) {
	podGroups := su.kaiClient.SchedulingV2alpha2().PodGroups(podGroup.Namespace)
	if len(statusPatch) > 0 {
		patched, err := podGroups.Patch(ctx, podGroup.Name, types.JSONPatchType, statusPatch, metav1.PatchOptions{}, statusSubresource)
		if !apierrors.IsInvalid(err) {
			return patched, err
		}
		log.StatusUpdaterLogger.V(5).Do(func() {
			log.StatusUpdaterLogger.V(5).Infof("Status patch for pod group %s/%s was rejected, updating instead: %v", podGroup.Namespace, podGroup.Name, err)
		})
	}
	return podGroups.UpdateStatus(ctx, podGroup, metav1.UpdateOptions{})
}

// isTerminalUpdateError reports whether an update error can never succeed on retry.
func isTerminalUpdateError(err error) bool {
	return apierrors.IsNotFound(err) || apierrors.IsConflict(err) || apierrors.IsForbidden(err)
}

func (su *defaultStatusUpdater) updateInFlightObject(key updatePayloadKey, objectType string, object *inflightUpdate) {
	switch objectType {
	case podType:
		su.inFlightPods.Store(key, object)
	case podGroupType:
		su.inFlightPodGroups.Store(key, object)
	}
}

func (su *defaultStatusUpdater) pushToUpdateQueue(payload *updatePayload, update *inflightUpdate) {
	su.updateInFlightObject(payload.key, payload.objectType, update)
	su.updateQueueIn <- payload
}

func (su *defaultStatusUpdater) queueBufferWorker(stopCh <-chan struct{}) {
	for {
		if len(su.updateQueueBuffer) == 0 {
			select {
			case <-stopCh:
				return
			case payload := <-su.updateQueueIn:
				su.updateQueueBuffer = append(su.updateQueueBuffer, payload)
			}
		} else {
			select {
			case <-stopCh:
				return
			case payload := <-su.updateQueueIn:
				su.updateQueueBuffer = append(su.updateQueueBuffer, payload)
			case su.updateQueueOut <- su.updateQueueBuffer[0]:
				su.updateQueueBuffer = su.updateQueueBuffer[1:]
			}
		}
	}
}

func (su *defaultStatusUpdater) updateWorker(stopCh <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	for {
		select {
		case <-stopCh:
			cancel()
			return
		case payload := <-su.updateQueueOut:
			su.processPayload(ctx, payload)
		}
	}
}
