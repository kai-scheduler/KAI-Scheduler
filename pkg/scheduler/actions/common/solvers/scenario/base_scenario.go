// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scenario

import (
	"strings"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

var _ api.ScenarioInfo = &BaseScenario{}

type BaseScenario struct {
	session *framework.Session

	preemptor             *podgroup_info.PodGroupInfo
	victims               map[common_info.PodGroupID]*api.VictimInfo
	pendingTasks          []*pod_info.PodInfo
	potentialVictimsTasks []*pod_info.PodInfo
	recordedVictimsJobs   []*podgroup_info.PodGroupInfo
	recordedVictimsTasks  []*pod_info.PodInfo

	// Deprecated: Use preemptor instead
	victimsJobsTaskGroups map[common_info.PodGroupID][]*podgroup_info.PodGroupInfo

	recordedVictimsRepresentatives []*podgroup_info.PodGroupInfo

	// finalVictimBatches marks batches that may leave their job with no active tasks.
	finalVictimBatches map[*podgroup_info.PodGroupInfo]bool
}

func NewBaseScenario(
	session *framework.Session, originalJob *podgroup_info.PodGroupInfo, pendingTasks []*pod_info.PodInfo, victimsTasks []*pod_info.PodInfo,
	recordedVictimsJobs []*podgroup_info.PodGroupInfo,
) *BaseScenario {
	return newBaseScenario(session, originalJob, pendingTasks, victimsTasks, recordedVictimsJobs, nil)
}

func newBaseScenario(
	session *framework.Session, originalJob *podgroup_info.PodGroupInfo, pendingTasks []*pod_info.PodInfo, victimsTasks []*pod_info.PodInfo,
	recordedVictimsJobs []*podgroup_info.PodGroupInfo, recordedVictimsRepresentatives []*podgroup_info.PodGroupInfo,
) *BaseScenario {
	s := &BaseScenario{
		session:               session,
		preemptor:             originalJob,
		victims:               make(map[common_info.PodGroupID]*api.VictimInfo),
		pendingTasks:          make([]*pod_info.PodInfo, 0),
		potentialVictimsTasks: make([]*pod_info.PodInfo, 0),
		recordedVictimsJobs:   make([]*podgroup_info.PodGroupInfo, len(recordedVictimsJobs)),
		recordedVictimsTasks:  nil,
		victimsJobsTaskGroups: make(map[common_info.PodGroupID][]*podgroup_info.PodGroupInfo),
		finalVictimBatches:    make(map[*podgroup_info.PodGroupInfo]bool),
	}

	for _, task := range pendingTasks {
		s.pendingTasks = append(s.pendingTasks, task)
	}
	for _, task := range victimsTasks {
		s.AddPotentialVictimsTasks([]*pod_info.PodInfo{task})
	}
	for index, recordedVictimJob := range recordedVictimsJobs {
		s.recordedVictimsJobs[index] = recordedVictimJob
		var tasks []*pod_info.PodInfo
		for _, podInfo := range recordedVictimJob.GetAllPodsMap() {
			tasks = append(tasks, podInfo)
		}
		var representative *podgroup_info.PodGroupInfo
		if index < len(recordedVictimsRepresentatives) {
			representative = recordedVictimsRepresentatives[index]
		}
		victimJob := s.appendTasksAsVictimJob(tasks, representative)
		s.recordedVictimsRepresentatives = append(s.recordedVictimsRepresentatives, victimJob)
	}
	s.recordedVictimsTasks = s.RecordedVictimsTasks()

	return s
}

// Deprecated: Use GetPreemptor instead
func (s *BaseScenario) PendingTasks() []*pod_info.PodInfo {
	return s.pendingTasks
}

func (s *BaseScenario) RecordedVictimsTasks() []*pod_info.PodInfo {
	if s.recordedVictimsTasks != nil {
		return s.recordedVictimsTasks
	}

	var recordedVictimsTasks []*pod_info.PodInfo
	for _, victimJob := range s.recordedVictimsJobs {
		for _, podInfo := range victimJob.GetAllPodsMap() {
			recordedVictimsTasks = append(recordedVictimsTasks, podInfo)
		}
	}
	return recordedVictimsTasks
}

func (s *BaseScenario) RecordedVictimsJobs() []*podgroup_info.PodGroupInfo {
	return s.recordedVictimsJobs
}

func (s *BaseScenario) LatestPotentialVictim() *podgroup_info.PodGroupInfo {
	if len(s.potentialVictimsTasks) > 0 {
		return s.getJobForTask(s.potentialVictimsTasks[len(s.potentialVictimsTasks)-1])
	} else {
		return nil
	}
}

func (s *BaseScenario) PotentialVictimsTasks() []*pod_info.PodInfo {
	return s.potentialVictimsTasks
}

// AddPotentialVictimsTasks adds a batch that may be its job's final one.
func (s *BaseScenario) AddPotentialVictimsTasks(tasks []*pod_info.PodInfo) {
	s.AddPotentialVictimsBatch(tasks, true)
}

// AddPotentialVictimsBatch adds one GetTasksToEvict batch. final is false when the job keeps active tasks after it.
func (s *BaseScenario) AddPotentialVictimsBatch(tasks []*pod_info.PodInfo, final bool) {
	s.AddPotentialVictimsTasksWithRepresentative(tasks, nil, final)
}

// AddPotentialVictimsTasksWithRepresentative reuses a representative another scenario built from the same tasks.
func (s *BaseScenario) AddPotentialVictimsTasksWithRepresentative(
	tasks []*pod_info.PodInfo, representative *podgroup_info.PodGroupInfo, final bool,
) {
	if len(tasks) == 0 {
		return
	}

	s.potentialVictimsTasks = append(s.potentialVictimsTasks, tasks...)
	batch := s.appendTasksAsVictimJob(tasks, representative)
	if final {
		s.finalVictimBatches[batch] = true
	}
}

// IsFinalVictimBatch tells whether the batch may leave its job with no active tasks.
func (s *BaseScenario) IsFinalVictimBatch(batch *podgroup_info.PodGroupInfo) bool {
	return s.finalVictimBatches[batch]
}

// appendTasksAsVictimJob clones the representative from tasks unless a matching one is given.
func (s *BaseScenario) appendTasksAsVictimJob(
	tasks []*pod_info.PodInfo, representative *podgroup_info.PodGroupInfo,
) *podgroup_info.PodGroupInfo {
	originalJob := s.getJobForTask(tasks[0])
	job := representative
	if job == nil || len(job.GetAllPodsMap()) != len(tasks) {
		job = originalJob.CloneWithTasks(tasks)
	}

	s.victimsJobsTaskGroups[job.UID] = append(s.victimsJobsTaskGroups[job.UID], job)

	victimTasks := make([]*pod_info.PodInfo, 0)
	victim, found := s.victims[job.UID]
	if found {
		victimTasks = victim.Tasks
	}
	victimTasks = append(victimTasks, tasks...)

	s.victims[job.UID] = &api.VictimInfo{
		Job:   originalJob,
		Tasks: victimTasks,
	}
	return job
}

func (s *BaseScenario) GetVictimJobRepresentativeById(victimPodInfo *pod_info.PodInfo) *podgroup_info.PodGroupInfo {
	jobsWithMatchingId := s.victimsJobsTaskGroups[victimPodInfo.Job]
	for _, jobRepresentative := range jobsWithMatchingId {
		for _, podFromRepresentative := range jobRepresentative.GetAllPodsMap() {
			if victimPodInfo.UID == podFromRepresentative.UID {
				return jobRepresentative
			}
		}
	}
	return nil
}

func (s *BaseScenario) String() string {
	stringBuilder := strings.Builder{}
	stringBuilder.WriteString("Pending tasks:")
	for _, task := range s.pendingTasks {
		stringBuilder.WriteString(task.Namespace)
		stringBuilder.WriteString("/")
		stringBuilder.WriteString(task.Name)
		stringBuilder.WriteString(" ")
	}

	stringBuilder.WriteString("\t Recorded victim jobs:")
	for _, victim := range s.recordedVictimsJobs {
		stringBuilder.WriteString(victim.Namespace)
		stringBuilder.WriteString("/")
		stringBuilder.WriteString(victim.Name)
		stringBuilder.WriteString(" ")
	}

	stringBuilder.WriteString("\t Potential victim tasks:")
	for _, victim := range s.potentialVictimsTasks {
		stringBuilder.WriteString(victim.Namespace)
		stringBuilder.WriteString("/")
		stringBuilder.WriteString(victim.Name)
		stringBuilder.WriteString(" ")
	}

	return stringBuilder.String()
}

func (s *BaseScenario) getJobForTask(task *pod_info.PodInfo) *podgroup_info.PodGroupInfo {
	return s.session.ClusterInfo.PodGroupInfos[task.Job]
}

func (s *BaseScenario) GetPreemptor() *podgroup_info.PodGroupInfo {
	return s.preemptor
}

func (s *BaseScenario) GetVictims() map[common_info.PodGroupID]*api.VictimInfo {
	for _, victim := range s.victims {
		for i, task := range victim.Tasks {
			ogTask := s.getJobForTask(task).GetAllPodsMap()[task.UID]
			victim.Tasks[i] = ogTask
		}
	}
	return s.victims
}
