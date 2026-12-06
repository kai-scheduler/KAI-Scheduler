// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
)

// Only the default generator's peek of the first single-task batch can use the
// unit shortcut. A custom or later single victim still needs priority scoring.
func (s *JobSolver) firstUnitScenario(candidate *scenario.ByNodeScenario) bool {
	tasks := candidate.PotentialVictimsTasks()
	return s.firstUnitVictim != "" && len(candidate.PendingTasks()) == 1 &&
		len(candidate.RecordedVictimsTasks()) == 0 && len(tasks) == 1 && tasks[0].UID == s.firstUnitVictim
}

// A unit success needs the first eligible victim, not a mutable copy of every
// queue entry. Failed plans resume ordinary search against the same frozen heap.
func (g *VictimBundleGenerator) peekUnitVictim() bool {
	if g.ctx.PeekVictim == nil || len(g.ctx.RecordedVictimsJobs) != 0 || len(g.ctx.RecordedVictimsTasks) != 0 {
		return false
	}
	pending := podgroup_info.GetTasksToAllocate(g.ctx.PartialPendingJob, g.ctx.Session.SubGroupOrderFn,
		g.ctx.Session.TaskOrderFn, podgroup_info.PartialTaskAllocation)
	if len(pending) != 1 {
		return false
	}
	job := g.ctx.PeekVictim()
	if job == nil || len(job.GetAllPodsMap()) != 1 {
		return false
	}
	tasks, more := podgroup_info.GetTasksToEvict(job, g.ctx.Session.SubGroupOrderFn, g.ctx.Session.TaskOrderFn)
	if len(tasks) != 1 || more {
		return false
	}
	g.pending = pending
	batch := searchVictimBatch{tasks: tasks,
		gpu: tasks[0].AcceptedGpuRequirement.GetGpusQuota(),
		cpu: tasks[0].ResReqVector.Get(resource_info.CPUIndex)}
	if !g.unitCapacity(batch) {
		return false
	}
	candidate := g.baseScenario().NewSubScenario()
	candidate.AddPotentialVictimsTasksWithRepresentative(tasks, job.CloneWithTasks(tasks))
	if g.stopped() || !g.valid(candidate) {
		return false
	}
	g.fastCandidate = candidate
	return true
}
