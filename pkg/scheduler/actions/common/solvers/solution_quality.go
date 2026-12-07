// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"cmp"
	"encoding/json"
	"reflect"
	"slices"
	"sort"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

// solutionQuality measures retained final effects, independently of the candidate's
// victim descriptors. Smaller values are preferred at the first differing field.
type solutionQuality struct {
	DirectRanks                              []int
	DisruptedJobs, PodEvictions, Relocations int
	DescendingRanks                          []int
}

func (a solutionQuality) Compare(b solutionQuality) int {
	if order := slices.Compare(a.DirectRanks, b.DirectRanks); order != 0 {
		return order
	}
	for _, pair := range [][2]int{{a.DisruptedJobs, b.DisruptedJobs}, {a.PodEvictions, b.PodEvictions}, {a.Relocations, b.Relocations}} {
		if order := cmp.Compare(pair[0], pair[1]); order != 0 {
			return order
		}
	}
	return slices.Compare(a.DescendingRanks, b.DescendingRanks)
}

type qualityTask struct {
	uid     common_info.PodID
	job     common_info.PodGroupID
	running bool
	place   qualityPlacement
}

type qualityPlacement struct {
	node     string
	groups   []schedulingv1alpha2.FractionalGpuGroup
	claims   bindrequest_info.ResourceClaimInfo
	extended *pod_info.ExtendedResourceClaim
	numa     pod_info.NUMAPlacement
}

type qualityState struct {
	ssn        *framework.Session
	tasks      []qualityTask
	ranks      map[common_info.PodGroupID]int
	target     common_info.PodGroupID
	roots      []common_info.PodID
	batchRanks map[common_info.PodID]int
}

// firstBatchOnly certifies the minimum nonempty direct vector and no secondary
// effects. Unknown/collateral direct tasks receive a larger rank and fail this check.
func (state *qualityState) firstBatchOnly() bool {
	score := state.Score()
	return len(score.DirectRanks) == 1 && score.DirectRanks[0] == 0 && score.DisruptedJobs == 0
}

func (s *JobSolver) captureSolutionQuality(ssn *framework.Session, target *podgroup_info.PodGroupInfo,
	budget *jobSearchBudget) bool {
	if s.preserveVictimsQueue != nil {
		s.preserveVictimsQueue()
	}
	batches, complete := s.rankQueue.Clone().DrainVictimBatchesUntil(budget.Exhausted)
	if !complete {
		return false
	}
	ranks := map[common_info.PodGroupID]int{}
	for index := 0; !s.rankQueue.IsEmpty(); index++ {
		if budget.Exhausted() {
			return false
		}
		victim := s.rankQueue.PopNextJob()
		if _, exists := ranks[victim.UID]; !exists {
			ranks[victim.UID] = index
		}
	}
	s.quality = captureLayeredQualityState(ssn, target, ranks, batches)
	return true
}

// Direct order is frozen before speculation. Root task identities select only
// this admission batch (or resize stand-in), not previously placed target pods.
func captureLayeredQualityState(ssn *framework.Session, target *podgroup_info.PodGroupInfo,
	ranks map[common_info.PodGroupID]int, batches []utils.VictimBatch) *qualityState {
	state := captureQualityState(ssn, target.UID, ranks)
	state.target = target.UID
	state.batchRanks = make(map[common_info.PodID]int)
	for rank, batch := range batches {
		for _, uid := range batch.TaskUIDs {
			state.batchRanks[uid] = rank
		}
	}
	for _, task := range podgroup_info.GetTasksToAllocate(target, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.SimulatedTaskAllocation) {
		state.roots = append(state.roots, task.UID)
	}
	return state
}

// captureQualityState runs in the restored pre-search scheduling state before a
// scored simulation. Earlier probes must have been discarded successfully. Only
// existing active victims can contribute to disruption quality.
func captureQualityState(ssn *framework.Session, target common_info.PodGroupID,
	ranks map[common_info.PodGroupID]int) *qualityState {
	state := &qualityState{ssn: ssn, ranks: make(map[common_info.PodGroupID]int, len(ranks))}
	capacity := 0
	for uid, job := range ssn.ClusterInfo.PodGroupInfos {
		if uid != target {
			for status, tasks := range job.PodStatusIndex {
				if pod_status.IsActiveAllocatedStatus(status) {
					capacity += len(tasks)
				}
			}
		}
	}
	state.tasks = make([]qualityTask, 0, capacity)
	for uid, rank := range ranks {
		state.ranks[uid] = rank
	}
	for uid, job := range ssn.ClusterInfo.PodGroupInfos {
		if uid == target {
			continue
		}
		for taskID, task := range job.GetAllPodsMap() {
			if !pod_status.IsActiveAllocatedStatus(task.Status) {
				continue
			}
			place := taskQualityPlacement(task)
			place.groups = slices.Clone(place.groups)
			place.numa = place.numa.Clone()
			if len(place.claims) != 0 {
				place.claims = make(bindrequest_info.ResourceClaimInfo, len(task.ResourceClaimInfo))
				for name, claim := range task.ResourceClaimInfo {
					place.claims[name] = claim.DeepCopy()
				}
			} else {
				place.claims = nil
			}
			if place.extended != nil {
				place.extended = &pod_info.ExtendedResourceClaim{
					UID: place.extended.UID, Allocation: place.extended.Allocation.DeepCopy(),
				}
			}
			state.tasks = append(state.tasks, qualityTask{taskID, uid, task.Status != pod_status.Pipelined, place})
		}
	}
	return state
}

// Score observes the live successful simulation before its statement is discarded.
// Full placement identities are compared without serializing cluster accounting or
// requested/accepted resource caches. The original task set also catches restored
// reservations omitted from a candidate's reported victim list.
func (state *qualityState) Score() solutionQuality {
	var score solutionQuality
	rootNodes := map[string]bool{}
	if target := state.ssn.ClusterInfo.PodGroupInfos[state.target]; target != nil {
		for _, uid := range state.roots {
			if task := target.GetAllPodsMap()[uid]; task != nil && task.NodeName != "" {
				rootNodes[task.NodeName] = true
			}
		}
	}
	direct := map[int]bool{}
	disrupted := make(map[common_info.PodGroupID]struct{})
	for _, before := range state.tasks {
		var after *pod_info.PodInfo
		if job := state.ssn.ClusterInfo.PodGroupInfos[before.job]; job != nil {
			after = job.GetAllPodsMap()[before.uid]
		}
		active := after != nil && pod_status.IsActiveAllocatedStatus(after.Status)
		moved := !active || !before.place.equal(taskQualityPlacement(after))
		evicted := before.running && (!active || after.Status == pod_status.Pipelined || moved)
		if !moved && !evicted {
			continue
		}
		// This is the agreed node association, not resource-level provenance.
		// All remaining effects, including off-root gang companions, are charged
		// downstream rather than disappearing when no dependency path is known.
		if rootNodes[before.place.node] {
			rank, ok := state.batchRanks[before.uid]
			if !ok {
				rank = int(^uint(0) >> 1)
			}
			direct[rank] = true
			continue
		}
		disrupted[before.job] = struct{}{}
		if evicted {
			score.PodEvictions++
		}
		if moved && active && after.NodeName != "" {
			score.Relocations++
		}
	}
	for rank := range direct {
		score.DirectRanks = append(score.DirectRanks, rank)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(score.DirectRanks)))
	score.DisruptedJobs = len(disrupted)
	for uid := range disrupted {
		rank, ok := state.ranks[uid]
		if !ok {
			// Unknown jobs must never become artificially preferred victims.
			rank = int(^uint(0) >> 1)
		}
		score.DescendingRanks = append(score.DescendingRanks, rank)
	}
	if len(score.DescendingRanks) > 1 {
		sort.Sort(sort.Reverse(sort.IntSlice(score.DescendingRanks)))
	}
	return score
}

func taskQualityPlacement(task *pod_info.PodInfo) qualityPlacement {
	return qualityPlacement{task.NodeName, task.FractionalGpuGroups, task.ResourceClaimInfo, task.ExtendedResourceClaim, task.NUMAPlacement}
}

func (a qualityPlacement) equal(b qualityPlacement) bool {
	if a.node != b.node || !sameQualityElements(a.groups, b.groups, func(a, b schedulingv1alpha2.FractionalGpuGroup) bool { return a == b }) ||
		!sameQualityElements(a.numa.Zones, b.numa.Zones, qualityJSONEqual[pod_info.ZonePlacement]) ||
		!sameQualityElements(a.numa.MemoryGroups, b.numa.MemoryGroups, qualityJSONEqual[pod_info.MemoryGroupPlacement]) ||
		len(a.claims) != len(b.claims) || !qualityJSONEqual(a.extended, b.extended) {
		return false
	}
	for name, claim := range a.claims {
		other, ok := b.claims[name]
		if !ok || !qualityJSONEqual(claim, other) {
			return false
		}
	}
	return true
}

// Placement slices are multisets in the independent observer. Comparing counts
// also handles duplicate entries without allocating a sorted copy per candidate.
func sameQualityElements[T any](a, b []T, equal func(T, T) bool) bool {
	if len(a) != len(b) {
		return false
	}
	for index, value := range a {
		if equal(value, b[index]) {
			continue
		}
		count := 0
		for _, other := range a {
			if equal(value, other) {
				count++
			}
		}
		for _, other := range b {
			if equal(value, other) {
				count--
			}
		}
		if count != 0 {
			return false
		}
	}
	return true
}

func qualityJSONEqual[T any](a, b T) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}
	// Quantity internals may differ while exposing the same serialized identity.
	left, leftErr := json.Marshal(a)
	right, rightErr := json.Marshal(b)
	return leftErr == nil && rightErr == nil && slices.Equal(left, right)
}
