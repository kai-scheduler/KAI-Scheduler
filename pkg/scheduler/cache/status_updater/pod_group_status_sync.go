// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package status_updater

import (
	"reflect"
	"slices"
	"strconv"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/utils"
	commonconstants "github.com/kai-scheduler/api/constants"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

type podGroupStatusSyncResult string

const (
	snapshotStatusIsOlder podGroupStatusSyncResult = "snapshotStatusIsOlder"
	equalStatuses         podGroupStatusSyncResult = "equalStatuses"
	updateRequestIsOlder  podGroupStatusSyncResult = "updateRequestIsOlder"
)

func (su *defaultStatusUpdater) SyncPodGroupsWithPendingUpdates(podGroups []*enginev2alpha2.PodGroup) {
	usedKeys := make(map[updatePayloadKey]bool, len(podGroups))
	for i := range podGroups {
		key := su.keyForPodGroupPayload(podGroups[i].Name, podGroups[i].Namespace, podGroups[i].UID)
		usedKeys[key] = true
		pgLatestUpdate, inFlightUpdateFound, appliedUpdateFound := su.getLatestPgUpdate(key)
		if !inFlightUpdateFound && !appliedUpdateFound {
			continue
		}
		podGroup := pgLatestUpdate.object.(*enginev2alpha2.PodGroup)
		if !inFlightUpdateFound && pgLatestUpdate.isSupersededBy(podGroups[i]) {
			su.appliedPodGroupUpdates.CompareAndDelete(key, pgLatestUpdate)
			continue
		}
		podGroupsyncResults := su.syncPodGroup(podGroup, podGroups[i])
		// Delete the inflight update if it was applied + the pod group in the lister matches the inFlight
		if podGroupsyncResults != snapshotStatusIsOlder && appliedUpdateFound {
			su.appliedPodGroupUpdates.CompareAndDelete(key, pgLatestUpdate)
		} else if podGroupsyncResults == updateRequestIsOlder && inFlightUpdateFound {
			su.inFlightPodGroups.CompareAndDelete(key, pgLatestUpdate)
		}
	}

	// Cleanup podGroups that don't comeup anymore
	su.cleanUpdatesForNonSeenPodGroups(usedKeys)
}

func (u *inflightUpdate) isSupersededBy(live *enginev2alpha2.PodGroup) bool {
	base := u.object.(*enginev2alpha2.PodGroup)
	if live.ResourceVersion == base.ResourceVersion {
		return false
	}
	return !slices.Contains(u.writtenResourceVersions, live.ResourceVersion)
}

func (su *defaultStatusUpdater) getLatestPgUpdate(key updatePayloadKey) (*inflightUpdate, bool, bool) {
	inflightPgUpdate, inFlightUpdateFound := su.inFlightPodGroups.Load(key)
	appliedPgUpdate, appliedUpdateFound := su.appliedPodGroupUpdates.Load(key)
	var pgLatestUpdate *inflightUpdate
	if inFlightUpdateFound {
		pgLatestUpdate = inflightPgUpdate.(*inflightUpdate)
	} else if appliedUpdateFound {
		pgLatestUpdate = appliedPgUpdate.(*inflightUpdate)
	}
	return pgLatestUpdate, inFlightUpdateFound, appliedUpdateFound
}

func (su *defaultStatusUpdater) cleanUpdatesForNonSeenPodGroups(usedKeys map[updatePayloadKey]bool) {
	su.inFlightPodGroups.Range(func(key any, update any) bool {
		if _, found := usedKeys[key.(updatePayloadKey)]; !found {
			su.inFlightPodGroups.CompareAndDelete(key, update)
		}
		return true
	})
	su.appliedPodGroupUpdates.Range(func(key any, update any) bool {
		if _, found := usedKeys[key.(updatePayloadKey)]; !found {
			su.appliedPodGroupUpdates.CompareAndDelete(key, update)
		}
		return true
	})
}

func (su *defaultStatusUpdater) syncPodGroup(inFlightPodGroup, snapshotPodGroup *enginev2alpha2.PodGroup) podGroupStatusSyncResult {
	if su.podGroupStatusSSA && !schedulingInputsEqual(inFlightPodGroup, snapshotPodGroup) {
		return updateRequestIsOlder
	}
	staleTimeStampUpdated := false
	if snapshotPodGroup.Annotations[commonconstants.StalePodgroupTimeStamp] == inFlightPodGroup.Annotations[commonconstants.StalePodgroupTimeStamp] {
		staleTimeStampUpdated = true
	} else {
		syncAnnotation(snapshotPodGroup, inFlightPodGroup, commonconstants.StalePodgroupTimeStamp)
	}
	lastStartTimestampUpdated := false
	if snapshotPodGroup.Annotations[commonconstants.LastStartTimeStamp] == inFlightPodGroup.Annotations[commonconstants.LastStartTimeStamp] {
		lastStartTimestampUpdated = true
	} else {
		syncAnnotation(snapshotPodGroup, inFlightPodGroup, commonconstants.LastStartTimeStamp)
	}

	var statusComparison podGroupStatusSyncResult
	if su.podGroupStatusSSA {
		statusComparison = su.syncNodePoolStatus(inFlightPodGroup, snapshotPodGroup)
	} else {
		statusComparison = compareSchedulingConditions(inFlightPodGroup, snapshotPodGroup)
		if statusComparison == equalStatuses || statusComparison == snapshotStatusIsOlder {
			snapshotPodGroup.Status.SchedulingConditions = inFlightPodGroup.Status.SchedulingConditions
		}
	}
	if statusComparison == equalStatuses && (!lastStartTimestampUpdated || !staleTimeStampUpdated) {
		statusComparison = snapshotStatusIsOlder
	}
	return statusComparison
}

func (su *defaultStatusUpdater) syncNodePoolStatus(inFlightPodGroup, snapshotPodGroup *enginev2alpha2.PodGroup) podGroupStatusSyncResult {
	nodePool := utils.GetNodePoolNameFromLabels(inFlightPodGroup.Labels, su.nodePoolLabelKey)
	statusComparison := compareNodePoolSchedulingConditions(inFlightPodGroup, snapshotPodGroup, nodePool)

	if statusComparison == equalStatuses || statusComparison == snapshotStatusIsOlder {
		removeNodePoolSchedulingCondition(snapshotPodGroup, nodePool)
		if condition := conditionForNodePool(inFlightPodGroup, nodePool); condition != nil {
			snapshotPodGroup.Status.SchedulingConditions = append(snapshotPodGroup.Status.SchedulingConditions, *condition.DeepCopy())
		}
		if inFlightPodGroup.Status.SchedulingState != nil {
			if !reflect.DeepEqual(inFlightPodGroup.Status.SchedulingState, snapshotPodGroup.Status.SchedulingState) {
				statusComparison = snapshotStatusIsOlder
			}
			snapshotPodGroup.Status.SchedulingState = inFlightPodGroup.Status.SchedulingState.DeepCopy()
		}
	}
	return statusComparison
}

// syncAnnotation removes the key when absent from the in-flight pod group, so no "" value is
// written that a later JSON patch would try to remove from a server object that lacks the key.
func syncAnnotation(snapshotPodGroup, inFlightPodGroup *enginev2alpha2.PodGroup, key string) {
	value, found := inFlightPodGroup.Annotations[key]
	if !found {
		delete(snapshotPodGroup.Annotations, key)
		return
	}
	if snapshotPodGroup.Annotations == nil {
		snapshotPodGroup.Annotations = make(map[string]string)
	}
	snapshotPodGroup.Annotations[key] = value
}

func compareNodePoolSchedulingConditions(inFlightPodGroup, snapshotPodGroup *enginev2alpha2.PodGroup, nodePool string) podGroupStatusSyncResult {
	lastSchedulingCondition := conditionForNodePool(inFlightPodGroup, nodePool)
	currentLastSchedulingCondition := conditionForNodePool(snapshotPodGroup, nodePool)

	if currentLastSchedulingCondition == nil && lastSchedulingCondition == nil {
		return equalStatuses
	}
	if currentLastSchedulingCondition == nil {
		return snapshotStatusIsOlder
	}
	if lastSchedulingCondition == nil {
		return snapshotStatusIsOlder
	}

	currentID, currentErr := strconv.Atoi(currentLastSchedulingCondition.TransitionID)
	lastID, lastErr := strconv.Atoi(lastSchedulingCondition.TransitionID)

	// If an ID is invalid, use the other condition as the "newer" one
	if currentErr != nil {
		return snapshotStatusIsOlder
	} else if lastErr != nil {
		return updateRequestIsOlder
	}

	// Compare valid IDs
	switch {
	case lastID > currentID || currentID == 0:
		return snapshotStatusIsOlder
	case lastID == currentID:
		return equalStatuses
	default: // lastID < currentID
		return updateRequestIsOlder
	}
}

func compareSchedulingConditions(inFlightPodGroup, snapshotPodGroup *enginev2alpha2.PodGroup) podGroupStatusSyncResult {
	lastSchedulingCondition := utils.GetLastSchedulingCondition(inFlightPodGroup)
	currentLastSchedulingCondition := utils.GetLastSchedulingCondition(snapshotPodGroup)

	if currentLastSchedulingCondition == nil && lastSchedulingCondition == nil {
		return equalStatuses
	}
	if currentLastSchedulingCondition == nil {
		return snapshotStatusIsOlder
	}
	if lastSchedulingCondition == nil {
		return updateRequestIsOlder
	}

	currentID, currentErr := strconv.Atoi(currentLastSchedulingCondition.TransitionID)
	lastID, lastErr := strconv.Atoi(lastSchedulingCondition.TransitionID)

	// If an ID is invalid, use the other condition as the "newer" one
	if currentErr != nil {
		return snapshotStatusIsOlder
	} else if lastErr != nil {
		return updateRequestIsOlder
	}

	// Compare valid IDs
	switch {
	case lastID > currentID || currentID == 0:
		return snapshotStatusIsOlder
	case lastID == currentID:
		return equalStatuses
	default: // lastID < currentID
		return updateRequestIsOlder
	}
}
