// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package utils

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/scheduler_util"
)

// ScenarioJobOrder yields allocation attempts while retaining all queue heads
// that can change the order among participants.
type ScenarioJobOrder struct {
	queues          JobsOrderByQueues
	remaining       map[common_info.PodGroupID]*podgroup_info.PodGroupInfo
	remainingByLeaf map[common_info.QueueID]int
}

// NewScenarioJobOrder builds the legacy queues and takes ownership of the
// participant map. Jobs includes the same representative for each participant.
func NewScenarioJobOrder(
	ssn *framework.Session,
	jobs, participants map[common_info.PodGroupID]*podgroup_info.PodGroupInfo,
) *ScenarioJobOrder {
	queues := NewJobsOrderByQueues(ssn, JobsOrderInitOptions{MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite})
	queues.InitializeWithJobs(jobs)
	return newScenarioJobOrder(queues, participants)
}

func newScenarioJobOrder(
	queues JobsOrderByQueues, participants map[common_info.PodGroupID]*podgroup_info.PodGroupInfo,
) *ScenarioJobOrder {
	remainingByLeaf := make(map[common_info.QueueID]int)
	for uid, job := range participants {
		if !queues.isReachableScenarioLeaf(job.Queue) {
			delete(participants, uid)
			continue
		}
		remainingByLeaf[job.Queue]++
	}
	return &ScenarioJobOrder{queues: queues, remaining: participants, remainingByLeaf: remainingByLeaf}
}

func (jo *JobsOrderByQueues) isReachableScenarioLeaf(queueID common_info.QueueID) bool {
	leaf := jo.queueNodes[queueID]
	if leaf == nil || !leaf.isLeaf {
		return false
	}
	for node, depth := leaf, 0; node != nil && depth < len(jo.queueNodes); node, depth = node.parent, depth+1 {
		if node.queue.ParentQueue == "" {
			return true
		}
	}
	return false
}

// PopNextJob selects the next participant using the current simulation state.
func (order *ScenarioJobOrder) PopNextJob() *podgroup_info.PodGroupInfo {
	if len(order.remaining) == 0 {
		return nil
	}
	// Unrelated jobs can only affect which participant goes first while
	// multiple participants remain.
	if len(order.remaining) == 1 {
		for uid, job := range order.remaining {
			delete(order.remaining, uid)
			return job
		}
	}

	pop := order.queues.PopNextJob
	if len(order.remainingByLeaf) == 1 {
		// Other leaves can only delay this leaf. Its live heap still determines
		// the order within it, including comparator inputs changed by simulation.
		for queueID := range order.remainingByLeaf {
			leaf := order.queues.queueNodes[queueID]
			pop = func() *podgroup_info.PodGroupInfo {
				job, _ := leaf.children.Pop().(*podgroup_info.PodGroupInfo)
				return job
			}
		}
	}
	for job := pop(); job != nil; job = pop() {
		if _, participant := order.remaining[job.UID]; !participant {
			continue
		}
		delete(order.remaining, job.UID)
		order.remainingByLeaf[job.Queue]--
		if order.remainingByLeaf[job.Queue] == 0 {
			delete(order.remainingByLeaf, job.Queue)
		}
		return job
	}
	return nil
}
