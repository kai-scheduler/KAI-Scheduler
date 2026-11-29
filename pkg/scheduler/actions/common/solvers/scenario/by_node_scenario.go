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

// VictimsTasksFromNodes returns the victim batches that have a pod on one of the given nodes.
// A job's batches come from repeated GetTasksToEvict calls: surplus pods first, then the
// rest of the job as one final batch. If that final batch is picked, the whole job is
// returned, so its surplus on other nodes is not left running below minAvailable.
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
	var selected []*pod_info.PodInfo
	finalBatchSelected := false
	for i, batch := range batches {
		batchTasks := maps.Values(batch.GetAllPodsMap())
		if hasTaskOnNodes(batchTasks, nodeSet) {
			selected = append(selected, batchTasks...)
			finalBatchSelected = i == len(batches)-1
		}
	}

	if !finalBatchSelected || !bns.batchesCoverJob(jobID, batches) {
		return selected
	}
	var all []*pod_info.PodInfo
	for _, batch := range batches {
		all = append(all, maps.Values(batch.GetAllPodsMap())...)
	}
	return all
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

// batchesCoverJob reports whether the batches hold every active pod of the job. When they do,
// the last batch is the job's final eviction and not just one more surplus pod.
func (bns *ByNodeScenario) batchesCoverJob(jobID common_info.PodGroupID, batches []*podgroup_info.PodGroupInfo) bool {
	job, found := bns.session.ClusterInfo.PodGroupInfos[jobID]
	if !found {
		return false
	}
	inBatches := map[common_info.PodID]struct{}{}
	for _, batch := range batches {
		for uid := range batch.GetAllPodsMap() {
			inBatches[uid] = struct{}{}
		}
	}
	for uid, task := range job.GetAllPodsMap() {
		if !pod_status.IsActiveAllocatedStatus(task.Status) {
			continue
		}
		if _, found := inBatches[uid]; !found {
			return false
		}
	}
	return true
}
