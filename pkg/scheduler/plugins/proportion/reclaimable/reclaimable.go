// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaimable

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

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

// reclaimeeQueueStackSize is the stack buffer size for sorting victim queue IDs in the common case.
const reclaimeeQueueStackSize = 8

// VictimResources represents one indivisible victim batch to be reclaimed from a queue.
// Planned is the total resource vector of all evicted tasks in the batch.
// NonPipelined is the subset of Planned belonging to non-pipelined tasks.
// HasNonPipelined is true whenever at least one evicted task in the batch was not pipelined.
type VictimResources struct {
	Planned         resource_info.ResourceVector
	NonPipelined    resource_info.ResourceVector
	HasNonPipelined bool
}

type Reclaimable struct {
	saturationMultiplier        float64
	queuePriorityInQuotaReclaim bool
}

func New(multiplier float64, queuePriorityInQuotaReclaim bool) *Reclaimable {
	return &Reclaimable{
		saturationMultiplier:        multiplier,
		queuePriorityInQuotaReclaim: queuePriorityInQuotaReclaim,
	}
}

func (r *Reclaimable) CanReclaimResources(
	queues map[common_info.QueueID]*rs.QueueAttributes,
	reclaimer *ReclaimerInfo,
) bool {
	reclaimerQueue := queues[reclaimer.Queue]
	requestedResources := utils.QuantifyVector(reclaimer.RequiredResources, reclaimer.VectorMap)

	allocatedResources := reclaimerQueue.GetAllocatedShare()
	allocatedResources.Add(requestedResources)
	if !allocatedResources.LessEqual(reclaimerQueue.GetFairShare()) {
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

func (r *Reclaimable) Reclaimable(
	queues map[common_info.QueueID]*rs.QueueAttributes,
	reclaimer *ReclaimerInfo,
	reclaimeeResourcesByQueue map[common_info.QueueID][]VictimResources,
) bool {
	reclaimable, reclaimedQueuesRemainingResources, involvedResources :=
		r.reclaimResourcesFromReclaimees(queues, reclaimer, reclaimeeResourcesByQueue)
	if !reclaimable {
		return false
	}
	return r.reclaimingQueuesRemainWithinBoundaries(queues, reclaimer, reclaimedQueuesRemainingResources, involvedResources)
}

func (r *Reclaimable) reclaimResourcesFromReclaimees(
	queues map[common_info.QueueID]*rs.QueueAttributes,
	reclaimer *ReclaimerInfo,
	reclaimeesResourcesByQueue map[common_info.QueueID][]VictimResources,
) (
	bool, map[common_info.QueueID]rs.ResourceQuantities, map[common_info.QueueID]map[rs.ResourceName]any,
) {
	involvedResourcesByQueue := make(map[common_info.QueueID]map[rs.ResourceName]any, len(reclaimeesResourcesByQueue))
	remainingResourcesMap := make(map[common_info.QueueID]rs.ResourceQuantities, len(reclaimeesResourcesByQueue))
	var remainingNonPipelinedMap map[common_info.QueueID]rs.ResourceQuantities

	var queueIDsBuf [reclaimeeQueueStackSize]common_info.QueueID
	queueIDs := queueIDsBuf[:0]
	for queueID, batches := range reclaimeesResourcesByQueue {
		if len(batches) == 0 {
			continue
		}
		queueIDs = append(queueIDs, queueID)
		involvedResourcesByQueue[queueID] = getInvolvedResourcesNamesFromVictims(batches)
	}
	if len(queueIDs) > 1 {
		slices.Sort(queueIDs)
	}
	trackNonPipelined := needsNonPipelinedTracking(queues, queueIDs, reclaimeesResourcesByQueue)

	for _, reclaimeeQueueID := range queueIDs {
		batches := reclaimeesResourcesByQueue[reclaimeeQueueID]
		reclaimerQueue, reclaimeeQueue := r.getLeveledQueues(queues, reclaimer.Queue, reclaimeeQueueID)

		for _, batch := range batches {
			var remainingToCheck rs.ResourceQuantities
			var nonPipelinedMap map[common_info.QueueID]rs.ResourceQuantities
			remainingLabel := "remaining resources"
			if batch.HasNonPipelined {
				remainingLabel = "remaining non-pipelined resources"
			}
			if trackNonPipelined && batch.HasNonPipelined {
				if remainingNonPipelinedMap == nil {
					remainingNonPipelinedMap = make(map[common_info.QueueID]rs.ResourceQuantities, len(queueIDs))
				}
				var found bool
				remainingToCheck, found = remainingNonPipelinedMap[reclaimeeQueue.UID]
				if !found {
					remainingToCheck = queues[reclaimeeQueue.UID].GetNonPipelinedAllocatedShare()
					remainingNonPipelinedMap[reclaimeeQueue.UID] = remainingToCheck
				}
				nonPipelinedMap = remainingNonPipelinedMap
			} else {
				var found bool
				remainingToCheck, found = remainingResourcesMap[reclaimeeQueue.UID]
				if !found {
					remainingToCheck = queues[reclaimeeQueue.UID].GetAllocatedShare()
					remainingResourcesMap[reclaimeeQueue.UID] = remainingToCheck
				}
			}

			if !strategies.FitsReclaimStrategy(reclaimer.RequiredResources, reclaimer.VectorMap, reclaimerQueue, reclaimeeQueue,
				remainingToCheck, r.queuePriorityInQuotaReclaim) {
				log.InfraLogger.V(7).Do(func() {
					log.InfraLogger.Infof("queue <%s>, shouldn't be reclaimed, for %s resources %s: <%s>, deserved: <%s>, fairShare: <%s>",
						reclaimeeQueue.Name, stringVictimResourcesArray(batches, reclaimer.VectorMap),
						remainingLabel, remainingToCheck, reclaimeeQueue.GetDeservedShare(),
						reclaimeeQueue.GetFairShare())
				})
				return false, nil, nil
			}

			r.subtractReclaimedResources(
				queues, remainingResourcesMap, nonPipelinedMap, reclaimeeQueueID, batch, reclaimer.VectorMap, involvedResourcesByQueue,
			)
		}
	}

	return true, remainingResourcesMap, involvedResourcesByQueue
}

func (r *Reclaimable) subtractReclaimedResources(
	queues map[common_info.QueueID]*rs.QueueAttributes,
	remainingResourcesMap map[common_info.QueueID]rs.ResourceQuantities,
	remainingNonPipelinedMap map[common_info.QueueID]rs.ResourceQuantities,
	reclaimeeQueueID common_info.QueueID,
	reclaimedResources VictimResources,
	vectorMap *resource_info.ResourceVectorMap,
	involvedResourcesByQueue map[common_info.QueueID]map[rs.ResourceName]any,
) {
	plannedQuota := utils.QuantifyVector(reclaimedResources.Planned, vectorMap)
	var nonPipelinedQuota rs.ResourceQuantities
	if remainingNonPipelinedMap != nil && reclaimedResources.HasNonPipelined && reclaimedResources.NonPipelined != nil {
		if sameResourceVector(reclaimedResources.NonPipelined, reclaimedResources.Planned) {
			nonPipelinedQuota = plannedQuota
		} else {
			nonPipelinedQuota = utils.QuantifyVector(reclaimedResources.NonPipelined, vectorMap)
		}
	}

	for queue, ok := queues[reclaimeeQueueID]; ok; queue, ok = queues[queue.ParentQueue] {
		if _, found := remainingResourcesMap[queue.UID]; !found {
			remainingResourcesMap[queue.UID] = queues[queue.UID].GetAllocatedShare()
		}
		remainingResourcesMap[queue.UID].Sub(plannedQuota)

		if nonPipelinedQuota != nil {
			if _, found := remainingNonPipelinedMap[queue.UID]; !found {
				remainingNonPipelinedMap[queue.UID] = queues[queue.UID].GetNonPipelinedAllocatedShare()
			}
			remainingNonPipelinedMap[queue.UID].Sub(nonPipelinedQuota)
		}

		_, found := involvedResourcesByQueue[queue.UID]
		if found {
			maps.Copy(involvedResourcesByQueue[queue.UID], involvedResourcesByQueue[reclaimeeQueueID])
		} else {
			involvedResourcesByQueue[queue.UID] = maps.Clone(involvedResourcesByQueue[reclaimeeQueueID])
		}
	}
}

func sameResourceVector(a, b resource_info.ResourceVector) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

func needsNonPipelinedTracking(
	queues map[common_info.QueueID]*rs.QueueAttributes,
	queueIDs []common_info.QueueID,
	reclaimeesResourcesByQueue map[common_info.QueueID][]VictimResources,
) bool {
	for _, queueID := range queueIDs {
		for q, ok := queues[queueID]; ok; q, ok = queues[q.ParentQueue] {
			if q.HasPipelinedResources() {
				return true
			}
		}
		for _, batch := range reclaimeesResourcesByQueue[queueID] {
			if !batch.HasNonPipelined || !sameResourceVector(batch.NonPipelined, batch.Planned) {
				return true
			}
		}
	}
	return false
}

func (r *Reclaimable) reclaimingQueuesRemainWithinBoundaries(
	queues map[common_info.QueueID]*rs.QueueAttributes,
	reclaimer *ReclaimerInfo,
	remainingResourcesMap map[common_info.QueueID]rs.ResourceQuantities,
	involvedResourcesByQueue map[common_info.QueueID]map[rs.ResourceName]any,
) bool {

	requestedQuota := utils.QuantifyVector(reclaimer.RequiredResources, reclaimer.VectorMap)
	reclaimerInvolvedResources := getInvolvedResourcesNames([]resource_info.ResourceVector{reclaimer.RequiredResources}, reclaimer.VectorMap)

	for reclaimingQueue, found := queues[reclaimer.Queue]; found; reclaimingQueue, found = queues[reclaimingQueue.ParentQueue] {
		remainingResources, foundRemaining := remainingResourcesMap[reclaimingQueue.UID]
		if !foundRemaining {
			remainingResources = reclaimingQueue.GetAllocatedShare()
		}
		remainingResources.Add(requestedQuota)

		for siblingID := range remainingResourcesMap {
			sibling := queues[siblingID]
			if sibling.ParentQueue != reclaimingQueue.ParentQueue || sibling.UID == reclaimingQueue.UID {
				continue
			}

			siblingQueueRemainingResources, foundSib := remainingResourcesMap[sibling.UID]
			if !foundSib {
				siblingQueueRemainingResources = sibling.GetAllocatedShare()
			}

			involvedResources := maps.Clone(involvedResourcesByQueue[siblingID])
			maps.Copy(involvedResources, reclaimerInvolvedResources)
			if !r.isFairShareSaturationLowerPerResource(
				involvedResources,
				remainingResources, reclaimingQueue.GetFairShare(),
				siblingQueueRemainingResources, sibling.GetFairShare(),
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

func getInvolvedResourcesNames(resources []resource_info.ResourceVector, vectorMap *resource_info.ResourceVectorMap) map[rs.ResourceName]any {
	involvedResources := map[rs.ResourceName]any{}
	for _, vec := range resources {
		addInvolvedResourceNames(involvedResources, vec)
	}

	return involvedResources
}

func getInvolvedResourcesNamesFromVictims(victims []VictimResources) map[rs.ResourceName]any {
	involvedResources := map[rs.ResourceName]any{}
	for _, victim := range victims {
		addInvolvedResourceNames(involvedResources, victim.Planned)
	}

	return involvedResources
}

func addInvolvedResourceNames(involvedResources map[rs.ResourceName]any, vec resource_info.ResourceVector) {
	if vec == nil {
		return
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

func stringVictimResourcesArray(victims []VictimResources, vectorMap *resource_info.ResourceVectorMap) string {
	if len(victims) == 0 {
		return ""
	}
	parts := make([]string, 0, len(victims))
	for _, victim := range victims {
		parts = append(parts, fmt.Sprintf("%v", utils.QuantifyVector(victim.Planned, vectorMap)))
	}
	return strings.Join(parts, ",")
}
