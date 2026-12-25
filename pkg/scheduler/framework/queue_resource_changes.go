// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"

type QueueResourceChanges struct {
	ssn     *Session
	changes []common_info.QueueID
}

func NewQueueResourceChanges(ssn *Session) *QueueResourceChanges {
	tracker := &QueueResourceChanges{ssn: ssn}
	ssn.AddEventHandler(&EventHandler{
		AllocateFunc:   tracker.record,
		DeallocateFunc: tracker.record,
	})
	return tracker
}

func (tracker *QueueResourceChanges) Len() int {
	if tracker == nil {
		return 0
	}
	return len(tracker.changes)
}

func (tracker *QueueResourceChanges) ChangesFrom(index int) []common_info.QueueID {
	if tracker == nil {
		return nil
	}
	return tracker.changes[index:]
}

func (tracker *QueueResourceChanges) record(event *Event) {
	if job := tracker.ssn.ClusterInfo.PodGroupInfos[event.Task.Job]; job != nil {
		tracker.changes = append(tracker.changes, job.Queue)
	}
}
