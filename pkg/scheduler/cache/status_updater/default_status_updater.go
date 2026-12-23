// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package status_updater

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	jsonpatch "github.com/evanphx/json-patch/v5"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	utilfeature "k8s.io/apiserver/pkg/util/feature"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/record"
	"k8s.io/component-base/featuregate"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/utils"
	kai "github.com/kai-scheduler/api/client/clientset/versioned"
	commonconstants "github.com/kai-scheduler/api/constants"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

const (
	podType           = "pod"
	podGroupType      = "podgroup"
	statusSubresource = "status"

	// Eviction event annotations
	evictionGangSize                    = "num-evicted-pods"
	evictorPodGroupNameAnnotations      = "evictor-pod-group-name"
	evictorPodGroupNamespaceAnnotations = "evictor-pod-group-namespace"
	evictorActionType                   = "evictor-action-type"
)

// PodGroupStatusSSA enables independent ownership of scheduler status fields.
const PodGroupStatusSSA featuregate.Feature = "PodGroupStatusSSA"

func init() {
	utilruntime.Must(utilfeature.DefaultMutableFeatureGate.Add(map[featuregate.Feature]featuregate.FeatureSpec{
		PodGroupStatusSSA: {Default: false, PreRelease: featuregate.Alpha},
	}))
}

type updatePayloadKey string

type updatePayload struct {
	key        updatePayloadKey
	objectType string
}

type inflightUpdate struct {
	object       runtime.Object
	patchData    []byte
	updateStatus bool
	statusPatch  []byte
	baseStatus   *enginev2alpha2.PodGroupStatus
	subResources []string

	writtenResourceVersions []string
}

type defaultStatusUpdater struct {
	kubeClient        kubernetes.Interface
	kaiClient         kai.Interface
	recorder          record.EventRecorder
	detailedFitErrors bool
	nodePoolLabelKey  string

	numberOfWorkers   int
	updateQueueIn     chan *updatePayload
	updateQueueOut    chan *updatePayload
	updateQueueBuffer []*updatePayload

	podGroupStatusSSA    bool
	statusSchemaVerified atomic.Bool
	podGroupUpdateLocks  [64]sync.Mutex

	inFlightPodGroups sync.Map
	inFlightPods      sync.Map

	appliedPodGroupUpdates sync.Map
}

// +kubebuilder:rbac:groups="",resources=events,verbs=create;update;patch;delete;list;get;watch

func New(
	kubeClient kubernetes.Interface,
	kaiClient kai.Interface,
	recorder record.EventRecorder,
	numberOfWorkers int,
	detailedFitErrors bool,
	nodePoolLabelKey string,
) *defaultStatusUpdater {
	return &defaultStatusUpdater{
		kubeClient:        kubeClient,
		kaiClient:         kaiClient,
		recorder:          recorder,
		detailedFitErrors: detailedFitErrors,
		nodePoolLabelKey:  nodePoolLabelKey,
		podGroupStatusSSA: utilfeature.DefaultFeatureGate.Enabled(PodGroupStatusSSA),

		numberOfWorkers:   numberOfWorkers,
		updateQueueIn:     make(chan *updatePayload),
		updateQueueOut:    make(chan *updatePayload),
		updateQueueBuffer: make([]*updatePayload, 0, 1024),
	}
}

func (su *defaultStatusUpdater) Evicted(
	evictedPod *v1.Pod,
	evictedPodGroup *enginev2alpha2.PodGroup,
	evictionMetadata eviction_info.EvictionMetadata,
	message string,
) {
	evictionEventMetadata := map[string]string{
		evictionGangSize:  strconv.Itoa(evictionMetadata.EvictionGangSize),
		evictorActionType: evictionMetadata.Action,
	}
	if evictionMetadata.Preemptor != nil {
		evictionEventMetadata[evictorPodGroupNameAnnotations] = evictionMetadata.Preemptor.Name
		evictionEventMetadata[evictorPodGroupNamespaceAnnotations] =
			evictionMetadata.Preemptor.Namespace
	}

	su.recorder.AnnotatedEventf(evictedPodGroup, evictionEventMetadata, v1.EventTypeNormal, "Evict",
		message)

	nodepool := utils.GetNodePoolNameFromLabels(evictedPodGroup.Labels, su.nodePoolLabelKey)
	metrics.IncPodGroupEvictedPods(
		evictedPodGroup,
		nodepool,
		evictionMetadata.Action,
		evictedPod.Labels[commonconstants.SubGroupLabelKey],
	)
}

// +kubebuilder:rbac:groups="",resources=pods,verbs=update;patch
// +kubebuilder:rbac:groups="",resources=pods/status,verbs=get;list;watch;create;delete;update;patch

func (su *defaultStatusUpdater) Bound(
	pod *v1.Pod, hostname string,
	bindError error, nodePoolName string,
) error {
	if bindError != nil {
		message := fmt.Sprintf("Failed to bind pod %v/%v to node %v. %v", pod.Namespace,
			pod.Name, hostname, bindError)
		log.InfraLogger.Errorf(message)
		su.recorder.Eventf(pod, v1.EventTypeWarning, "FailedBinding", message)
		conditionUpdateError := su.updatePodCondition(pod, &v1.PodCondition{
			Type:    v1.PodScheduled,
			Status:  v1.ConditionFalse,
			Reason:  "BindingError",
			Message: message,
		})
		if conditionUpdateError != nil {
			bindError = errors.Join(bindError, conditionUpdateError)
		}
		return bindError
	} else {
		su.recorder.Eventf(
			pod, v1.EventTypeNormal,
			"Scheduled", "Successfully assigned pod %v/%v to node %v at node-pool %v",
			pod.Namespace, pod.Name, hostname, nodePoolName,
		)
	}

	return bindError
}

func (su *defaultStatusUpdater) PreBind(pod *v1.Pod) {
	// Delete any pending status updates for this pod - after this binding, they will become no longer relevant
	su.inFlightPods.Delete(su.keyForPodStatusPayload(pod.Name, pod.Namespace, pod.UID))
}

func (su *defaultStatusUpdater) Pipelined(pod *v1.Pod, message string) {
	su.recorder.Eventf(pod, v1.EventTypeNormal, "Pipelined", message)
}

func (su *defaultStatusUpdater) PatchPodLabels(pod *v1.Pod, labels map[string]any) {
	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Patching pod labels for %s/%s", pod.Namespace, pod.Name)
	})

	patchBytes, err := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"labels": labels,
		},
	})

	if err != nil {
		log.InfraLogger.Errorf("Failed to create patch for pod labels <%s/%s>: %v",
			pod.Namespace, pod.Name, err)
		return
	}

	su.pushToUpdateQueue(
		&updatePayload{
			key:        su.keyForPodLabelsPayload(pod.Name, pod.Namespace, pod.UID),
			objectType: podType,
		},
		&inflightUpdate{
			object:    pod,
			patchData: patchBytes,
		},
	)
}

func (su *defaultStatusUpdater) RecordJobStatusEvent(
	job *podgroup_info.PodGroupInfo,
	resolveDetailedFitErrors func(
		*podgroup_info.PodGroupInfo,
		*pod_info.PodInfo,
	) ([]*common_info.TasksFitError, error),
) error {
	var err error
	var patchData []byte
	if patchData, err = su.updatePodGroupAnnotations(job); err != nil {
		log.InfraLogger.V(7).Do(func() {
			log.InfraLogger.Warningf("Failed to update podgroup annotations, error: %s", err)
		})
	}
	if job.StalenessInfo.Stale {
		su.recordStaleJobEvent(job)
	}
	if err := su.recordInvalidSubGroupPodsEvents(job, resolveDetailedFitErrors); err != nil {
		return err
	}

	oldStatus := job.PodGroup.Status
	updatePodgroupStatus := updateCorePods(job)
	if job.GetNumPendingTasks() > 0 || job.GetNumGatedTasks() > 0 {
		if !job.IsReadyForScheduling() {
			su.recordJobNotReadyEvent(job)
			su.pushPodGroupUpdate(job, patchData, oldStatus, updatePodgroupStatus)
			return nil
		}
		if err := su.recordUnschedulablePodsEvents(job, resolveDetailedFitErrors); err != nil {
			return err
		}
		updatePodgroupStatus = su.recordUnschedulablePodGroup(job) || updatePodgroupStatus
	} else {
		updatePodgroupStatus = su.clearPodGroupSchedulingCondition(job) || updatePodgroupStatus
	}

	su.pushPodGroupUpdate(job, patchData, oldStatus, updatePodgroupStatus)

	return nil
}

// updateCorePods writes the scheduler-owned core pod set onto the pod group status for
// semi-preemptible jobs, and reports whether it changed. The status write can fall back to a full
// UpdateStatus of the snapshot object, so it must only fire when core membership actually changed.
func updateCorePods(job *podgroup_info.PodGroupInfo) bool {
	if !job.IsSemiPreemptibleJob() {
		return false
	}
	if job.PodGroup.Status.SchedulingState != nil &&
		slices.Equal(job.PodGroup.Status.SchedulingState.CorePods, job.CorePodNames) {
		return false
	}
	job.PodGroup.Status.SchedulingState = &enginev2alpha2.PodGroupSchedulingState{CorePods: job.CorePodNames}
	return true
}

func (su *defaultStatusUpdater) pushPodGroupUpdate(
	job *podgroup_info.PodGroupInfo, patchData []byte, oldStatus enginev2alpha2.PodGroupStatus, updateStatus bool,
) {
	if len(patchData) == 0 && !updateStatus {
		return
	}
	var statusPatch []byte
	if updateStatus && !su.podGroupStatusSSA {
		var err error
		if statusPatch, err = getPodGroupStatusPatch(job.PodGroup, oldStatus, su.nodePoolLabelKey); err != nil {
			log.InfraLogger.Warningf("Failed to create status patch for podgroup %s/%s, using update instead: %v",
				job.PodGroup.Namespace, job.PodGroup.Name, err)
		}
	}
	su.pushToUpdateQueue(
		&updatePayload{
			key:        su.keyForPodGroupPayload(job.PodGroup.Name, job.PodGroup.Namespace, job.PodGroup.UID),
			objectType: podGroupType,
		},
		&inflightUpdate{
			object:       job.PodGroup.DeepCopy(),
			patchData:    patchData,
			updateStatus: updateStatus,
			statusPatch:  statusPatch,
			baseStatus:   oldStatus.DeepCopy(),
		},
	)
}

func (su *defaultStatusUpdater) markTaskUnschedulable(pod *v1.Pod, message string, updatePodCondition bool) error {
	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("setting message for task: %v", pod.Name)
	})
	su.recorder.Eventf(pod, v1.EventTypeWarning, v1.PodReasonUnschedulable, message)

	if updatePodCondition {
		if err := su.updatePodCondition(pod, &v1.PodCondition{
			Type:    v1.PodScheduled,
			Status:  v1.ConditionFalse,
			Reason:  v1.PodReasonUnschedulable,
			Message: message,
		}); err != nil {
			return err
		}
	}

	return nil
}

func (su *defaultStatusUpdater) recordStaleJobEvent(job *podgroup_info.PodGroupInfo) {
	subGroupMessages := ""

	totalActivePods := 0
	totalMinAvailable := int32(0)
	for _, subGroup := range job.GetAllPodSets() {
		activeTasks := subGroup.GetNumActiveUsedTasks()
		minAvailable := subGroup.GetMinAvailable()
		totalActivePods += activeTasks
		totalMinAvailable += minAvailable

		if !subGroup.IsGangSatisfied() && subGroup.GetName() != podgroup_info.DefaultSubGroup {
			subGroupMessages += fmt.Sprintf(", subGroup %s minMember is %d and %d pods are active",
				subGroup.GetName(), minAvailable, activeTasks)
		}
	}

	// A minSubGroup job never had to reach the sum of every leaf's minMember, so reporting that sum
	// names a requirement it does not have. Report the requirement it does.
	header := fmt.Sprintf("Job is stale. %d pods are active, minMember is %d", totalActivePods, totalMinAvailable)
	if root := job.RootSubGroupSet; root != nil && root.GetMinSubGroup() != nil {
		header = fmt.Sprintf("Job is stale. %d pods are active, %d of %d required subGroups are satisfied",
			totalActivePods, root.GetNumGangSatisfiedMembers(), root.GetMinMembersToSatisfy())
	}

	message := header + subGroupMessages

	su.recorder.Eventf(job.PodGroup, v1.EventTypeNormal, "StaleJob", message)
}

func (su *defaultStatusUpdater) recordJobNotReadyEvent(job *podgroup_info.PodGroupInfo) {
	message := fmt.Sprintf("Job is not ready for scheduling.")
	for _, subGroup := range job.GetAllPodSets() {
		if !subGroup.IsReadyForScheduling() {
			if subGroup.GetName() == podgroup_info.DefaultSubGroup {
				message = message + fmt.Sprintf(" Waiting for %d pods, currently %d exist, %d are gated",
					subGroup.GetMinAvailable(), subGroup.GetNumAliveTasks(), subGroup.GetNumGatedTasks())
			} else {
				message += fmt.Sprintf(" Waiting for %d pods for SubGroup %s, currently %d exist, %d are gated.",
					subGroup.GetMinAvailable(), subGroup.GetName(), subGroup.GetNumAliveTasks(), subGroup.GetNumGatedTasks())
			}
		}
	}

	su.recorder.Eventf(job.PodGroup, v1.EventTypeNormal, "NotReady", message)
}

func (su *defaultStatusUpdater) markPodGroupUnschedulable(job *podgroup_info.PodGroupInfo, message string) bool {
	su.recorder.Event(job.PodGroup, v1.EventTypeNormal, enginev2alpha2.PodGroupReasonUnschedulable, message)

	if job.GetActiveAllocatedTasksCount() > 0 {
		// Don't update podgroup condition if there are any allocated pods (RUN-20673)
		return false
	}

	unschedulableExplanations := make([]enginev2alpha2.UnschedulableExplanation, 0, len(job.JobFitErrors))
	for _, jobFitError := range job.JobFitErrors {
		unschedulableExplanations = append(unschedulableExplanations, jobFitError.ToUnschedulableExplanation())
	}

	return su.updatePodGroupSchedulingCondition(job.PodGroup, &enginev2alpha2.SchedulingCondition{
		Type:     enginev2alpha2.UnschedulableOnNodePool,
		NodePool: utils.GetNodePoolNameFromLabels(job.PodGroup.Labels, su.nodePoolLabelKey),
		Reason:   enginev2alpha2.PodGroupReasonUnschedulable,
		Message:  message,
		Status:   v1.ConditionTrue,
		Reasons:  unschedulableExplanations,
	})
}

func (su *defaultStatusUpdater) updatePodCondition(pod *v1.Pod, condition *v1.PodCondition) error {
	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof(
			"Updating pod condition for %s/%s to (%s==%s)",
			pod.Namespace, pod.Name, condition.Type, condition.Status)
	})
	if k8s_internal.UpdatePodCondition(&pod.Status, condition) {
		statusPatchBaseObject := v1.PodStatus{}
		statusPatchBaseObject.Conditions = []v1.PodCondition{*condition}
		podStatusPatchBytes, err := json.Marshal(statusPatchBaseObject)
		if err != nil {
			return err
		}

		patchData := []byte(fmt.Sprintf(`{"status":%s}`, string(podStatusPatchBytes)))

		su.pushToUpdateQueue(
			&updatePayload{
				key:        su.keyForPodStatusPayload(pod.Name, pod.Namespace, pod.UID),
				objectType: podType,
			},
			&inflightUpdate{
				object:       pod,
				patchData:    patchData,
				subResources: []string{statusSubresource},
			},
		)
	}
	return nil
}

func (su *defaultStatusUpdater) recordUnschedulablePodsEvents(
	job *podgroup_info.PodGroupInfo,
	resolveDetailedFitErrors func(
		*podgroup_info.PodGroupInfo,
		*pod_info.PodInfo,
	) ([]*common_info.TasksFitError, error),
) error {
	// Update podCondition for tasks Allocated and Pending before job discarded
	var errs []error
	for _, taskInfo := range job.PodStatusIndex[pod_status.Pending] {
		if job.IsInvalidSubGroupTask(taskInfo.UID) {
			continue
		}

		msg := common_info.DefaultPodError
		fitError := job.TasksFitErrors[taskInfo.UID]
		if fitError != nil {
			msg = su.taskFitErrorMessage(job, taskInfo, fitError, resolveDetailedFitErrors)
		} else if len(job.JobFitErrors) > 0 {
			msg = fmt.Sprintf("%s", common_info.JobFitErrorsToMessage(job.JobFitErrors))
		}

		msg = su.addNodePoolPrefixIfNeeded(job, msg)
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof("setting message for task: %v, %v", taskInfo.Name, msg)
		})
		updatePodCondition := utils.GetMarkUnschedulableValue(job.PodGroup.Spec.MarkUnschedulable)
		if err := su.markTaskUnschedulable(taskInfo.Pod, msg, updatePodCondition); err != nil {
			errs = append(errs, fmt.Errorf("failed to update unschedulable task status <%s/%s>: %v",
				taskInfo.Namespace, taskInfo.Name, err))
		}
	}

	return errors.Join(errs...)
}

func (su *defaultStatusUpdater) taskFitErrorMessage(
	job *podgroup_info.PodGroupInfo,
	task *pod_info.PodInfo,
	fitError *common_info.TasksFitErrors,
	resolveDetailedFitErrors func(
		*podgroup_info.PodGroupInfo,
		*pod_info.PodInfo,
	) ([]*common_info.TasksFitError, error),
) string {
	compactMessage := fitError.Error()
	if !fitError.HasNodeErrors() {
		if su.detailedFitErrors {
			return fitError.DetailedError(nil)
		}
		return compactMessage
	}

	if su.detailedFitErrors {
		if resolveDetailedFitErrors == nil {
			return compactMessage
		}
		nodeErrors, err := resolveDetailedFitErrors(job, task)
		if err != nil || len(nodeErrors) == 0 {
			return compactMessage
		}
		return fitError.DetailedError(nodeErrors)
	}

	log.InfraLogger.V(6).Do(func() {
		if resolveDetailedFitErrors == nil {
			return
		}
		nodeErrors, err := resolveDetailedFitErrors(job, task)
		if err != nil || len(nodeErrors) == 0 {
			return
		}
		log.InfraLogger.Infof("Full fit error: %s", fitError.DetailedError(nodeErrors))
	})
	return compactMessage
}

func (su *defaultStatusUpdater) recordInvalidSubGroupPodsEvents(
	job *podgroup_info.PodGroupInfo,
	resolveDetailedFitErrors func(
		*podgroup_info.PodGroupInfo,
		*pod_info.PodInfo,
	) ([]*common_info.TasksFitError, error),
) error {
	var errs []error

	for _, taskInfo := range job.GetInvalidSubGroupTasks() {
		msg := common_info.DefaultPodError
		if fitError := job.TasksFitErrors[taskInfo.UID]; fitError != nil {
			msg = su.taskFitErrorMessage(job, taskInfo, fitError, resolveDetailedFitErrors)
		}

		msg = su.addNodePoolPrefixIfNeeded(job, msg)
		if err := su.markTaskUnschedulable(taskInfo.Pod, msg, true); err != nil {
			errs = append(errs, fmt.Errorf("failed to update invalid subgroup task status <%s/%s>: %v",
				taskInfo.Namespace, taskInfo.Name, err))
		}
	}

	return errors.Join(errs...)
}

func (su *defaultStatusUpdater) updatePodGroupAnnotations(job *podgroup_info.PodGroupInfo) ([]byte, error) {
	old := job.PodGroup.DeepCopy()
	updatedStaleTime := setPodGroupStaleTimeStamp(job.PodGroup, job.StalenessInfo.TimeStamp)
	updatedStartTime := setPodGroupLastStartTimeStamp(job.PodGroup, job.LastStartTimestamp)
	updatedEvictionTime := setPodGroupLastEvictionTimeStamp(job.PodGroup, job.LastEvictionTimestamp)
	if !updatedStaleTime && !updatedStartTime && !updatedEvictionTime {
		return nil, nil
	}

	patchData, err := getPodGroupPatch(old, job.PodGroup)
	if err != nil {
		return nil, err
	}

	if patchData == nil {
		return nil, nil
	}
	return patchData, nil
}

func (su *defaultStatusUpdater) recordUnschedulablePodGroup(job *podgroup_info.PodGroupInfo) bool {
	var msg string
	msg = common_info.JobFitErrorsToMessage(job.JobFitErrors)
	if su.detailedFitErrors {
		msg = common_info.JobFitErrorsToDetailedMessage(job.JobFitErrors)
	} else {
		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof("Full job fit error: %s", common_info.JobFitErrorsToDetailedMessage(job.JobFitErrors))
		})
	}

	if len(msg) == 0 {
		msg = string(common_info.DefaultPodgroupError)
	}

	msg = su.addNodePoolPrefixIfNeeded(job, msg)
	return su.markPodGroupUnschedulable(job, msg)
}

func (su *defaultStatusUpdater) updatePodGroupSchedulingCondition(
	podGroup *enginev2alpha2.PodGroup, schedulingCondition *enginev2alpha2.SchedulingCondition,
) bool {
	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof(
			"Updating pod group scheduling condition for %s/%s to (%s,nodepool=%s)",
			podGroup.Namespace, podGroup.Name, schedulingCondition.Type, schedulingCondition.NodePool)
	})
	if su.podGroupStatusSSA {
		return setPodGroupSchedulingConditionSSA(podGroup, schedulingCondition)
	}
	return setPodGroupSchedulingCondition(podGroup, schedulingCondition)
}

func (su *defaultStatusUpdater) clearPodGroupSchedulingCondition(job *podgroup_info.PodGroupInfo) bool {
	// Keep the condition until binding is confirmed, so a failed bind still leaves
	// an explanation for why the pods were pending. An allocated/pipelined/binding
	// task has a node assigned by the scheduler but is not yet bound.
	if hasTasksAwaitingBind(job) {
		return false
	}
	if su.podGroupStatusSSA {
		return removeNodePoolSchedulingCondition(job.PodGroup, utils.GetNodePoolNameFromLabels(job.PodGroup.Labels, su.nodePoolLabelKey))
	}
	return removePodGroupSchedulingCondition(job.PodGroup)
}

func (su *defaultStatusUpdater) addNodePoolPrefixIfNeeded(job *podgroup_info.PodGroupInfo, msg string) string {
	schedulingBackoff := utils.GetSchedulingBackoffValue(job.PodGroup.Spec.SchedulingBackoff)
	if schedulingBackoff == utils.SingleSchedulingBackoff {
		messagePrefix := fmt.Sprintf("Node-Pool '%s': ",
			utils.GetNodePoolNameFromLabels(job.PodGroup.Labels, su.nodePoolLabelKey))
		msg = fmt.Sprintf("%s%s", messagePrefix, msg)
	}
	return msg
}

func setPodGroupStaleTimeStamp(podGroup *enginev2alpha2.PodGroup, staleTimeStamp *time.Time) bool {
	if podGroup.Annotations == nil {
		podGroup.Annotations = make(map[string]string)
	}

	if staleTimeStamp == nil {
		if _, found := podGroup.Annotations[commonconstants.StalePodgroupTimeStamp]; !found {
			return false
		}

		delete(podGroup.Annotations, commonconstants.StalePodgroupTimeStamp)
		return true
	}

	currTimeStamp, found := podGroup.Annotations[commonconstants.StalePodgroupTimeStamp]
	if !found {
		podGroup.Annotations[commonconstants.StalePodgroupTimeStamp] = staleTimeStamp.UTC().Format(time.RFC3339)
		return true
	}

	if currTimeStamp == staleTimeStamp.Format(time.RFC3339) {
		return false
	}

	podGroup.Annotations[commonconstants.StalePodgroupTimeStamp] = staleTimeStamp.Format(time.RFC3339)
	return true
}

func setPodGroupLastStartTimeStamp(podGroup *enginev2alpha2.PodGroup, startTimeStamp *time.Time) bool {
	if podGroup.Annotations == nil {
		podGroup.Annotations = make(map[string]string)
	}

	if startTimeStamp == nil {
		if _, found := podGroup.Annotations[commonconstants.LastStartTimeStamp]; !found {
			return false
		}

		delete(podGroup.Annotations, commonconstants.LastStartTimeStamp)
		return true
	}

	currTimeStamp, found := podGroup.Annotations[commonconstants.LastStartTimeStamp]
	if !found {
		podGroup.Annotations[commonconstants.LastStartTimeStamp] = startTimeStamp.UTC().Format(time.RFC3339)
		return true
	}

	if currTimeStamp == startTimeStamp.Format(time.RFC3339) {
		return false
	}

	podGroup.Annotations[commonconstants.LastStartTimeStamp] = startTimeStamp.Format(time.RFC3339)
	return true
}

func setPodGroupLastEvictionTimeStamp(podGroup *enginev2alpha2.PodGroup, evictionTimeStamp *time.Time) bool {
	if podGroup.Annotations == nil {
		podGroup.Annotations = make(map[string]string)
	}

	if evictionTimeStamp == nil {
		if _, found := podGroup.Annotations[commonconstants.LastEvictionTimeStamp]; !found {
			return false
		}

		delete(podGroup.Annotations, commonconstants.LastEvictionTimeStamp)
		return true
	}

	currTimeStamp, found := podGroup.Annotations[commonconstants.LastEvictionTimeStamp]
	if !found {
		podGroup.Annotations[commonconstants.LastEvictionTimeStamp] = evictionTimeStamp.UTC().Format(time.RFC3339)
		return true
	}

	if currTimeStamp == evictionTimeStamp.UTC().Format(time.RFC3339) {
		return false
	}

	podGroup.Annotations[commonconstants.LastEvictionTimeStamp] = evictionTimeStamp.UTC().Format(time.RFC3339)
	return true
}

func setPodGroupSchedulingCondition(podGroup *enginev2alpha2.PodGroup, schedulingCondition *enginev2alpha2.SchedulingCondition) bool {
	currentSchedulingConditionIndex := utils.GetSchedulingConditionIndex(podGroup, schedulingCondition.NodePool)
	lastSchedulingCondition := utils.GetLastSchedulingCondition(podGroup)

	setTransitionID(podGroup, schedulingCondition, lastSchedulingCondition)

	if !shouldUpdateCondition(podGroup, schedulingCondition, lastSchedulingCondition, currentSchedulingConditionIndex) {
		return false
	}

	// BC: older versions of pod group assigner rely on the most recent condition to be the last in the list.
	// We want to squash all conditions of the same node pool and append ours to the end.
	squashAndAppendConditionsForNodepool(podGroup, schedulingCondition)
	return true
}

func setPodGroupSchedulingConditionSSA(podGroup *enginev2alpha2.PodGroup, schedulingCondition *enginev2alpha2.SchedulingCondition) bool {
	lastSchedulingCondition := utils.GetLastSchedulingCondition(podGroup)

	setTransitionID(podGroup, schedulingCondition, lastSchedulingCondition)

	if !shouldUpdateConditionSSA(podGroup, schedulingCondition, lastSchedulingCondition) {
		return false
	}

	// Deduplicate locally; SSA does not guarantee append order on the server.
	// Consumers must select the latest condition by TransitionID, not list position.
	squashAndAppendConditionsForNodepool(podGroup, schedulingCondition)
	return true
}

func setTransitionID(podGroup *enginev2alpha2.PodGroup, schedulingCondition, lastSchedulingCondition *enginev2alpha2.SchedulingCondition) {
	var lastTransitionID uint32 = 0
	if lastSchedulingCondition != nil {
		id, err := strconv.Atoi(lastSchedulingCondition.TransitionID)
		if err != nil || id < 0 {
			log.InfraLogger.Errorf(
				"Failed to parse transition ID for podgroup %s/%s, treating as 0. ID: %s, error: %v",
				podGroup.Namespace, podGroup.Name, lastSchedulingCondition.TransitionID, err)
			id = 0
		}
		lastTransitionID = uint32(id)
	}
	schedulingCondition.TransitionID = fmt.Sprintf("%d", lastTransitionID+1)
}

func shouldUpdateCondition(
	podGroup *enginev2alpha2.PodGroup,
	schedulingCondition, lastSchedulingCondition *enginev2alpha2.SchedulingCondition,
	currentSchedulingConditionIndex int) bool {
	// If the last scheduling condition is the same as the current one, we don't need to update the status.
	if !equalSchedulingConditions(lastSchedulingCondition, schedulingCondition) {
		return true
	}
	// BC: older versions of pod group assigner rely on the most recent condition to be the last in the list.
	// Only if ours is the last we can return false and not update the podgroup.
	return currentSchedulingConditionIndex != len(podGroup.Status.SchedulingConditions)-1
}

func shouldUpdateConditionSSA(podGroup *enginev2alpha2.PodGroup, schedulingCondition, lastSchedulingCondition *enginev2alpha2.SchedulingCondition) bool {
	if !equalSchedulingConditions(lastSchedulingCondition, schedulingCondition) ||
		!reflect.DeepEqual(lastSchedulingCondition.Reasons, schedulingCondition.Reasons) {
		return true
	}
	count := 0
	for _, condition := range podGroup.Status.SchedulingConditions {
		if condition.NodePool == schedulingCondition.NodePool {
			count++
		}
	}
	return count > 1
}

func equalSchedulingConditions(a, b *enginev2alpha2.SchedulingCondition) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Type == b.Type &&
		a.NodePool == b.NodePool &&
		a.Reason == b.Reason &&
		a.Message == b.Message &&
		a.Status == b.Status
}

// bindInFlightStatuses are the states a task is in after the scheduler assigns it
// a node but before binding is confirmed.
var bindInFlightStatuses = []pod_status.PodStatus{
	pod_status.Allocated,
	pod_status.Pipelined,
	pod_status.Binding,
}

func hasTasksAwaitingBind(job *podgroup_info.PodGroupInfo) bool {
	for _, status := range bindInFlightStatuses {
		if len(job.PodStatusIndex[status]) > 0 {
			return true
		}
	}
	return false
}

func removePodGroupSchedulingCondition(podGroup *enginev2alpha2.PodGroup) bool {
	if len(podGroup.Status.SchedulingConditions) == 0 {
		return false
	}
	podGroup.Status.SchedulingConditions = nil
	return true
}

func removeNodePoolSchedulingCondition(podGroup *enginev2alpha2.PodGroup, nodePool string) bool {
	index := utils.GetSchedulingConditionIndex(podGroup, nodePool)
	if index < 0 {
		return false
	}
	conditions := slices.Clone(podGroup.Status.SchedulingConditions)
	podGroup.Status.SchedulingConditions = slices.DeleteFunc(conditions, func(condition enginev2alpha2.SchedulingCondition) bool { return condition.NodePool == nodePool })
	return true
}

func squashAndAppendConditionsForNodepool(podGroup *enginev2alpha2.PodGroup, schedulingCondition *enginev2alpha2.SchedulingCondition) {
	var squashedConditions []enginev2alpha2.SchedulingCondition
	for _, condition := range podGroup.Status.SchedulingConditions {
		if condition.NodePool != schedulingCondition.NodePool {
			squashedConditions = append(squashedConditions, condition)
		}
	}
	schedulingCondition.LastTransitionTime = metav1.Now()
	squashedConditions = append(squashedConditions, *schedulingCondition)
	podGroup.Status.SchedulingConditions = squashedConditions
}

func getPodGroupPatch(old *enginev2alpha2.PodGroup, new *enginev2alpha2.PodGroup) ([]byte, error) {
	origJSON, err := json.Marshal(old)
	if err != nil {
		return nil, err
	}

	mutatedJSON, err := json.Marshal(new)
	if err != nil {
		return nil, err
	}

	patch, err := jsonpatch.CreateMergePatch(origJSON, mutatedJSON)
	if err != nil {
		return nil, err
	}

	if string(patch) == "{}" {
		return nil, nil
	}

	return patch, nil
}

type jsonPatchOperation struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value"`
}

// getPodGroupStatusPatch builds a JSON patch of the scheduler-owned status fields that only applies
// if the pod group still has the scheduling conditions and node pool the update was computed from.
// The conditions list has no list-map keys, so it is tested and written as a whole. A test for null
// matches an absent field.
func getPodGroupStatusPatch(
	podGroup *enginev2alpha2.PodGroup, oldStatus enginev2alpha2.PodGroupStatus, nodePoolLabelKey string,
) ([]byte, error) {
	patch := []jsonPatchOperation{
		{Op: "test", Path: "/metadata/uid", Value: podGroup.UID},
		{Op: "test", Path: "/metadata/deletionTimestamp", Value: podGroup.DeletionTimestamp},
	}
	if nodePoolLabelKey != "" {
		if len(podGroup.Labels) == 0 {
			patch = append(patch, jsonPatchOperation{Op: "test", Path: "/metadata/labels"})
		} else {
			var nodePool any
			if value, found := podGroup.Labels[nodePoolLabelKey]; found {
				nodePool = value
			}
			patch = append(patch, jsonPatchOperation{
				Op: "test", Path: "/metadata/labels/" + jsonPointerEscaper.Replace(nodePoolLabelKey), Value: nodePool,
			})
		}
	}

	conditions := podGroup.Status.SchedulingConditions
	if !reflect.DeepEqual(oldStatus.SchedulingConditions, conditions) {
		var oldConditions any
		if len(oldStatus.SchedulingConditions) > 0 {
			oldConditions = oldStatus.SchedulingConditions
		}
		patch = append(patch, jsonPatchOperation{Op: "test", Path: "/status/schedulingConditions", Value: oldConditions})
		if len(conditions) > 0 {
			patch = append(patch, jsonPatchOperation{Op: "add", Path: "/status/schedulingConditions", Value: conditions})
		} else {
			patch = append(patch, jsonPatchOperation{Op: "remove", Path: "/status/schedulingConditions"})
		}
	}

	if podGroup.Status.SchedulingState != nil &&
		!reflect.DeepEqual(oldStatus.SchedulingState, podGroup.Status.SchedulingState) {
		patch = append(patch, jsonPatchOperation{
			Op: "add", Path: "/status/schedulingState", Value: podGroup.Status.SchedulingState,
		})
	}

	return json.Marshal(patch)
}

var jsonPointerEscaper = strings.NewReplacer("~", "~0", "/", "~1")
