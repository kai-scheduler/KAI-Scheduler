/*
Copyright 2018 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package proportion

import (
	"math"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/queue_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
	cp "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/capacity_policy"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/queue_order"
	rec "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/reclaimable"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/resource_division"
	rs "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/resource_share"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/scheduler_util"
	commonconstants "github.com/kai-scheduler/api/constants"
)

const (
	mebibytes = 1000 * 1000
	// pipelinedZeroClampEpsilon clamps sub-picounit floating-point subtraction
	// dust (e.g. 0.1 + 0.2 - 0.1 - 0.2) back to zero when decrementing Pipelined.
	pipelinedZeroClampEpsilon = 1e-12
	// maxRetainedPipelinedDirtyCap bounds the backing slice capacity retained by
	// pipelinedDirtyUIDs after draining in OnJobSolutionStartFn.
	maxRetainedPipelinedDirtyCap = 64
)

// pipelinedResourceQuantities stores a pipelined task's CPU, Memory, and GPU usage
// by value so tracking many pipelined tasks avoids retaining per-task maps on the heap.
type pipelinedResourceQuantities struct {
	cpu    float64
	memory float64
	gpu    float64
}

func pipelinedQuantitiesFromMap(q rs.ResourceQuantities) pipelinedResourceQuantities {
	return pipelinedResourceQuantities{
		cpu:    q[rs.CpuResource],
		memory: q[rs.MemoryResource],
		gpu:    q[rs.GpuResource],
	}
}

func (p pipelinedResourceQuantities) negated() pipelinedResourceQuantities {
	return pipelinedResourceQuantities{cpu: -p.cpu, memory: -p.memory, gpu: -p.gpu}
}

func (p pipelinedResourceQuantities) sub(other pipelinedResourceQuantities) pipelinedResourceQuantities {
	return pipelinedResourceQuantities{
		cpu:    p.cpu - other.cpu,
		memory: p.memory - other.memory,
		gpu:    p.gpu - other.gpu,
	}
}

func applyPipelinedDelta(share *rs.ResourceShare, delta float64) {
	share.Pipelined += delta
	if delta < 0 && math.Abs(share.Pipelined) < pipelinedZeroClampEpsilon {
		share.Pipelined = 0
	}
}

type proportionPlugin struct {
	totalResource               rs.ResourceQuantities
	queues                      map[common_info.QueueID]*rs.QueueAttributes
	jobSimulationQueues         map[common_info.QueueID]*rs.QueueAttributes
	sessionAllocatedTasks       map[common_info.PodID]struct{}
	pipelinedTaskUsage          map[common_info.PodID]pipelinedResourceQuantities
	jobSimulationPipelinedTasks map[common_info.PodID]struct{}
	pipelinedDirtyUIDs          []common_info.PodID
	// Arguments given for the plugin
	pluginArguments               framework.PluginArguments
	subGroupOrderFn               common_info.LessFn
	taskOrderFunc                 common_info.LessFn
	reclaimablePlugin             *rec.Reclaimable
	allowConsolidatingReclaim     bool
	relcaimerSaturationMultiplier float64
	kValue                        float64
	minNodeGPUMemory              *int64
	queuePriorityInQuotaReclaim   bool
	// lastSemiPreemptibleCore tracks the not-preemptible (core) resource vector last applied to the queues
	// for each semi-preemptible job, so allocate/deallocate events apply only the delta as pods flip
	// between the core and elastic tiers.
	lastSemiPreemptibleCore map[common_info.PodGroupID]rs.ResourceQuantities
}

func New(arguments framework.PluginArguments) framework.Plugin {
	multiplier, err := arguments.GetFloat64("relcaimerSaturationMultiplier", 1.0)
	if err != nil {
		log.InfraLogger.Warningf("Failed to parse relcaimerSaturationMultiplier: %v. Using default value of 1.0", err)
	}
	if multiplier < 1.0 {
		log.InfraLogger.Warningf("relcaimerSaturationMultiplier must be >= 1.0, got %v. Using default value of 1.0", multiplier)
		multiplier = 1.0
	}

	kValue, err := arguments.GetFloat64("kValue", 1.0)
	if err != nil {
		log.InfraLogger.Warningf("Failed to parse kValue: %v. Using default value of 1.0", err)
	}
	if kValue <= 0.0 {
		log.InfraLogger.Warningf("kValue must be > 0.0, got %v. Setting as 0", kValue)
		kValue = 0.0
	}

	queuePriorityInQuotaReclaim, err := arguments.GetBool("queuePriorityInQuotaReclaim", false)
	if err != nil {
		log.InfraLogger.Warningf("Failed to parse queuePriorityInQuotaReclaim: %v. Using default value of false", err)
	}

	return &proportionPlugin{
		totalResource:                 rs.EmptyResourceQuantities(),
		queues:                        map[common_info.QueueID]*rs.QueueAttributes{},
		pluginArguments:               arguments,
		relcaimerSaturationMultiplier: multiplier,
		kValue:                        kValue,
		queuePriorityInQuotaReclaim:   queuePriorityInQuotaReclaim,
	}
}

func (pp *proportionPlugin) Name() string {
	return "proportion"
}

func (pp *proportionPlugin) OnSessionOpen(ssn *framework.Session) {
	pp.lastSemiPreemptibleCore = map[common_info.PodGroupID]rs.ResourceQuantities{}
	pp.sessionAllocatedTasks = nil
	pp.pipelinedTaskUsage = nil
	pp.jobSimulationPipelinedTasks = nil
	pp.pipelinedDirtyUIDs = nil
	pp.subGroupOrderFn = ssn.SubGroupOrderFn
	pp.taskOrderFunc = ssn.TaskOrderFn
	pp.minNodeGPUMemory = ssn.ClusterInfo.MinNodeGPUMemoryMiB
	pp.calculateResourcesProportion(ssn)
	pp.reclaimablePlugin = rec.New(pp.relcaimerSaturationMultiplier, pp.queuePriorityInQuotaReclaim)
	capacityPolicy := cp.New(pp.queues, ssn.ClusterInfo.MaxNodeGPUMemoryMiB)
	ssn.AddQueueOrderFn(pp.queueOrder)
	ssn.AddCanReclaimResourcesFn(pp.CanReclaimResourcesFn)
	ssn.AddReclaimVictimFilterFn(pp.reclaimVictimFilterFn)
	ssn.AddReclaimScenarioValidatorFn(pp.reclaimableFn)
	ssn.AddOnJobSolutionStartFn(pp.OnJobSolutionStartFn)
	ssn.AddIsNonPreemptibleJobOverQueueQuotaFns(capacityPolicy.IsNonPreemptibleJobOverQuota)
	ssn.AddIsJobOverCapacityFn(capacityPolicy.IsJobOverQueueCapacity)
	ssn.AddIsTaskAllocationOnNodeOverCapacityFn(capacityPolicy.IsTaskAllocationOnNodeOverCapacity)

	// Register event handlers.
	ssn.AddEventHandler(&framework.EventHandler{
		AllocateFunc:   pp.allocateHandlerFn(ssn),
		DeallocateFunc: pp.deallocateHandlerFn(ssn),
	})

	ssn.AddGetQueueAllocatedResourcesFn(pp.getQueueAllocatedResourceFn)
	ssn.AddGetQueueDeservedResourcesFn(pp.getQueueDeservedResourcesFn)
	ssn.AddGetQueueFairShareFn(pp.getQueueFairShareFn)
	pp.allowConsolidatingReclaim = ssn.AllowConsolidatingReclaim()
}

func (pp *proportionPlugin) OnSessionClose(*framework.Session) {
	pp.totalResource = nil
	pp.queues = nil
	pp.jobSimulationQueues = nil
	pp.sessionAllocatedTasks = nil
	pp.pipelinedTaskUsage = nil
	pp.jobSimulationPipelinedTasks = nil
	pp.pipelinedDirtyUIDs = nil
}

func (pp *proportionPlugin) OnJobSolutionStartFn() {
	pp.jobSimulationQueues = map[common_info.QueueID]*rs.QueueAttributes{}
	for queueId, queue := range pp.queues {
		pp.jobSimulationQueues[queueId] = queue.Clone()
	}
	if len(pp.pipelinedTaskUsage) == 0 {
		pp.jobSimulationPipelinedTasks = nil
		pp.resetPipelinedDirtyUIDs()
		return
	}
	if pp.jobSimulationPipelinedTasks == nil {
		pp.jobSimulationPipelinedTasks = make(map[common_info.PodID]struct{}, len(pp.pipelinedTaskUsage))
		for uid := range pp.pipelinedTaskUsage {
			pp.jobSimulationPipelinedTasks[uid] = struct{}{}
		}
		pp.resetPipelinedDirtyUIDs()
		return
	}
	for _, uid := range pp.pipelinedDirtyUIDs {
		if _, exists := pp.pipelinedTaskUsage[uid]; exists {
			pp.jobSimulationPipelinedTasks[uid] = struct{}{}
		} else {
			delete(pp.jobSimulationPipelinedTasks, uid)
		}
	}
	pp.resetPipelinedDirtyUIDs()
}

func (pp *proportionPlugin) resetPipelinedDirtyUIDs() {
	if cap(pp.pipelinedDirtyUIDs) > max(maxRetainedPipelinedDirtyCap, 4*len(pp.pipelinedTaskUsage)) {
		pp.pipelinedDirtyUIDs = nil
		return
	}
	pp.pipelinedDirtyUIDs = pp.pipelinedDirtyUIDs[:0]
}

func (pp *proportionPlugin) trackPipelinedTask(uid common_info.PodID, resources pipelinedResourceQuantities) {
	if pp.pipelinedTaskUsage == nil {
		pp.pipelinedTaskUsage = map[common_info.PodID]pipelinedResourceQuantities{}
	}
	pp.pipelinedTaskUsage[uid] = resources
	if pp.jobSimulationPipelinedTasks != nil {
		pp.pipelinedDirtyUIDs = append(pp.pipelinedDirtyUIDs, uid)
	}
}

func (pp *proportionPlugin) untrackPipelinedTask(uid common_info.PodID) (pipelinedResourceQuantities, bool) {
	prev, tracked := pp.pipelinedTaskUsage[uid]
	if !tracked {
		return pipelinedResourceQuantities{}, false
	}
	delete(pp.pipelinedTaskUsage, uid)
	if pp.jobSimulationPipelinedTasks != nil {
		pp.pipelinedDirtyUIDs = append(pp.pipelinedDirtyUIDs, uid)
	}
	return prev, true
}

func (pp *proportionPlugin) CanReclaimResourcesFn(reclaimer *podgroup_info.PodGroupInfo) bool {
	reclaimerInfo := pp.buildReclaimerInfo(reclaimer, pp.minNodeGPUMemory, podgroup_info.PartialTaskAllocation)
	return pp.reclaimablePlugin.CanReclaimResources(pp.queues, &reclaimerInfo)
}

func (pp *proportionPlugin) reclaimVictimFilterFn(
	reclaimer *podgroup_info.PodGroupInfo, victim *podgroup_info.PodGroupInfo,
) bool {
	reclaimerInfo := pp.buildReclaimerInfo(reclaimer, pp.minNodeGPUMemory, podgroup_info.PartialTaskAllocation)
	return pp.reclaimablePlugin.FilterVictim(pp.queues, &reclaimerInfo, victim.Queue)
}

func (pp *proportionPlugin) reclaimableFn(
	scenario api.ScenarioInfo,
) bool {
	reclaimerInfo := pp.buildReclaimerInfo(
		scenario.GetPreemptor(), pp.minNodeGPUMemory, podgroup_info.PartialTaskAllocation,
	)
	totalVictimsResources := make(map[common_info.QueueID][]rec.VictimResources)
	victims := scenario.GetVictims()
	for _, victim := range victims {
		totalJobResources := pp.getVictimResources(victim)
		if len(totalJobResources) == 0 {
			continue
		}

		totalVictimsResources[victim.Job.Queue] = append(
			totalVictimsResources[victim.Job.Queue],
			totalJobResources...,
		)
	}

	return pp.reclaimablePlugin.Reclaimable(pp.jobSimulationQueues, &reclaimerInfo, totalVictimsResources)
}

func (pp *proportionPlugin) getVictimResources(victim *api.VictimInfo) []rec.VictimResources {
	var victimResources []rec.VictimResources

	// Semi-preemptible jobs split by the tree's minimal satisfying set so whole elastic subgroups are
	// reclaimable; all other jobs use the per-PodSet minAvailable split, unchanged.
	var elasticTasks, coreTasks []*pod_info.PodInfo
	if victim.Job.IsSemiPreemptibleJob() {
		elasticTasks, coreTasks = pp.splitVictimTasksByCoreSet(victim.Tasks, victim.Job)
	} else {
		elasticTasks, coreTasks = splitVictimTasksByPodSet(victim.Tasks, victim.Job.GetAllPodSets())
	}

	// Process elastic tasks individually
	for _, task := range elasticTasks {
		resources, ok := getResources(pp.allowConsolidatingReclaim, pp.jobSimulationPipelinedTasks, task)
		if !ok {
			continue
		}
		victimResources = append(victimResources, resources)
	}

	// Process core tasks as a group
	if resources, ok := getResources(pp.allowConsolidatingReclaim, pp.jobSimulationPipelinedTasks, coreTasks...); ok {
		victimResources = append(victimResources, resources)
	}

	return victimResources
}

// splitVictimTasksByCoreSet classifies victim tasks by membership in the job's core (minimal satisfying) set.
func (pp *proportionPlugin) splitVictimTasksByCoreSet(
	tasks []*pod_info.PodInfo, job *podgroup_info.PodGroupInfo,
) ([]*pod_info.PodInfo, []*pod_info.PodInfo) {
	coreSet := podgroup_info.GetCoreTasks(job, pp.taskOrderFunc)
	coreTasks := []*pod_info.PodInfo{}
	elasticTasks := []*pod_info.PodInfo{}
	for _, task := range tasks {
		if _, isCore := coreSet[task.UID]; isCore {
			coreTasks = append(coreTasks, task)
		} else {
			elasticTasks = append(elasticTasks, task)
		}
	}
	return elasticTasks, coreTasks
}

// splitVictimTasksByPodSet safely splits victim tasks into elastic and core tasks
// Returns (elasticTasks, coreTasks)
func splitVictimTasksByPodSet(tasks []*pod_info.PodInfo, subGroups map[string]*subgroup_info.PodSet) ([]*pod_info.PodInfo, []*pod_info.PodInfo) {
	subGroupsToTasks := map[string][]*pod_info.PodInfo{}
	for _, task := range tasks {
		subGroupName := podgroup_info.DefaultSubGroup
		if task.SubGroupName != "" {
			subGroupName = task.SubGroupName
		}
		if _, found := subGroupsToTasks[subGroupName]; !found {
			subGroupsToTasks[subGroupName] = []*pod_info.PodInfo{}
		}
		subGroupsToTasks[subGroupName] = append(subGroupsToTasks[subGroupName], task)
	}

	coreTasks := []*pod_info.PodInfo{}
	elasticTasks := []*pod_info.PodInfo{}
	for subGroupName, subGroupTasks := range subGroupsToTasks {
		subGroup := subGroups[subGroupName]

		// Handle case where minAvailable is greater than or equal to the number of tasks
		if subGroup.GetMinAvailable() >= int32(len(subGroupTasks)) {
			// All tasks are considered core tasks, no elastic tasks
			coreTasks = append(coreTasks, subGroupTasks...)
			continue
		}

		coreTasks = append(coreTasks, subGroupTasks[:subGroup.GetMinAvailable()]...)
		elasticTasks = append(elasticTasks, subGroupTasks[subGroup.GetMinAvailable():]...)
	}

	return elasticTasks, coreTasks
}

func getResources(
	ignoreReallocatedTasks bool,
	pipelinedTasks map[common_info.PodID]struct{},
	pods ...*pod_info.PodInfo,
) (rec.VictimResources, bool) {
	var planned resource_info.ResourceVector
	var nonPipelined resource_info.ResourceVector
	hasIncluded := false
	hasPipelined := false
	hasNonPipelined := false

	for _, task := range pods {
		if ignoreReallocatedTasks && pod_status.IsActiveAllocatedStatus(task.Status) {
			continue
		}
		hasIncluded = true

		isPipelined := false
		if len(pipelinedTasks) > 0 {
			_, isPipelined = pipelinedTasks[task.UID]
		}
		if isPipelined {
			if !hasPipelined && hasNonPipelined && planned != nil {
				nonPipelined = planned.Clone()
			}
			hasPipelined = true
		} else {
			hasNonPipelined = true
			if hasPipelined && task.AcceptedResourceVector != nil {
				if nonPipelined == nil {
					nonPipelined = task.AcceptedResourceVector.Clone()
				} else {
					nonPipelined.Add(task.AcceptedResourceVector)
				}
			}
		}

		if task.AcceptedResourceVector != nil {
			if planned == nil {
				planned = task.AcceptedResourceVector.Clone()
			} else {
				planned.Add(task.AcceptedResourceVector)
			}
		}
	}

	if !hasIncluded {
		return rec.VictimResources{}, false
	}

	if hasNonPipelined && !hasPipelined {
		nonPipelined = planned
	}

	return rec.VictimResources{
		Planned:         planned,
		NonPipelined:    nonPipelined,
		HasNonPipelined: hasNonPipelined,
	}, true
}

// coreResourceQuantities sums the resource vectors of the job's current core (minimal satisfying) tasks.
func (pp *proportionPlugin) coreResourceQuantities(job *podgroup_info.PodGroupInfo) rs.ResourceQuantities {
	total := rs.EmptyResourceQuantities()
	coreTasks := podgroup_info.GetCoreTasks(job, pp.taskOrderFunc)
	for _, task := range coreTasks {
		total.Add(utils.QuantifyVector(task.AcceptedResourceVector, task.VectorMap))
	}
	return total
}

// semiPreemptibleCoreDelta recomputes a semi-preemptible job's current core resource vector, diffs it against
// the last stored value, stores the new value, and returns the delta to apply to AllocatedNotPreemptible.
// This keeps the not-preemptible accounting correct as elastic pods/subgroups fill in and tasks flip
// between the core and elastic tiers.
func (pp *proportionPlugin) semiPreemptibleCoreDelta(job *podgroup_info.PodGroupInfo) rs.ResourceQuantities {
	current := pp.coreResourceQuantities(job)
	delta := current.Clone()
	delta.Sub(pp.lastSemiPreemptibleCore[job.UID])
	pp.lastSemiPreemptibleCore[job.UID] = current
	return delta
}

// addToQueues walks the queue hierarchy from queueId up to the root, adding the allocated delta to each
// queue's Allocated share, the notPreemptible delta to its AllocatedNotPreemptible share, and the optional
// pipelined delta to its Pipelined share.
func (pp *proportionPlugin) addToQueues(
	queueId common_info.QueueID,
	allocated, notPreemptible rs.ResourceQuantities,
	pipelined pipelinedResourceQuantities,
	hasPipelined bool,
) {
	for queue, ok := pp.queues[queueId]; ok; queue, ok = pp.queues[queue.ParentQueue] {
		for _, resource := range rs.AllResources {
			resourceShare := queue.ResourceShare(resource)
			resourceShare.Allocated += allocated[resource]
			resourceShare.AllocatedNotPreemptible += notPreemptible[resource]
		}
		if hasPipelined {
			applyPipelinedDelta(&queue.CPU, pipelined.cpu)
			applyPipelinedDelta(&queue.Memory, pipelined.memory)
			applyPipelinedDelta(&queue.GPU, pipelined.gpu)
		}
	}
}

func (pp *proportionPlugin) calculateResourcesProportion(ssn *framework.Session) {
	log.InfraLogger.V(6).Do(func() {
		log.InfraLogger.Infof("Calculating resource proportion")
	})

	pp.setTotalResources(ssn)

	pp.createQueueAttributes(ssn)
	log.InfraLogger.V(3).Infof("Total allocatable resources are <%s>, number of nodes: <%d>, number of "+
		"queues: <%d>", pp.totalResource, len(ssn.ClusterInfo.Nodes), len(pp.queues))
}

func (pp *proportionPlugin) setTotalResources(ssn *framework.Session) {
	for _, node := range ssn.ClusterInfo.Nodes {
		pp.totalResource.Add(getNodeResources(ssn, node))
	}
}

func getNodeResources(ssn *framework.Session, node *node_info.NodeInfo) rs.ResourceQuantities {
	nodeResource := rs.EmptyResourceQuantities()

	if !scheduler_util.ValidateIsNodeReady(node.Node) {
		log.InfraLogger.V(2).Infof("Node <%v> is not ready, not counting resource for proportion calculations", node.Name)
		return nodeResource
	}

	gpuWorkerLabelKey := conf.GetConfig().GPUWorkerNodeLabelKey
	_, found := node.Node.Labels[gpuWorkerLabelKey]
	shouldIgnoreGPUs := ssn.IsRestrictNodeSchedulingEnabled() && !found
	if shouldIgnoreGPUs {
		alloc := utils.QuantifyVector(node.AllocatableVector, node.VectorMap)
		alloc[rs.GpuResource] = 0
		nodeResource.Add(alloc)
	} else {
		nodeResource.Add(utils.QuantifyVector(node.AllocatableVector, node.VectorMap))
	}

	// Subtract resources of non-related pods
	schedulerName := ssn.GetSchedulerName()
	for _, podInfo := range node.PodInfos {
		if podInfo.Pod.Spec.SchedulerName != schedulerName &&
			pod_status.IsActiveUsedStatus(podInfo.Status) &&
			!pod_info.IsKaiUtilityPod(podInfo.Pod) {
			log.InfraLogger.V(7).Do(func() {
				log.InfraLogger.Infof("Pod %s/%s is scheduled by a different scheduler, marking resources as unallocatable "+
					"on node %s", podInfo.Namespace, podInfo.Name, node.Name)
			})
			nodeResource.Sub(utils.QuantifyVector(podInfo.ResReqVector, podInfo.VectorMap))
		}
	}

	return nodeResource
}

func (pp *proportionPlugin) createQueueAttributes(ssn *framework.Session) {
	pp.createQueueResourceAttrs(ssn)
	pp.updateQueuesCurrentResourceUsage(ssn)
	pp.setFairShare()
}

func (pp *proportionPlugin) buildReclaimerInfo(
	reclaimer *podgroup_info.PodGroupInfo, minNodeGPUMemory *int64, allocationMode podgroup_info.TaskAllocationMode,
) rec.ReclaimerInfo {
	return rec.ReclaimerInfo{
		Name:          reclaimer.Name,
		Namespace:     reclaimer.Namespace,
		Queue:         reclaimer.Queue,
		IsPreemptable: reclaimer.IsPreemptibleJob(),
		RequiredResources: podgroup_info.GetTasksToAllocateInitResourceVector(reclaimer, pp.subGroupOrderFn, pp.taskOrderFunc,
			allocationMode, minNodeGPUMemory),
		VectorMap: reclaimer.VectorMap,
	}
}

func (pp *proportionPlugin) createQueueResourceAttrs(ssn *framework.Session) {
	for _, queue := range ssn.ClusterInfo.Queues {
		queueAttributes := &rs.QueueAttributes{
			UID:               queue.UID,
			Name:              queue.Name,
			DisplayName:       queue.DisplayName,
			ParentQueue:       queue.ParentQueue,
			ChildQueues:       queue.ChildQueues,
			CreationTimestamp: queue.CreationTimestamp,
			QueueResourceShare: rs.QueueResourceShare{
				GPU:    rs.ResourceShare{},
				CPU:    rs.ResourceShare{},
				Memory: rs.ResourceShare{},
			},
			Priority: queue.Priority,
		}
		deserved := queue.Resources.CPU.Quota
		limit := queue.Resources.CPU.Limit
		overQuotaWeight := queue.Resources.CPU.OverQuotaWeight
		queueAttributes.SetQuotaResources(rs.CpuResource, deserved, limit, overQuotaWeight)

		deserved = math.Max(commonconstants.UnlimitedResourceQuantity, queue.Resources.Memory.Quota*mebibytes)
		limit = math.Max(commonconstants.UnlimitedResourceQuantity, queue.Resources.Memory.Limit*mebibytes)
		overQuotaWeight = queue.Resources.Memory.OverQuotaWeight
		queueAttributes.SetQuotaResources(rs.MemoryResource, deserved, limit, overQuotaWeight)

		deserved = queue.Resources.GPU.Quota
		limit = queue.Resources.GPU.Limit
		overQuotaWeight = queue.Resources.GPU.OverQuotaWeight
		queueAttributes.SetQuotaResources(rs.GpuResource, deserved, limit, overQuotaWeight)

		usage, found := ssn.ClusterInfo.QueueResourceUsage.Queues[queue.UID]
		if found {
			queueAttributes.SetResourceUsage(usage)
		}

		pp.queues[queue.UID] = queueAttributes
		log.InfraLogger.V(7).Do(func() {
			log.InfraLogger.Infof("Added queue attributes for queue <%s>", queue.Name)
		})
	}
}

func (pp *proportionPlugin) updateQueuesCurrentResourceUsage(ssn *framework.Session) {
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		log.InfraLogger.V(7).Do(func() {
			log.InfraLogger.Infof("Updateding queue consumed resources based on job <%s/%s>.",
				job.Namespace, job.Name)
		})

		// Semi-preemptible jobs count only their core (minimal satisfying) tasks as not-preemptible.
		// The baseline must come from coreResourceQuantities, the same source semiPreemptibleCoreDelta
		// recomputes from, or the first delta would credit the difference between the two task sets.
		var semiCoreTasks map[common_info.PodID]*pod_info.PodInfo
		if job.IsSemiPreemptibleJob() {
			semiCoreTasks = podgroup_info.GetCoreTasks(job, pp.taskOrderFunc)
			pp.lastSemiPreemptibleCore[job.UID] = pp.coreResourceQuantities(job)
		}

		for status, tasks := range job.PodStatusIndex {
			if pod_status.IsActiveAllocatedStatus(status) {
				isPipelined := status == pod_status.Pipelined
				isSessionAllocated := pod_status.AllocatedStatus(status)
				_, queueExists := pp.queues[job.Queue]
				for _, t := range tasks {
					resources := utils.QuantifyVector(t.AcceptedResourceVector, t.VectorMap)
					isPreemptible := job.IsPreemptibleJob()
					if job.IsSemiPreemptibleJob() {
						_, isCore := semiCoreTasks[t.UID]
						isPreemptible = !isCore
					}
					pp.updateQueuesResourceUsageForAllocatedJob(job.Queue, resources, isPreemptible, isPipelined)
					if queueExists {
						if isPipelined {
							pp.trackPipelinedTask(t.UID, pipelinedQuantitiesFromMap(resources))
						} else if isSessionAllocated {
							if pp.sessionAllocatedTasks == nil {
								pp.sessionAllocatedTasks = make(map[common_info.PodID]struct{}, len(ssn.ClusterInfo.PodGroupInfos))
							}
							pp.sessionAllocatedTasks[t.UID] = struct{}{}
						}
					}
				}
			} else if status == pod_status.Pending {
				for _, t := range tasks {
					resources := utils.QuantifyVector(t.ResReqVector, t.VectorMap)
					if t.IsGpuMemoryRequest() && ssn.ClusterInfo.MinNodeGPUMemoryMiB != nil {
						resources.Add(rs.ResourceQuantities{
							rs.GpuResource: t.GpuRequirement.GpuMemoryAsGpuFraction(*ssn.ClusterInfo.MinNodeGPUMemoryMiB),
						})
					}
					pp.updateQueuesResourceUsageForPendingJob(job.Queue, resources)
				}
			}
		}
	}
}

func (pp *proportionPlugin) updateQueuesResourceUsageForAllocatedJob(queueId common_info.QueueID,
	resourceQuantities rs.ResourceQuantities, preemptibleJob bool, pipelined bool) {

	for queueAttributes, ok := pp.queues[queueId]; ok; queueAttributes, ok = pp.queues[queueAttributes.ParentQueue] {
		for _, resource := range rs.AllResources {
			qResourceShare := queueAttributes.ResourceShare(resource)
			resourceRequestedQuota := resourceQuantities[resource]

			qResourceShare.Allocated += resourceRequestedQuota
			qResourceShare.Request += resourceRequestedQuota
			if !preemptibleJob {
				qResourceShare.AllocatedNotPreemptible += resourceRequestedQuota
			}
			if pipelined {
				qResourceShare.Pipelined += resourceRequestedQuota
			}
		}
	}
}

func (pp *proportionPlugin) updateQueuesResourceUsageForPendingJob(queueId common_info.QueueID,
	resourceQuantities rs.ResourceQuantities) {

	for queueAttributes, ok := pp.queues[queueId]; ok; queueAttributes, ok = pp.queues[queueAttributes.ParentQueue] {
		for _, resource := range rs.AllResources {
			qResourceShare := queueAttributes.ResourceShare(resource)
			resourceRequestedQuota := resourceQuantities[resource]
			qResourceShare.Request += resourceRequestedQuota
		}
	}
}

func (pp *proportionPlugin) setFairShare() {
	topQueues := pp.getTopQueues()
	metrics.ResetQueueUsage()
	metrics.ResetQueueFairShare()
	pp.setFairShareForQueues(pp.totalResource, pp.kValue, topQueues)
}

func (pp *proportionPlugin) setFairShareForQueues(totalResources rs.ResourceQuantities, kValue float64,
	queues map[common_info.QueueID]*rs.QueueAttributes) {

	if len(queues) == 0 {
		return
	}

	resource_division.SetResourcesShare(totalResources, kValue, queues)
	for _, queue := range queues {
		childQueues := pp.getChildQueues(queue)
		resources := queue.GetFairShare()
		pp.setFairShareForQueues(resources, kValue, childQueues)
	}
}

func (pp *proportionPlugin) getTopQueues() map[common_info.QueueID]*rs.QueueAttributes {
	topQueues := map[common_info.QueueID]*rs.QueueAttributes{}
	for _, queue := range pp.queues {
		if len(queue.ParentQueue) == 0 {
			topQueues[queue.UID] = queue
		}
	}
	return topQueues
}

func (pp *proportionPlugin) getChildQueues(parentQueue *rs.QueueAttributes) map[common_info.QueueID]*rs.QueueAttributes {
	childQueues := map[common_info.QueueID]*rs.QueueAttributes{}
	for _, queueId := range parentQueue.ChildQueues {
		childQueues[queueId] = pp.queues[queueId]
	}
	return childQueues
}

func (pp *proportionPlugin) allocateHandlerFn(ssn *framework.Session) func(event *framework.Event) {
	return pp.queueUsageHandlerFn(ssn, "AllocateFunc", false)
}

func (pp *proportionPlugin) deallocateHandlerFn(ssn *framework.Session) func(event *framework.Event) {
	return pp.queueUsageHandlerFn(ssn, "DeallocateFunc", true)
}

// queueUsageHandlerFn applies a task's resources to its queue hierarchy, negated on deallocation.
func (pp *proportionPlugin) queueUsageHandlerFn(
	ssn *framework.Session, action string, negate bool,
) func(event *framework.Event) {
	return func(event *framework.Event) {
		job, found := ssn.ClusterInfo.PodGroupInfos[event.Task.Job]
		if !found {
			log.InfraLogger.V(7).Infof("Proportion %s: no job <%v> in session, skipping", action, event.Task.Job)
			return
		}

		leafQueue, found := pp.queues[job.Queue]
		if !found {
			// The queue is absent once the plugin's session state has been torn down, and for jobs
			// whose queue was dropped from the snapshot as an orphan.
			log.InfraLogger.V(7).Infof("Proportion %s: no queue <%v> for job <%v/%v>, skipping",
				action, job.Queue, job.Namespace, job.Name)
			return
		}

		taskResources := utils.QuantifyVector(event.Task.AcceptedResourceVector, event.Task.VectorMap)

		delta := taskResources
		if negate {
			delta = rs.EmptyResourceQuantities()
			delta.Sub(taskResources)
		}

		var notPreemptibleDelta rs.ResourceQuantities
		switch {
		case job.IsSemiPreemptibleJob():
			// The task's allocated state is already updated on the job before this event fires, so the
			// recomputed core reflects the new state; apply only the not-preemptible delta.
			notPreemptibleDelta = pp.semiPreemptibleCoreDelta(job)
		case job.IsPreemptibleJob():
			notPreemptibleDelta = rs.EmptyResourceQuantities()
		default:
			notPreemptibleDelta = delta
		}

		var pipelinedDelta pipelinedResourceQuantities
		hasPipelinedDelta := false
		if negate {
			if prevPipelined, tracked := pp.untrackPipelinedTask(event.Task.UID); tracked {
				pipelinedDelta = prevPipelined.negated()
				hasPipelinedDelta = true
			}
		} else if event.Task.Status == pod_status.Pipelined {
			// A task already allocated at session open (e.g. a running pod relocated by
			// consolidation via Evict+Pipeline) represents existing allocated work, not a
			// tentative new pending placement.
			if _, wasSessionAllocated := pp.sessionAllocatedTasks[event.Task.UID]; !wasSessionAllocated {
				currentPipelined := pipelinedQuantitiesFromMap(taskResources)
				if prevPipelined, tracked := pp.pipelinedTaskUsage[event.Task.UID]; tracked {
					pipelinedDelta = currentPipelined.sub(prevPipelined)
				} else {
					pipelinedDelta = currentPipelined
				}
				hasPipelinedDelta = true
				pp.trackPipelinedTask(event.Task.UID, currentPipelined)
			}
		} else if len(pp.pipelinedTaskUsage) > 0 {
			if prevPipelined, tracked := pp.untrackPipelinedTask(event.Task.UID); tracked {
				pipelinedDelta = prevPipelined.negated()
				hasPipelinedDelta = true
			}
		}

		pp.addToQueues(job.Queue, delta, notPreemptibleDelta, pipelinedDelta, hasPipelinedDelta)

		log.InfraLogger.V(7).Do(func() {
			log.InfraLogger.Infof("Proportion %s: job <%v/%v>, task resources <%s>, "+
				"queue: <%v>, queue allocated resources: <%v>",
				action, job.Namespace, job.Name, taskResources, leafQueue.Name, leafQueue.GetAllocatedShare())
		})
	}
}

func (pp *proportionPlugin) queueOrder(lQ, rQ *queue_info.QueueInfo, lJob, rJob *podgroup_info.PodGroupInfo, lVictims, rVictims []*podgroup_info.PodGroupInfo, minNodeGPUMemory *int64) int {
	lQueueAttributes, found := pp.queues[lQ.UID]
	if !found {
		log.InfraLogger.Errorf("Failed to find queue: <%v>", lQ.Name)
		return 1
	}

	rQueueAttributes, found := pp.queues[rQ.UID]
	if !found {
		log.InfraLogger.Errorf("Failed to find queue: <%v>", rQ.Name)
		return -1
	}

	return queue_order.GetQueueOrderResult(lQueueAttributes, rQueueAttributes, lJob, rJob, lVictims, rVictims,
		pp.subGroupOrderFn, pp.taskOrderFunc, pp.totalResource, minNodeGPUMemory, pp.queuePriorityInQuotaReclaim)
}

func (pp *proportionPlugin) getQueueDeservedResourcesFn(queue *queue_info.QueueInfo) *resource_info.ResourceRequirements {
	if queue == nil {
		return nil
	}
	queueAttributes, found := pp.queues[queue.UID]
	if !found {
		log.InfraLogger.Errorf("Failed to find queue attributes for queue: <%v>", queue.Name)
		return nil
	}
	return utils.ResourceRequirementsFromQuantities(queueAttributes.GetDeservedShare())
}

func (pp *proportionPlugin) getQueueFairShareFn(queue *queue_info.QueueInfo) *resource_info.ResourceRequirements {
	if queue == nil {
		return nil
	}
	queueAttributes, found := pp.queues[queue.UID]
	if !found {
		log.InfraLogger.Errorf("Failed to find queue attributes for queue: <%v>", queue.Name)
		return nil
	}
	return utils.ResourceRequirementsFromQuantities(queueAttributes.GetFairShare())
}

func (pp *proportionPlugin) getQueueAllocatedResourceFn(queue *queue_info.QueueInfo) *resource_info.ResourceRequirements {
	if queue == nil {
		return nil
	}
	queueAttributes, found := pp.queues[queue.UID]
	if !found {
		log.InfraLogger.Errorf("Failed to find queue attributes for queue: <%v>", queue.Name)
		return nil
	}
	return utils.ResourceRequirementsFromQuantities(queueAttributes.GetAllocatedShare())
}
