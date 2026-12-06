// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"math"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

// fallbackGPUCapacity rejects only ordinary whole-GPU plans whose optimistic
// cluster-wide capacity cannot meet total demand. baselineGPU already includes
// all idle/releasing nodes and recorded victims, minus pending demand. Including
// inaccessible nodes only overestimates capacity. Device-dependent modes retain
// the original simulation path, rather than assuming scalar equivalence.
func (g *VictimBundleGenerator) fallbackGPUCapacity(sn *scenario.ByNodeScenario) bool {
	for _, task := range g.pending {
		if !plainWholeGPU(task.GpuRequirement) || len(task.FractionalGpuGroups) != 0 || len(task.ResourceClaimInfo) != 0 || task.ExtendedResourceClaim != nil {
			return true
		}
	}
	for _, task := range g.recordedTasks {
		if !wholeGPUVictim(task) {
			return true
		}
	}
	remaining := g.baselineGPU
	for _, task := range sn.PotentialVictimsTasks() {
		if !wholeGPUVictim(task) {
			return true
		}
		remaining += task.AcceptedGpuRequirement.GetGpusQuota()
	}
	if remaining < -1e-9 && g.ctx != nil && (g.ctx.ActionType == framework.Reclaim || g.ctx.ActionType == framework.Preempt) {
		for uid, victim := range sn.GetVictims() {
			job := g.ctx.Session.ClusterInfo.PodGroupInfos[uid]
			if job != nil && len(victim.Tasks) < len(job.GetAllPodsMap()) {
				// JobSolver may complete a partially selected stale gang with
				// additional victims. This pre-completion bound cannot reject it.
				return true
			}
		}
	}
	return remaining >= -1e-9
}

func plainWholeGPU(requirement resource_info.GpuResourceRequirement) bool {
	return requirement.GpuMemory() == 0 && len(requirement.MigResources()) == 0 && len(requirement.DraGpuCounts()) == 0 &&
		(requirement.GetGpusQuota() == 0 || requirement.GpuFractionalPortion() == 1)
}
func wholeGPUVictim(task *pod_info.PodInfo) bool {
	return plainWholeGPU(task.GpuRequirement) && plainWholeGPU(task.AcceptedGpuRequirement) &&
		len(task.FractionalGpuGroups) == 0 && len(task.ResourceClaimInfo) == 0 && task.ExtendedResourceClaim == nil
}

// A qualifying unit plan only needs local scalar accounting before the retained
// filters and simulator. Defer the redundant all-node capacity pass until search
// actually needs the alternative frontier.
func (g *VictimBundleGenerator) unitCapacity(batch searchVictimBatch) bool {
	node := g.ctx.Session.ClusterInfo.Nodes[batch.tasks[0].NodeName]
	if node == nil {
		return false
	}
	task := g.pending[0]
	return nodeIdleOrReleasingGpus(node)+batch.gpu+1e-9 >= task.GpuRequirement.GetGpusQuota() &&
		node.IdleVector.Get(resource_info.CPUIndex)+node.ReleasingVector.Get(resource_info.CPUIndex)+batch.cpu+1e-9 >= task.ResReqVector.Get(resource_info.CPUIndex)
}

func (g *VictimBundleGenerator) initializeCapacity() {
	if g.scalarReady {
		return
	}
	g.scalarReady = true
	for _, node := range g.ctx.Session.ClusterInfo.Nodes {
		g.baselineGPU += math.Max(0, nodeIdleOrReleasingGpus(node))
		g.baselineCPU += math.Max(0, node.IdleVector.Get(resource_info.CPUIndex)+node.ReleasingVector.Get(resource_info.CPUIndex))
	}
	for _, task := range g.recordedTasks {
		g.baselineGPU += task.AcceptedGpuRequirement.GetGpusQuota()
		g.baselineCPU += task.ResReqVector.Get(resource_info.CPUIndex)
	}
	for _, task := range g.pending {
		g.baselineGPU -= task.GpuRequirement.GetGpusQuota()
		g.baselineCPU -= task.ResReqVector.Get(resource_info.CPUIndex)
	}
}
