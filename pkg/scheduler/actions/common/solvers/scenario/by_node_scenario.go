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
}

func NewByNodeScenario(
	session *framework.Session, originalJob *podgroup_info.PodGroupInfo, pendingTasks []*pod_info.PodInfo,
	potentialVictimsTasks []*pod_info.PodInfo, recordedVictimsJobs []*podgroup_info.PodGroupInfo,
) *ByNodeScenario {
	simpleScenario := NewBaseScenario(session, originalJob, pendingTasks, potentialVictimsTasks, recordedVictimsJobs)

	bns := &ByNodeScenario{
		BaseScenario:               simpleScenario,
		potentialVictimsJobsByNode: map[string][]common_info.PodGroupID{},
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
	batches := bns.victimsJobsTaskGroups[jobID]
	var picked, rest []*pod_info.PodInfo
	batched := map[common_info.PodID]bool{}
	lastPicked := false
	for i, batch := range batches {
		tasks := maps.Values(batch.GetAllPodsMap())
		switch {
		case hasTaskOnNodes(tasks, nodeSet):
			picked = append(picked, tasks...)
			markBatched(batched, tasks, true)
			lastPicked = i == len(batches)-1
		case slices.Contains(bns.recordedVictimsRepresentatives, batch):
			markBatched(batched, tasks, true)
		default:
			rest = append(rest, tasks...)
			markBatched(batched, tasks, false)
		}
	}

	if lastPicked && len(rest) > 0 && bns.leavesJobStale(jobID, batched) {
		return append(picked, rest...)
	}
	return picked
}

func (bns *ByNodeScenario) leavesJobStale(jobID common_info.PodGroupID, batched map[common_info.PodID]bool) bool {
	job, found := bns.session.ClusterInfo.PodGroupInfos[jobID]
	if !found || job.IsStale() {
		return false
	}
	var left []*pod_info.PodInfo
	for uid, task := range job.GetAllPodsMap() {
		if !pod_status.IsActiveAllocatedStatus(task.Status) {
			continue
		}
		evicted, inBatch := batched[uid]
		if !inBatch {
			return false
		}
		if !evicted {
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

func markBatched(batched map[common_info.PodID]bool, tasks []*pod_info.PodInfo, evicted bool) {
	for _, task := range tasks {
		batched[task.UID] = evicted
	}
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
