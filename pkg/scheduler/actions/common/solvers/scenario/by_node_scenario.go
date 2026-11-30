// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scenario

import (
	"golang.org/x/exp/maps"
	"golang.org/x/exp/slices"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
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

// VictimsTasksFromNodes returns the potential victim batches with a pod on one of the nodes.
// Recorded victims are left out: the scenario already holds them.
func (bns *ByNodeScenario) VictimsTasksFromNodes(nodeNames []string) []*pod_info.PodInfo {
	var tasks []*pod_info.PodInfo
	for _, jobID := range bns.potentialVictimsJobsFromNodes(nodeNames) {
		for _, batch := range bns.victimsJobsTaskGroups[jobID] {
			if !hasTaskOnNodes(batch, nodeNames) || slices.Contains(bns.recordedVictimsRepresentatives, batch) {
				continue
			}
			for _, task := range batch.GetAllPodsMap() {
				tasks = append(tasks, task)
			}
		}
	}
	return tasks
}

func hasTaskOnNodes(batch *podgroup_info.PodGroupInfo, nodeNames []string) bool {
	for _, task := range batch.GetAllPodsMap() {
		if slices.Contains(nodeNames, task.NodeName) {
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
