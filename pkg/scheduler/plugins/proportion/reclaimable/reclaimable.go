// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaimable

import (
	"maps"
	"math"
	"slices"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/reclaimable/strategies"
	rs "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/resource_share"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/utils"
	commonconstants "github.com/kai-scheduler/api/constants"
)

// queuePathStackSize is how many queues a hierarchy path holds before it
// moves to the heap. Queue trees are usually two or three levels deep.
const queuePathStackSize = 8

type Reclaimable struct {
	saturationMultiplier        float64
	queuePriorityInQuotaReclaim bool
	steadyFairShareReclaim      bool
}

// VictimResources is one indivisible batch, split by allocation before simulation.
type VictimResources struct {
	NonPipelined resource_info.ResourceVector
	Pipelined    resource_info.ResourceVector
}

func New(multiplier float64, queuePriorityInQuotaReclaim bool) *Reclaimable {
	return &Reclaimable{
		saturationMultiplier:        multiplier,
		queuePriorityInQuotaReclaim: queuePriorityInQuotaReclaim,
	}
}

// WithSteadyFairShareReclaim adds the steady fair-share reclaim path: a queue below its steady fair
// share may reclaim from queues above theirs, never taking them below it
// (docs/developer/designs/steady-fair-share-reclaim.md).
func (r *Reclaimable) WithSteadyFairShareReclaim(enabled bool) *Reclaimable {
	r.steadyFairShareReclaim = enabled
	return r
}

func (r *Reclaimable) CanReclaimResources(
	queues map[common_info.QueueID]*rs.QueueAttributes,
	reclaimer *ReclaimerInfo,
) bool {
	reclaimerQueue := queues[reclaimer.Queue]
	requestedResources := utils.QuantifyVector(reclaimer.RequiredResources, reclaimer.VectorMap)

	if !reclaimerFitsFairShare(reclaimerQueue, requestedResources) &&
		!r.reclaimerBelowSteadyFairShare(reclaimerQueue, reclaimer) {
		return false
	}

	if reclaimer.IsPreemptable {
		return true
	}

	allocatedNonPreemptible := reclaimerQueue.GetAllocatedNonPreemptible()
	allocatedNonPreemptible.Add(requestedResources)
	if !allocatedNonPreemptible.LessEqual(reclaimerQueue.GetDeservedShare()) {
		return false
	}

	return true
}

func reclaimerFitsFairShare(reclaimerQueue *rs.QueueAttributes, requestedResources rs.ResourceQuantities) bool {
	if reclaimerQueue == nil {
		return false
	}
	allocatedResources := reclaimerQueue.GetAllocatedShare()
	allocatedResources.Add(requestedResources)
	return allocatedResources.LessEqual(reclaimerQueue.GetFairShare())
}

// reclaimerBelowSteadyFairShare is the steady fair-share path's condition on the reclaimer, which then
// may reclaim even if its job takes its queue above its fair share.
func (r *Reclaimable) reclaimerBelowSteadyFairShare(reclaimerQueue *rs.QueueAttributes, reclaimer *ReclaimerInfo) bool {
	return r.steadyFairShareReclaim && reclaimerQueue != nil &&
		strategies.ReclaimerBelowSteadyFairShare(reclaimer.RequiredResources, reclaimer.VectorMap, reclaimerQueue)
}

func (r *Reclaimable) Reclaimable(
	queues map[common_info.QueueID]*rs.QueueAttributes,
	reclaimer *ReclaimerInfo,
	reclaimeeResourcesByQueue map[common_info.QueueID][]VictimResources,
) bool {
	reclaimerQueue := queues[reclaimer.Queue]
	// With steady fair-share reclaim, a reclaimer may pass CanReclaimResources by its steady fair share
	// alone; the existing strategies then do not apply to it, as they would not have before.
	if !r.steadyFairShareReclaim || reclaimerFitsFairShare(reclaimerQueue,
		utils.QuantifyVector(reclaimer.RequiredResources, reclaimer.VectorMap)) {
		reclaimable, reclaimedQueuesRemainingResources, involvedResources :=
			r.reclaimResourcesFromReclaimees(queues, reclaimer, reclaimeeResourcesByQueue)
		if reclaimable && r.reclaimingQueuesRemainWithinBoundaries(queues, reclaimer,
			reclaimedQueuesRemainingResources, involvedResources,
			requestedResourceNames(reclaimer), (*rs.QueueAttributes).GetFairShare) {
			return true
		}
	}
	return r.reclaimerBelowSteadyFairShare(reclaimerQueue, reclaimer) &&
		r.reclaimableBySteadyFairShare(queues, reclaimer, reclaimeeResourcesByQueue)
}

// reclaimableBySteadyFairShare is the steady fair-share path: compared with the reclaimer at the
// children of their lowest common ancestor, the reclaimer is below its steady fair share and every
// queue the victims come from is above its own and stays at or above it, and the reclaimer, even
// above its steady fair share, stays less saturated than them.
func (r *Reclaimable) reclaimableBySteadyFairShare(
	queues map[common_info.QueueID]*rs.QueueAttributes,
	reclaimer *ReclaimerInfo,
	reclaimeeResourcesByQueue map[common_info.QueueID][]VictimResources,
) bool {
	involvedResources := map[rs.ResourceName]any{rs.GpuResource: nil}
	involvedResourcesByQueue := map[common_info.QueueID]map[rs.ResourceName]any{}
	remaining := map[common_info.QueueID]queueUsage{}
	reclaimees := map[common_info.QueueID]*rs.QueueAttributes{}
	takesRunningPods := map[common_info.QueueID]bool{}
	for reclaimeeQueueID, batches := range reclaimeeResourcesByQueue {
		reclaimerQueue, reclaimeeQueue := r.getLeveledQueues(queues, reclaimer.Queue, reclaimeeQueueID)
		if reclaimerQueue == nil || reclaimeeQueue == nil ||
			!strategies.ReclaimerBelowSteadyFairShare(reclaimer.RequiredResources, reclaimer.VectorMap, reclaimerQueue) {
			return false
		}
		reclaimees[reclaimeeQueue.UID] = reclaimeeQueue
		remainingQueueUsage(remaining, reclaimeeQueue)
		for _, batch := range batches {
			subtractReclaimedResources(queues, remaining, reclaimeeQueueID, batch, reclaimer.VectorMap)
			takesRunningPods[reclaimeeQueue.UID] = takesRunningPods[reclaimeeQueue.UID] || batch.NonPipelined != nil
		}
		for queue, ok := queues[reclaimeeQueueID]; ok; queue, ok = queues[queue.ParentQueue] {
			involvedResourcesByQueue[queue.UID] = maps.Clone(involvedResources)
		}
	}
	for _, reclaimeeQueue := range reclaimees {
		kept := eligibleUsage(remaining[reclaimeeQueue.UID], takesRunningPods[reclaimeeQueue.UID])
		if !strategies.ReclaimeeKeepsSteadyFairShare(reclaimeeQueue, kept) {
			log.InfraLogger.V(6).Do(func() {
				log.InfraLogger.Infof("Steady fair-share reclaim for <%s/%s> would leave queue <%s> with <%s>, "+
					"below its steady fair share <%s>", reclaimer.Namespace, reclaimer.Name, reclaimeeQueue.Name,
					kept, reclaimeeQueue.GetSteadyFairShare())
			})
			return false
		}
	}
	return r.reclaimingQueuesRemainWithinBoundaries(queues, reclaimer, remaining, involvedResourcesByQueue,
		involvedResources, (*rs.QueueAttributes).GetSteadyFairShare)
}

// requestedResourceNames names the resources the reclaimer requests.
func requestedResourceNames(reclaimer *ReclaimerInfo) map[rs.ResourceName]any {
	names := map[rs.ResourceName]any{}
	addInvolvedResources(names, reclaimer.RequiredResources)
	return names
}

type queueUsage struct {
	allocated rs.ResourceQuantities
	pipelined rs.ResourceQuantities
}

func remainingQueueUsage(remaining map[common_info.QueueID]queueUsage, queue *rs.QueueAttributes) queueUsage {
	if usage, found := remaining[queue.UID]; found {
		return usage
	}
	usage := queueUsage{allocated: queue.GetAllocatedShare(), pipelined: queue.GetPipelinedShare()}
	remaining[queue.UID] = usage
	return usage
}

func (r *Reclaimable) reclaimResourcesFromReclaimees(
	queues map[common_info.QueueID]*rs.QueueAttributes,
	reclaimer *ReclaimerInfo,
	reclaimeesResourcesByQueue map[common_info.QueueID][]VictimResources,
) (
	bool, map[common_info.QueueID]queueUsage, map[common_info.QueueID]map[rs.ResourceName]any,
) {
	involvedResourcesByQueue := map[common_info.QueueID]map[rs.ResourceName]any{}
	remaining := map[common_info.QueueID]queueUsage{}
	for reclaimeeQueueID, batches := range reclaimeesResourcesByQueue {
		reclaimerQueue, reclaimeeQueue := r.getLeveledQueues(queues, reclaimer.Queue, reclaimeeQueueID)
		usage := remainingQueueUsage(remaining, reclaimeeQueue)
		involvedResources := map[rs.ResourceName]any{}

		for _, batch := range batches {
			if !r.canReclaimBatch(reclaimer, reclaimerQueue, reclaimeeQueue, usage, batch) {
				return false, nil, nil
			}

			subtractReclaimedResources(queues, remaining, reclaimeeQueueID, batch, reclaimer.VectorMap)
			addInvolvedResources(involvedResources, batch.NonPipelined, batch.Pipelined)
		}

		involvedResourcesByQueue[reclaimeeQueueID] = involvedResources
		if len(batches) == 0 {
			continue
		}
		// The final saturation check only needs the union of resource names.
		parentID := queues[reclaimeeQueueID].ParentQueue
		for queue, ok := queues[parentID]; ok; queue, ok = queues[queue.ParentQueue] {
			if involved, found := involvedResourcesByQueue[queue.UID]; found {
				maps.Copy(involved, involvedResources)
			} else {
				involvedResourcesByQueue[queue.UID] = maps.Clone(involvedResources)
			}
		}
	}

	return true, remaining, involvedResourcesByQueue
}

func (r *Reclaimable) canReclaimBatch(
	reclaimer *ReclaimerInfo,
	reclaimerQueue, reclaimeeQueue *rs.QueueAttributes,
	usage queueUsage,
	batch VictimResources,
) bool {
	eligible := eligibleUsage(usage, batch.NonPipelined != nil)
	if strategies.FitsReclaimStrategy(reclaimer.RequiredResources, reclaimer.VectorMap, reclaimerQueue, reclaimeeQueue,
		eligible, r.queuePriorityInQuotaReclaim) {
		return true
	}

	log.InfraLogger.V(7).Do(func() {
		log.InfraLogger.Infof("Queue <%s> cannot be reclaimed: eligible usage <%s>, total usage <%s>, deserved <%s>, fair share <%s>",
			reclaimeeQueue.Name, eligible, usage.allocated, reclaimeeQueue.GetDeservedShare(), reclaimeeQueue.GetFairShare())
	})
	return false
}

// eligibleUsage leaves a queue's pipelined resources out of its usage when running pods are taken from it.
func eligibleUsage(usage queueUsage, takesRunningPods bool) rs.ResourceQuantities {
	if !takesRunningPods || usage.pipelined == nil {
		return usage.allocated
	}
	eligible := usage.allocated.Clone()
	eligible.Sub(usage.pipelined)
	return eligible
}

func subtractReclaimedResources(
	queues map[common_info.QueueID]*rs.QueueAttributes,
	remaining map[common_info.QueueID]queueUsage,
	reclaimeeQueueID common_info.QueueID,
	batch VictimResources,
	vectorMap *resource_info.ResourceVectorMap,
) {
	nonPipelined := utils.QuantifyVector(batch.NonPipelined, vectorMap)
	var pipelined rs.ResourceQuantities
	if batch.Pipelined != nil {
		pipelined = utils.QuantifyVector(batch.Pipelined, vectorMap)
	}
	for queue, ok := queues[reclaimeeQueueID]; ok; queue, ok = queues[queue.ParentQueue] {
		balance := remainingQueueUsage(remaining, queue)
		balance.allocated.Sub(nonPipelined)
		if pipelined != nil {
			balance.allocated.Sub(pipelined)
			if balance.pipelined != nil {
				balance.pipelined.Sub(pipelined)
			}
		}
	}
}

func (r *Reclaimable) reclaimingQueuesRemainWithinBoundaries(
	queues map[common_info.QueueID]*rs.QueueAttributes,
	reclaimer *ReclaimerInfo,
	remainingResourcesMap map[common_info.QueueID]queueUsage,
	involvedResourcesByQueue map[common_info.QueueID]map[rs.ResourceName]any,
	reclaimerInvolvedResources map[rs.ResourceName]any,
	fairShare func(*rs.QueueAttributes) rs.ResourceQuantities,
) bool {

	requestedQuota := utils.QuantifyVector(reclaimer.RequiredResources, reclaimer.VectorMap)

	for reclaimingQueue, found := queues[reclaimer.Queue]; found; reclaimingQueue, found = queues[reclaimingQueue.ParentQueue] {
		remainingResources := remainingResourcesMap[reclaimingQueue.UID].allocated
		if remainingResources == nil {
			remainingResources = reclaimingQueue.GetAllocatedShare()
		}
		remainingResources.Add(requestedQuota)

		for siblingID := range remainingResourcesMap {
			sibling := queues[siblingID]
			if sibling.ParentQueue != reclaimingQueue.ParentQueue || sibling.UID == reclaimingQueue.UID {
				continue
			}

			siblingQueueRemainingResources := remainingResourcesMap[siblingID].allocated

			involvedResources := maps.Clone(involvedResourcesByQueue[siblingID])
			maps.Copy(involvedResources, reclaimerInvolvedResources)
			if !r.isFairShareSaturationLowerPerResource(
				involvedResources,
				remainingResources, fairShare(reclaimingQueue),
				siblingQueueRemainingResources, fairShare(sibling),
			) {
				log.InfraLogger.V(5).Do(func() {
					log.InfraLogger.Infof("Failed to reclaim resources for job: <%s/%s>. "+
						"Saturation ratios would not stay lower than sibling queue <%s>",
						reclaimer.Namespace, reclaimer.Name, sibling.Name)
				})
				return false
			}
		}

		if reclaimer.IsPreemptable {
			continue
		}

		allocatedNonPreemptible := reclaimingQueue.GetAllocatedNonPreemptible()
		allocatedNonPreemptible.Add(requestedQuota)
		if !allocatedNonPreemptible.LessEqual(reclaimingQueue.GetDeservedShare()) {
			log.InfraLogger.V(5).Do(func() {
				log.InfraLogger.Infof("Failed to reclaim resources for: <%s/%s> in queue <%s>. "+
					"Queue will have nonpreemtible jobs over quota and reclaimer job is an interactive job. "+
					"Queue quota: %s, queue allocated nonpreemtible resources with task: %s",
					reclaimer.Namespace, reclaimer.Name, reclaimingQueue.Name, reclaimingQueue.GetDeservedShare(),
					allocatedNonPreemptible)
			})
			return false
		}
	}

	return true
}

// isFairShareSaturationLowerPerResource returns true if for every resource the
// saturation ratio (allocated / fairShare) of the reclaiming queue is strictly
// lower than the utilisation ratio of the sibling queue after being multiplied by the saturationMultiplier.
// A comparison for a given resource is skipped when both queues have unlimited
// fair share configured for that resource.
func (r *Reclaimable) isFairShareSaturationLowerPerResource(
	involvedResources map[rs.ResourceName]any,
	reclaimerAllocated rs.ResourceQuantities, reclaimerFair rs.ResourceQuantities,
	siblingAlloc rs.ResourceQuantities, siblingFair rs.ResourceQuantities,
) bool {
	for resource := range involvedResources {
		reclaimerFairShare := reclaimerFair[resource]
		siblingFairShare := siblingFair[resource]

		if reclaimerFairShare == commonconstants.UnlimitedResourceQuantity && siblingFairShare == commonconstants.UnlimitedResourceQuantity {
			continue
		}

		ratioReclaimer := fairShareSaturationRatio(reclaimerAllocated[resource], reclaimerFairShare)
		ratioSibling := fairShareSaturationRatio(siblingAlloc[resource], siblingFairShare)

		if (ratioReclaimer > 1) && (siblingFairShare > 0) && ((ratioReclaimer * r.saturationMultiplier) >= ratioSibling) {
			return false
		}
	}
	return true
}

// fairShareSaturationRatio computes allocated/fairShare ratio while handling
// edge cases.
func fairShareSaturationRatio(allocated float64, fairShare float64) float64 {
	if fairShare == 0 {
		if allocated > 0 {
			return math.Inf(1)
		}
		return 0
	}
	if fairShare == commonconstants.UnlimitedResourceQuantity {
		return 0
	}
	return allocated / fairShare
}

func (r *Reclaimable) getLeveledQueues(
	queues map[common_info.QueueID]*rs.QueueAttributes,
	reclaimerQueueID common_info.QueueID,
	reclaimeeQueueID common_info.QueueID,
) (*rs.QueueAttributes, *rs.QueueAttributes) {
	var reclaimersBuf, reclaimeesBuf [queuePathStackSize]*rs.QueueAttributes
	reclaimers := appendHierarchyPath(reclaimersBuf[:0], queues, reclaimerQueueID)
	reclaimees := appendHierarchyPath(reclaimeesBuf[:0], queues, reclaimeeQueueID)

	minLength := int(math.Min(float64(len(reclaimers)), float64(len(reclaimees))))
	var reclaimerQueue, reclaimeeQueue *rs.QueueAttributes
	for i := 0; i < minLength; i++ {
		reclaimerQueue = reclaimers[i]
		reclaimeeQueue = reclaimees[i]
		if reclaimerQueue.UID != reclaimeeQueue.UID {
			break
		}
	}
	return reclaimerQueue, reclaimeeQueue
}

// appendHierarchyPath appends the path from the root queue down to queueId.
func appendHierarchyPath(path []*rs.QueueAttributes,
	queues map[common_info.QueueID]*rs.QueueAttributes, queueId common_info.QueueID) []*rs.QueueAttributes {
	queue, found := queues[queueId]
	for found {
		path = append(path, queue)
		queue, found = queues[queue.ParentQueue]
	}
	slices.Reverse(path)
	return path
}

func addInvolvedResources(involvedResources map[rs.ResourceName]any, resources ...resource_info.ResourceVector) {
	for _, vec := range resources {
		if vec == nil {
			continue
		}

		if vec.Get(resource_info.CPUIndex) > 0 {
			involvedResources[rs.CpuResource] = struct{}{}
		}

		if vec.Get(resource_info.MemoryIndex) > 0 {
			involvedResources[rs.MemoryResource] = struct{}{}
		}

		if vec.Get(resource_info.GPUIndex) > 0 {
			involvedResources[rs.GpuResource] = struct{}{}
		}
	}

}
