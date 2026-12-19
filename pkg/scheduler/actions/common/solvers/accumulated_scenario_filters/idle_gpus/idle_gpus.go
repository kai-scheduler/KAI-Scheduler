// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package accumulated_scenario_filters

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/allocprobe"

	"cmp"
	"fmt"
	"sort"

	"golang.org/x/exp/slices"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
)

const (
	idleGpuFilterName               = "AccumulatedIdleGpus"
	nonAccumulatedScenarioBaseError = "accumulatedIdleGpus requires all the filters scenarios using the same instance to be based on the same scenario with accumulation of potential victims. "
	requiredResourcesDiffError      = "The pending task %s didn't appear in the scenario given at the AccumulatedIdleGpus ctor"
	recordedVictimsDiffError        = "The recorded victims should remain the same between the different scenario filtering. %d cache hits, pre update recorded tasks seen %d, post update recorded tasks seen %d"
	potentialVictimsDiffError       = "The list of potential victims for the current scenario should contain the previous list of potential victims. Only %d out %d tasks are the contained in the current scenario"
)

type AccumulatedIdleGpus struct {
	victims scenario.VictimCursor

	// requiredGpusSorted contains the amount of gpus required by scenario pending task,
	// sorted from the largest to the smallest.
	requiredGpusSorted []float64

	nodesNameToIdleGpus map[string]float64
	// maxFreeGpuNodesSorted is a slice of nodeNames with a requiredGPUs number of nodes with the most idle gpus
	maxFreeGpuNodesSorted []string

	// pendingTasksInState holds a reference for all scenario pending tasks given by the scenarios to the
	// NewIdleGpusFilter or Filter function.
	// This value is used for assertions run on the scenarios given in the Filter function.
	pendingTasksInState map[common_info.PodID]bool
	// recordedVictimsInCache holds a reference for all recorded victim tasks given by the scenarios to the
	// NewIdleGpusFilter or Filter function.
	// This helps us to calculate "gpus freed by victim task eviction" only once for each task,
	// even if multiple scenarios reference to a single task as a victim.
	recordedVictimsInCache map[common_info.PodID]bool
	// potentialVictimsInCache holds a reference for all potential victim tasks given by the scenarios to the
	// NewIdleGpusFilter or Filter function.
	// This helps us to calculate "gpus freed by victim task eviction" only once for each task,
	// even if multiple scenarios reference to a single task as a victim.
	potentialVictimsInCache map[common_info.PodID]bool

	// We have a separate map for each type of task to help with scenario accumulated build assertions.
}

func NewIdleGpusFilter(
	scenario *scenario.ByNodeScenario, nodeInfosMap map[string]*node_info.NodeInfo) *AccumulatedIdleGpus {
	allocprobe.IdleInit.Add(1)
	if scenario == nil {
		return nil
	}
	idleGpusMap, relevantNodesSorted := createGpuMap(nodeInfosMap, len(scenario.PendingTasks()))

	filter := &AccumulatedIdleGpus{
		nodesNameToIdleGpus:     idleGpusMap,
		maxFreeGpuNodesSorted:   relevantNodesSorted,
		pendingTasksInState:     make(map[common_info.PodID]bool),
		recordedVictimsInCache:  make(map[common_info.PodID]bool),
		potentialVictimsInCache: make(map[common_info.PodID]bool),
	}
	err := filter.updateStateWithScenario(scenario, true)
	if err != nil {
		return nil
	}

	return filter
}

func (ig *AccumulatedIdleGpus) Name() string {
	return idleGpuFilterName
}

func (ig *AccumulatedIdleGpus) Filter(scenario *scenario.ByNodeScenario) (bool, error) {
	allocprobe.Idle.Add(1)
	err := ig.updateStateWithScenario(scenario, false)
	if err != nil {
		return false, err
	}

	return greedyMatchRequirements(
		ig.requiredGpusSorted,
		ig.maxFreeGpuNodesSorted,
		func(node string) float64 { return ig.nodesNameToIdleGpus[node] },
	), nil
}

func (ig *AccumulatedIdleGpus) updateStateWithScenario(scenario *scenario.ByNodeScenario, isFirstScenario bool) error {
	// Pending requirements and recorded victims are fixed within one builder.
	// Keep the full accumulation checks when given another scenario object.
	cursor := ig.victims
	recorded, potential, first := cursor.Advance(scenario)
	if first {
		if !isFirstScenario {
			if err := ig.validateVictims(recorded, potential); err != nil {
				return err
			}
		}
		if err := ig.updateRequiredResources(scenario, isFirstScenario); err != nil {
			return err
		}
		ig.updateVictimList(recorded, ig.recordedVictimsInCache)
	}
	ig.updateVictimList(potential, ig.potentialVictimsInCache)
	ig.victims = cursor
	return nil
}

func (ig *AccumulatedIdleGpus) updateVictimList(
	victimTasks []*pod_info.PodInfo, relevantCacheData map[common_info.PodID]bool,
) {
	var minIdleGpusRelevant string
	if len(ig.maxFreeGpuNodesSorted) > 0 {
		minIdleGpusRelevant = ig.maxFreeGpuNodesSorted[len(ig.maxFreeGpuNodesSorted)-1]
	}

	iterateNewVictims(victimTasks, relevantCacheData, func(task *pod_info.PodInfo) {
		minIdleGpusRelevant = ig.updateWithVictim(task, minIdleGpusRelevant)
	})
}

// Validate a replacement before mutating capacity. A rejected scenario must
// leave the last valid prefix usable.
func (ig *AccumulatedIdleGpus) validateVictims(recorded, potential []*pod_info.PodInfo) error {
	known, added := victimOverlap(recorded, ig.recordedVictimsInCache)
	if previous := len(ig.recordedVictimsInCache); known != previous || added != 0 {
		return fmt.Errorf(nonAccumulatedScenarioBaseError+recordedVictimsDiffError, known, previous, previous+added)
	}
	known, _ = victimOverlap(potential, ig.potentialVictimsInCache)
	if previous := len(ig.potentialVictimsInCache); known != previous {
		return fmt.Errorf(nonAccumulatedScenarioBaseError+potentialVictimsDiffError, known, previous)
	}
	return nil
}

func victimOverlap(tasks []*pod_info.PodInfo, cached map[common_info.PodID]bool) (known, added int) {
	seen := make(map[common_info.PodID]bool, len(tasks))
	for _, task := range tasks {
		if task.NodeName == "" || seen[task.UID] {
			continue
		}
		seen[task.UID] = true
		if cached[task.UID] {
			known++
		} else {
			added++
		}
	}
	return known, added
}

func (ig *AccumulatedIdleGpus) updateRequiredResources(scenario *scenario.ByNodeScenario, firstScenarioSet bool) error {
	if !firstScenarioSet {
		if err := ig.assertRequiredResourcesInCache(scenario); err != nil {
			return err
		}
	}

	var requiredResources []float64
	for _, pod := range scenario.PendingTasks() {
		requiredResources = append(requiredResources, pod.GpuRequirement.GetGpusQuota())
		ig.pendingTasksInState[pod.UID] = true
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(requiredResources)))
	ig.requiredGpusSorted = requiredResources
	return nil
}

func (ig *AccumulatedIdleGpus) assertRequiredResourcesInCache(scenario *scenario.ByNodeScenario) error {
	for _, pod := range scenario.PendingTasks() {
		if !ig.pendingTasksInState[pod.UID] {
			return fmt.Errorf(nonAccumulatedScenarioBaseError+requiredResourcesDiffError, pod.UID)
		}
	}
	return nil
}

func (ig *AccumulatedIdleGpus) updateWithVictim(task *pod_info.PodInfo, minIdleGpusRelevant string) string {
	if len(ig.nodesNameToIdleGpus) == 0 {
		return ""
	}

	prevMinRelevantValue := ig.nodesNameToIdleGpus[minIdleGpusRelevant]
	ig.nodesNameToIdleGpus[task.NodeName] += task.AcceptedGpuRequirement.GetGpusQuota()

	if ig.nodesNameToIdleGpus[task.NodeName] > prevMinRelevantValue {
		ig.maxFreeGpuNodesSorted = orderedInsert(ig.maxFreeGpuNodesSorted, task.NodeName,
			true, func(i, j string) int {
				return cmp.Compare(ig.nodesNameToIdleGpus[j], ig.nodesNameToIdleGpus[i])
			})
		minIdleGpusRelevant = ig.maxFreeGpuNodesSorted[len(ig.maxFreeGpuNodesSorted)-1]
	}
	return minIdleGpusRelevant
}

func createGpuMap(nodeInfosMap map[string]*node_info.NodeInfo, relevantNodesLen int) (map[string]float64, []string) {
	idleGpusMap := map[string]float64{}
	relevantNodesSorted := make([]string, 0)
	minRelevantValue := float64(-1)

	for _, nodeInfo := range nodeInfosMap {
		idleGpusMap[nodeInfo.Name] = nodeIdleOrReleasingGpuCapacity(nodeInfo)

		if idleGpusMap[nodeInfo.Name] > minRelevantValue || len(relevantNodesSorted) < relevantNodesLen {
			replace := relevantNodesLen <= len(relevantNodesSorted)
			relevantNodesSorted = orderedInsert(relevantNodesSorted, nodeInfo.Name, replace,
				func(i, j string) int {
					return cmp.Compare(idleGpusMap[j], idleGpusMap[i])
				})
			minRelevantValue = idleGpusMap[relevantNodesSorted[len(relevantNodesSorted)-1]]
		}
	}

	return idleGpusMap, relevantNodesSorted
}

func orderedInsert[T cmp.Ordered](ts []T, t T, replace bool, cmp func(T, T) int) []T {
	i, _ := slices.BinarySearchFunc(ts, t, cmp) // find slot

	if updatedTS, found := updateLocationIfTAlreadyExists(ts, t, i); found {
		return updatedTS
	}

	if replace {
		return insertWithoutIncreasingListSize(ts, t, i)
	} else {
		return slices.Insert(ts, i, t)
	}
}

func insertWithoutIncreasingListSize[T cmp.Ordered](ts []T, t T, i int) []T {
	if i == len(ts)-1 {
		ts[i] = t
		return ts
	}
	for j := len(ts) - 1; j > i; j-- {
		ts[j] = ts[j-1]
	}
	ts[i] = t
	return ts
}

func updateLocationIfTAlreadyExists[T cmp.Ordered](ts []T, t T, i int) ([]T, bool) {
	for j := range len(ts) {
		if ts[j] == t {
			if j == i {
				return ts, true
			}
			shiftElementLeft(ts, j, i)
			return ts, true
		}
	}
	return nil, false
}
