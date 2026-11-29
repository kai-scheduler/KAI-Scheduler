// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scenario

import (
	"golang.org/x/exp/maps"
	"golang.org/x/exp/slices"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

var _ api.ScenarioInfo = &ByNodeScenario{}

type ByNodeScenario struct {
	*BaseScenario

	potentialVictimsJobsByNode map[string][]common_info.PodGroupID
	// nonFinalBatches leave their job with active tasks, so they cannot make it stale.
	nonFinalBatches map[*podgroup_info.PodGroupInfo]bool
}

func NewByNodeScenario(
	session *framework.Session, originalJob *podgroup_info.PodGroupInfo, pendingTasks []*pod_info.PodInfo,
	potentialVictimsTasks []*pod_info.PodInfo, recordedVictimsJobs []*podgroup_info.PodGroupInfo,
) *ByNodeScenario {

	simpleScenario := NewBaseScenario(session, originalJob, pendingTasks, potentialVictimsTasks, recordedVictimsJobs)

	bns := &ByNodeScenario{
		BaseScenario:               simpleScenario,
		potentialVictimsJobsByNode: map[string][]common_info.PodGroupID{},
		nonFinalBatches:            map[*podgroup_info.PodGroupInfo]bool{},
	}

	for _, task := range potentialVictimsTasks {
		bns.addPotentialVictimTask(task)
	}

	return bns
}

// NewSubScenario starts an empty scenario that reuses the recorded victim representatives.
func (bns *ByNodeScenario) NewSubScenario() *ByNodeScenario {
	return &ByNodeScenario{
		BaseScenario: newBaseScenario(bns.session, bns.preemptor, bns.pendingTasks, nil,
			bns.recordedVictimsJobs, bns.recordedVictimsRepresentatives),
		potentialVictimsJobsByNode: map[string][]common_info.PodGroupID{},
		nonFinalBatches:            map[*podgroup_info.PodGroupInfo]bool{},
	}
}

func (bns *ByNodeScenario) addPotentialVictimTask(task *pod_info.PodInfo) {
	if !slices.Contains(bns.potentialVictimsJobsByNode[task.NodeName], task.Job) {
		bns.potentialVictimsJobsByNode[task.NodeName] = append(bns.potentialVictimsJobsByNode[task.NodeName], task.Job)
	}
}

func (bns *ByNodeScenario) AddPotentialVictimsTasks(tasks []*pod_info.PodInfo) {
	bns.BaseScenario.AddPotentialVictimsTasks(tasks)

	for _, task := range tasks {
		bns.addPotentialVictimTask(task)
	}
}

// AddPotentialVictimsBatch adds one GetTasksToEvict batch. final is false when the job keeps active tasks after it.
func (bns *ByNodeScenario) AddPotentialVictimsBatch(tasks []*pod_info.PodInfo, final bool) {
	bns.AddPotentialVictimsTasks(tasks)
	if !final && len(tasks) > 0 {
		batches := bns.victimsJobsTaskGroups[tasks[0].Job]
		bns.nonFinalBatches[batches[len(batches)-1]] = true
	}
}

func (bns *ByNodeScenario) AddPotentialVictimsTasksWithRepresentative(
	tasks []*pod_info.PodInfo, representative *podgroup_info.PodGroupInfo,
) {
	bns.BaseScenario.AddPotentialVictimsTasksWithRepresentative(tasks, representative)

	for _, task := range tasks {
		bns.addPotentialVictimTask(task)
	}
}

func (bns *ByNodeScenario) VictimsTasksFromNodes(nodeNames []string) []*pod_info.PodInfo {
	nodeSet := make(map[string]struct{}, len(nodeNames))
	for _, n := range nodeNames {
		nodeSet[n] = struct{}{}
	}

	var tasks []*pod_info.PodInfo
	for _, jobID := range bns.potentialVictimsJobsFromNodes(nodeNames) {
		tasks = append(tasks, bns.jobVictimsFromNodes(jobID, nodeSet)...)
	}
	return tasks
}

func (bns *ByNodeScenario) jobVictimsFromNodes(
	jobID common_info.PodGroupID, nodeSet map[string]struct{},
) []*pod_info.PodInfo {
	var picked, rest, recorded []*pod_info.PodInfo
	finalPicked := false
	for _, batch := range bns.victimsJobsTaskGroups[jobID] {
		tasks := maps.Values(batch.GetAllPodsMap())
		switch {
		case slices.Contains(bns.recordedVictimsRepresentatives, batch):
			recorded = append(recorded, tasks...)
		case hasTaskOnNodes(tasks, nodeSet):
			picked = append(picked, tasks...)
			finalPicked = finalPicked || !bns.nonFinalBatches[batch]
		default:
			rest = append(rest, tasks...)
		}
	}

	// Only the final batch can leave the job below its gang minimum.
	if finalPicked && len(rest) > 0 && bns.leavesJobStale(jobID, picked, recorded) {
		return append(picked, rest...)
	}
	return picked
}

func (bns *ByNodeScenario) leavesJobStale(jobID common_info.PodGroupID, evicted ...[]*pod_info.PodInfo) bool {
	job, found := bns.session.ClusterInfo.PodGroupInfos[jobID]
	if !found || job.IsStale() {
		return false
	}
	evictedUIDs := map[common_info.PodID]struct{}{}
	for _, tasks := range evicted {
		for _, task := range tasks {
			evictedUIDs[task.UID] = struct{}{}
		}
	}
	var left []*pod_info.PodInfo
	for uid, task := range job.GetAllPodsMap() {
		if _, isEvicted := evictedUIDs[uid]; !isEvicted && pod_status.IsActiveAllocatedStatus(task.Status) {
			left = append(left, task)
		}
	}
	return job.CloneWithTasks(left).IsStale()
}

func hasTaskOnNodes(tasks []*pod_info.PodInfo, nodeSet map[string]struct{}) bool {
	for _, task := range tasks {
		if _, found := nodeSet[task.NodeName]; found {
			return true
		}
	}
	return false
}

func (bns *ByNodeScenario) potentialVictimsJobsFromNodes(nodeNames []string) []common_info.PodGroupID {
	victimsJobs := map[common_info.PodGroupID]bool{}
	for _, node := range nodeNames {
		for _, jobID := range bns.potentialVictimsJobsByNode[node] {
			victimsJobs[jobID] = true
		}
	}

	return maps.Keys(victimsJobs)
}
