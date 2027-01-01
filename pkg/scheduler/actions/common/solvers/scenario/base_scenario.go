// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scenario

import (
	"strings"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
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
	// victimRepresentatives maps each victim task to the first of victimsJobsTaskGroups' representatives that
	// holds it, so a lookup does not scan every representative of an elastic job added one task at a time.
	victimRepresentatives map[common_info.PodID]*podgroup_info.PodGroupInfo

	recordedVictimsRepresentatives []*podgroup_info.PodGroupInfo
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
		victimRepresentatives: make(map[common_info.PodID]*podgroup_info.PodGroupInfo),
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

func (s *BaseScenario) AddPotentialVictimsTasks(tasks []*pod_info.PodInfo) {
	if len(tasks) == 0 {
		return
	}

	s.potentialVictimsTasks = append(s.potentialVictimsTasks, tasks...)
	s.appendTasksAsVictimJob(tasks, nil)
}

// AddPotentialVictimsTasksWithRepresentative reuses a representative another scenario built from the same tasks.
func (s *BaseScenario) AddPotentialVictimsTasksWithRepresentative(
	tasks []*pod_info.PodInfo, representative *podgroup_info.PodGroupInfo,
) {
	if len(tasks) == 0 {
		return
	}

	s.potentialVictimsTasks = append(s.potentialVictimsTasks, tasks...)
	s.appendTasksAsVictimJob(tasks, representative)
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
	for podID := range job.GetAllPodsMap() {
		if _, found := s.victimRepresentatives[podID]; !found {
			s.victimRepresentatives[podID] = job
		}
	}

	victim, found := s.victims[job.UID]
	if !found {
		victim = &api.VictimInfo{Job: originalJob}
		s.victims[job.UID] = victim
	}
	victim.Tasks = append(victim.Tasks, tasks...)
	recordPipelinedVictimCharges(victim, tasks, originalJob.PodStatusIndex[pod_status.Pipelined])
	return job
}

func recordPipelinedVictimCharges(victim *api.VictimInfo, tasks []*pod_info.PodInfo, pipelined pod_info.PodsMap) {
	for _, task := range tasks {
		original, found := pipelined[task.UID]
		if !found {
			continue
		}
		if victim.PipelinedBeforeSimulation == nil {
			victim.PipelinedBeforeSimulation = make(map[common_info.PodID]resource_info.ResourceVector)
		}
		victim.PipelinedBeforeSimulation[task.UID] = original.AcceptedResourceVector.Clone()
	}
}

func (s *BaseScenario) GetVictimJobRepresentativeById(victimPodInfo *pod_info.PodInfo) *podgroup_info.PodGroupInfo {
	representative := s.victimRepresentatives[victimPodInfo.UID]
	if representative == nil || representative.UID != victimPodInfo.Job {
		return nil
	}
	return representative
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
