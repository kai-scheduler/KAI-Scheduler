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

package framework

import (
	"fmt"
	"maps"
	"net/http"
	"time"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/queue_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/api/constants"
)

func (ssn *Session) AddGPUOrderFn(gof api.GpuOrderFn) {
	ssn.GpuOrderFns = append(ssn.GpuOrderFns, gof)
}

func (ssn *Session) AddNodePreOrderFn(npof api.NodePreOrderFn) {
	ssn.NodePreOrderFns = append(ssn.NodePreOrderFns, npof)
}

func (ssn *Session) AddNodeOrderFn(nof api.NodeOrderFn) {
	ssn.NodeOrderFns = append(ssn.NodeOrderFns, nof)
}

func (ssn *Session) AddPrePredicateFn(pf api.PrePredicateFn) {
	ssn.PrePredicateFns = append(ssn.PrePredicateFns, pf)
}

func (ssn *Session) AddVictimInvariantPrePredicateFn(pf api.VictimInvariantPrePredicateFn) {
	ssn.VictimInvariantPrePredicateFns = append(ssn.VictimInvariantPrePredicateFns, pf)
}

func (ssn *Session) AddSubsetNodesFn(snf api.SubsetNodesFn) {
	ssn.SubsetNodesFns = append(ssn.SubsetNodesFns, snf)
}

func (ssn *Session) AddPredicateFn(pf api.PredicateFn) {
	ssn.PredicateFns = append(ssn.PredicateFns, pf)
}

func (ssn *Session) AddJobOrderFn(jof common_info.CompareFn) {
	ssn.JobOrderFns = append(ssn.JobOrderFns, jof)
}

// AddVictimOrderFn registers a comparator used only to rank candidate
// eviction victims, without affecting pending-job allocation order.
//
// The registered JobOrderFns chain is always checked first (inverted,
// matching existing allocation-order semantics); comparators registered
// here apply only as a tiebreak, when every JobOrderFn treats l and r as
// equal. This ensures job-level protections (e.g. elastic at-min/above-min
// status) take precedence over any victim-specific comparator.
//
// Sign convention: vof(l, r) < 0 means l should be evicted before r. This
// is the direct, non-inverted sense -- unlike the JobOrderFn chain, which
// VictimOrderFn inverts internally when using it for the eviction path.
func (ssn *Session) AddVictimOrderFn(vof common_info.CompareFn) {
	ssn.VictimOrderFns = append(ssn.VictimOrderFns, vof)
}

func (ssn *Session) AddTaskOrderFn(tof common_info.CompareFn) {
	ssn.TaskOrderFns = append(ssn.TaskOrderFns, tof)
}

func (ssn *Session) AddSubGroupOrderFn(ssof common_info.CompareFn) {
	ssn.SubGroupOrderFns = append(ssn.SubGroupOrderFns, ssof)
}

func (ssn *Session) AddQueueOrderFn(qof api.CompareQueueFn) {
	ssn.QueueOrderFns = append(ssn.QueueOrderFns, qof)
}

func (ssn *Session) AddOnJobSolutionStartFn(jssf api.OnJobSolutionStartFn) {
	ssn.OnJobSolutionStartFns = append(ssn.OnJobSolutionStartFns, jssf)
}

func (ssn *Session) AddGetQueueAllocatedResourcesFn(of api.QueueResource) {
	ssn.GetQueueAllocatedResourcesFns = append(ssn.GetQueueAllocatedResourcesFns, of)
}

func (ssn *Session) AddPreemptVictimFilterFn(pf api.VictimFilterFn) {
	ssn.PreemptVictimFilterFns = append(ssn.PreemptVictimFilterFns, pf)
}

func (ssn *Session) AddConsolidationVictimFilterFn(cf api.VictimFilterFn) {
	ssn.ConsolidationVictimFilterFns = append(ssn.ConsolidationVictimFilterFns, cf)
}

func (ssn *Session) AddCanReclaimResourcesFn(crf api.CanReclaimResourcesFn) {
	ssn.CanReclaimResourcesFns = append(ssn.CanReclaimResourcesFns, crf)
}

func (ssn *Session) AddReclaimScenarioValidatorFn(rf api.ScenarioValidatorFn) {
	ssn.ReclaimScenarioValidatorFns = append(ssn.ReclaimScenarioValidatorFns, rf)
}

func (ssn *Session) AddPreemptScenarioValidatorFn(rf api.ScenarioValidatorFn) {
	ssn.PreemptScenarioValidatorFns = append(ssn.PreemptScenarioValidatorFns, rf)
}

func (ssn *Session) AddConsolidationScenarioValidatorFn(rf api.ScenarioValidatorFn) {
	ssn.ConsolidationScenarioValidatorFns = append(ssn.ConsolidationScenarioValidatorFns, rf)
}

func (ssn *Session) AddReclaimVictimFilterFn(rf api.VictimFilterFn) {
	ssn.ReclaimVictimFilterFns = append(ssn.ReclaimVictimFilterFns, rf)
}

func (ssn *Session) AddBindRequestMutateFn(fn api.BindRequestMutateFn) {
	ssn.BindRequestMutateFns = append(ssn.BindRequestMutateFns, fn)
}

func (ssn *Session) AddNumaPlacementFn(fn api.NumaPlacementFn) {
	if ssn.NumaPlacementFn != nil {
		log.InfraLogger.Errorf("NumaPlacementFn already registered; ignoring duplicate registration")
		return
	}
	ssn.NumaPlacementFn = fn
}

func (ssn *Session) GetNumaPlacement(task *pod_info.PodInfo, node *node_info.NodeInfo) (pod_info.NUMAPlacement, error) {
	if ssn.NumaPlacementFn == nil {
		return pod_info.NUMAPlacement{}, nil
	}
	return ssn.NumaPlacementFn(task, node)
}

func (ssn *Session) AddPreJobAllocationFn(fn api.PreJobAllocationFn) {
	ssn.PreJobAllocationFns = append(ssn.PreJobAllocationFns, fn)
}

func (ssn *Session) AddScenarioGenerator(name string, factory ScenarioGeneratorFactory) {
	ssn.ScenarioGeneratorRegistrations = append(ssn.ScenarioGeneratorRegistrations, ScenarioGeneratorRegistration{
		Name:    name,
		Factory: factory,
	})
}

func (ssn *Session) ValidateScenarioGeneratorBudgetKeys() error {
	if ssn.Config == nil || ssn.Config.ScenarioSearchBudgets == nil {
		return nil
	}
	known := map[string]struct{}{
		constants.ActionDefault:            {},
		constants.GeneratorNodeLocalGreedy: {},
		constants.GeneratorMultiNodeGang:   {},
	}
	for _, registration := range ssn.ScenarioGeneratorRegistrations {
		known[registration.Name] = struct{}{}
	}
	for name := range ssn.Config.ScenarioSearchBudgets.MaxGeneratorSearchDuration {
		if _, ok := known[name]; !ok {
			return fmt.Errorf("unknown scenario generator budget key %q", name)
		}
	}
	return nil
}

func (ssn *Session) CanReclaimResources(reclaimer *podgroup_info.PodGroupInfo) bool {
	for _, canReclaimFn := range ssn.CanReclaimResourcesFns {
		return canReclaimFn(reclaimer)
	}

	return false
}

func (ssn *Session) ReclaimVictimFilter(reclaimer *podgroup_info.PodGroupInfo, victim *podgroup_info.PodGroupInfo) bool {
	for _, rf := range ssn.ReclaimVictimFilterFns {
		if !rf(reclaimer, victim) {
			return false
		}
	}

	return true
}

func (ssn *Session) ReclaimScenarioValidatorFn(scenario api.ScenarioInfo) bool {
	for _, rf := range ssn.ReclaimScenarioValidatorFns {
		if !rf(scenario) {
			return false
		}
	}

	return true
}

func (ssn *Session) PreemptVictimFilter(preemptor *podgroup_info.PodGroupInfo, victim *podgroup_info.PodGroupInfo) bool {
	for _, pf := range ssn.PreemptVictimFilterFns {
		if !pf(preemptor, victim) {
			return false
		}
	}

	return true
}

func (ssn *Session) ConsolidationVictimFilter(preemptor *podgroup_info.PodGroupInfo, victim *podgroup_info.PodGroupInfo) bool {
	for _, cf := range ssn.ConsolidationVictimFilterFns {
		if !cf(preemptor, victim) {
			return false
		}
	}

	return true
}

func (ssn *Session) PreemptScenarioValidator(
	scenario api.ScenarioInfo,
) bool {
	for _, pf := range ssn.PreemptScenarioValidatorFns {
		if !pf(scenario) {
			return false
		}
	}

	return true
}

func (ssn *Session) ConsolidationScenarioValidator(
	scenario api.ScenarioInfo,
) bool {
	for _, cf := range ssn.ConsolidationScenarioValidatorFns {
		if !cf(scenario) {
			return false
		}
	}

	return true
}

func (ssn *Session) AddHttpHandler(path string, handler func(http.ResponseWriter, *http.Request)) {
	if server == nil {
		return
	}
	err := server.registerPlugin(path, handler)
	if err != nil {
		log.InfraLogger.Errorf("Failed to register plugin %s: %v", path, err)
	}
}

func (ssn *Session) OnJobSolutionStart() {
	for _, jssf := range ssn.OnJobSolutionStartFns {
		jssf()
	}
}

func (ssn *Session) QueueDeservedResources(queue *queue_info.QueueInfo) *resource_info.ResourceRequirements {
	for _, of := range ssn.GetQueueDeservedResourcesFns {
		return of(queue)
	}

	return nil
}

func (ssn *Session) AddGetQueueDeservedResourcesFn(of api.QueueResource) {
	ssn.GetQueueDeservedResourcesFns = append(ssn.GetQueueDeservedResourcesFns, of)
}

func (ssn *Session) AddGetQueueFairShareFn(of api.QueueResource) {
	ssn.GetQueueFairShareFns = append(ssn.GetQueueFairShareFns, of)
}

func (ssn *Session) AddIsNonPreemptibleJobOverQueueQuotaFns(of api.IsJobOverCapacityFn) {
	ssn.IsNonPreemptibleJobOverQueueQuotaFns = append(ssn.IsNonPreemptibleJobOverQueueQuotaFns, of)
}

func (ssn *Session) AddIsJobOverCapacityFn(of api.IsJobOverCapacityFn) {
	ssn.IsJobOverCapacityFns = append(ssn.IsJobOverCapacityFns, of)
}

func (ssn *Session) AddIsTaskAllocationOnNodeOverCapacityFn(of api.IsTaskAllocationOverCapacityFn) {
	ssn.IsTaskAllocationOnNodeOverCapacityFns = append(ssn.IsTaskAllocationOnNodeOverCapacityFns, of)
}

func (ssn *Session) QueueFairShare(queue *queue_info.QueueInfo) *resource_info.ResourceRequirements {
	for _, of := range ssn.GetQueueFairShareFns {
		return of(queue)
	}

	return nil
}

func (ssn *Session) QueueAllocatedResources(queue *queue_info.QueueInfo) *resource_info.ResourceRequirements {
	for _, of := range ssn.GetQueueAllocatedResourcesFns {
		return of(queue)
	}

	return nil
}

func jobOrderCreationFallback(l, r interface{}) bool {
	lv := l.(*podgroup_info.PodGroupInfo)
	rv := r.(*podgroup_info.PodGroupInfo)
	if lv.CreationTimestamp.Equal(&rv.CreationTimestamp) {
		return lv.UID < rv.UID
	}
	return lv.CreationTimestamp.Before(&rv.CreationTimestamp)
}

func (ssn *Session) JobOrderFn(l, r interface{}) bool {
	for _, jof := range ssn.JobOrderFns {
		if j := jof(l, r); j != 0 {
			return j < 0
		}
	}
	return jobAgeFallback(l, r)
}

// VictimOrderFn reports whether l should be evicted before r.
//
// The JobOrderFns chain is consulted first, inverted; VictimOrderFns
// registered via AddVictimOrderFn apply only when every JobOrderFn treats
// l and r as equal. With no VictimOrderFns registered, this reduces to
// the original !JobOrderFn(l, r) behavior.
func (ssn *Session) VictimOrderFn(l, r interface{}) bool {
	for _, jof := range ssn.JobOrderFns {
		if j := jof(l, r); j != 0 {
			return j > 0
		}
	}
	for _, vof := range ssn.VictimOrderFns {
		if v := vof(l, r); v != 0 {
			return v < 0
		}
	}
	return !jobAgeFallback(l, r)
}

func jobAgeFallback(l, r interface{}) bool {
	lv := l.(*podgroup_info.PodGroupInfo)
	rv := r.(*podgroup_info.PodGroupInfo)

	lStarted, rStarted := lv.HasRunningPod(), rv.HasRunningPod()
	if lStarted != rStarted {
		return lStarted
	}
	if lStarted {
		lStart, rStart := startedAt(lv), startedAt(rv)
		if !lStart.Equal(rStart) {
			return lStart.Before(rStart)
		}
	}
	return jobOrderCreationFallback(l, r)
}

func startedAt(job *podgroup_info.PodGroupInfo) time.Time {
	if job.LastStartTimestamp == nil || job.LastStartTimestamp.IsZero() {
		return job.CreationTimestamp.Time
	}
	return *job.LastStartTimestamp
}

func (ssn *Session) TaskOrderFn(l, r interface{}) bool {
	return ssn.taskOrder(l, r, false)
}

// TaskOrderForAllocation returns the task order to use with GetTasksToAllocate for the same allocation mode.
func (ssn *Session) TaskOrderForAllocation(mode podgroup_info.TaskAllocationMode) common_info.LessFn {
	if mode == podgroup_info.VictimReallocationPreferOriginalNode {
		return func(l, r interface{}) bool { return ssn.taskOrder(l, r, true) }
	}
	return ssn.TaskOrderFn
}

func (ssn *Session) taskOrder(l, r interface{}, preferOriginalNode bool) bool {
	for _, compareTasks := range ssn.TaskOrderFns {
		if comparison := compareTasks(l, r); comparison != 0 {
			return comparison < 0
		}
	}

	lv := l.(*pod_info.PodInfo)
	rv := r.(*pod_info.PodInfo)

	// After explicit task priorities, prefer victims on nodes that can still
	// accommodate all current occupants. UsedVector counts releasing pods and
	// pipelined replacements. Normal placement checks still decide eligibility.
	if preferOriginalNode {
		prefer := func(t *pod_info.PodInfo) bool {
			if !t.IsVirtualStatus || t.Status != pod_status.Releasing {
				return false
			}
			n := ssn.ClusterInfo.Nodes[t.NodeName]
			return n != nil && n.UsedVector.LessEqual(n.AllocatableVector)
		}
		if left, right := prefer(lv), prefer(rv); left != right {
			return left
		}
	}
	// Break ties by creation time and UID.
	if lv.Pod.CreationTimestamp.Equal(&rv.Pod.CreationTimestamp) {
		return lv.UID < rv.UID
	} else {
		return lv.Pod.CreationTimestamp.Before(&rv.Pod.CreationTimestamp)
	}
}

func (ssn *Session) SubGroupOrderFn(l, r interface{}) bool {
	lSubGroupSet := l.(subgroup_info.SubGroupMember)
	rSubGroupSet := r.(subgroup_info.SubGroupMember)
	for _, compareFn := range ssn.SubGroupOrderFns {
		if comparison := compareFn(lSubGroupSet, rSubGroupSet); comparison != 0 {
			return comparison < 0
		}
	}
	return lSubGroupSet.GetName() < rSubGroupSet.GetName()
}

func (ssn *Session) QueueOrderFn(lQ, rQ *queue_info.QueueInfo, lJob, rJob *podgroup_info.PodGroupInfo,
	lVictims, rVictims []*podgroup_info.PodGroupInfo,
) bool {
	minNodeGPUMemory := ssn.ClusterInfo.MinNodeGPUMemoryMiB
	for _, qof := range ssn.QueueOrderFns {
		if j := qof(lQ, rQ, lJob, rJob, lVictims, rVictims, minNodeGPUMemory); j != 0 {
			return j < 0
		}
	}

	// If no queue order funcs, order queue by CreationTimestamp first, then by UID.
	if lQ.CreationTimestamp.Equal(&rQ.CreationTimestamp) {
		return lQ.UID < rQ.UID
	}
	return lQ.CreationTimestamp.Before(&rQ.CreationTimestamp)
}

func (ssn *Session) IsNonPreemptibleJobOverQueueQuotaFn(job *podgroup_info.PodGroupInfo,
	tasksToAllocate []*pod_info.PodInfo) *api.SchedulableResult {

	for _, fn := range ssn.IsNonPreemptibleJobOverQueueQuotaFns {
		if result := fn(job, tasksToAllocate); !result.IsSchedulable {
			return result
		}
	}

	return &api.SchedulableResult{
		IsSchedulable: true,
		Reason:        "",
		Message:       "",
		Details:       nil,
	}
}

func (ssn *Session) IsJobOverQueueCapacityFn(job *podgroup_info.PodGroupInfo,
	tasksToAllocate []*pod_info.PodInfo) *api.SchedulableResult {
	for _, fn := range ssn.IsJobOverCapacityFns {
		if result := fn(job, tasksToAllocate); !result.IsSchedulable {
			return result
		}
	}

	return &api.SchedulableResult{
		IsSchedulable: true,
		Reason:        "",
		Message:       "",
		Details:       nil,
	}
}

func (ssn *Session) IsTaskAllocationOnNodeOverCapacityFn(task *pod_info.PodInfo, job *podgroup_info.PodGroupInfo,
	node *node_info.NodeInfo) *api.SchedulableResult {
	for _, fn := range ssn.IsTaskAllocationOnNodeOverCapacityFns {
		if result := fn(task, job, node); !result.IsSchedulable {
			return result
		}
	}

	return &api.SchedulableResult{
		IsSchedulable: true,
		Reason:        "",
		Message:       "",
		Details:       nil,
	}
}

func (ssn *Session) SubsetNodesFn(
	podGroup *podgroup_info.PodGroupInfo, subGroupInfo *subgroup_info.SubGroupInfo,
	podSets map[string]*subgroup_info.PodSet, tasks []*pod_info.PodInfo, initNodeSet node_info.NodeSet,
) ([]node_info.NodeSet, error) {
	nodeSets := []node_info.NodeSet{initNodeSet}
	for _, subsetNodesFn := range ssn.SubsetNodesFns {
		log.InfraLogger.V(7).Do(func() {
			log.InfraLogger.Infof(
				"Running plugin func <%v> on podGroup <%s/%s>", subsetNodesFn, podGroup.Namespace, podGroup.Namespace)
		})
		var newNodeSets []node_info.NodeSet
		for _, nodeSet := range nodeSets {
			nodeSubsets, err := subsetNodesFn(podGroup, subGroupInfo, podSets, tasks, nodeSet)
			if err != nil {
				return nil, err
			}
			newNodeSets = append(newNodeSets, nodeSubsets...)
		}
		nodeSets = newNodeSets

		logNodeSetsPluginResult(subsetNodesFn, podGroup, nodeSets)
	}
	return nodeSets, nil
}

func logNodeSetsPluginResult(subsetNodesFn api.SubsetNodesFn, podGroup *podgroup_info.PodGroupInfo, nodeSets []node_info.NodeSet) {
	log.InfraLogger.V(7).Do(func() {
		nodeSetNames := make([][]string, 0, len(nodeSets))
		for _, nodeSet := range nodeSets {
			names := make([]string, 0, len(nodeSet))
			for _, node := range nodeSet {
				names = append(names, node.Name)
			}
			nodeSetNames = append(nodeSetNames, names)
		}
		log.InfraLogger.Infof(
			"Result of plugin func <%v> on podGroup <%s/%s> is %v", subsetNodesFn, podGroup.Namespace, podGroup.Namespace,
			nodeSetNames)
	})
}

func (ssn *Session) PrePredicateFn(task *pod_info.PodInfo, job *podgroup_info.PodGroupInfo) error {
	ssn.dropAffinityState(task.Pod.UID)
	for _, prePredicate := range ssn.PrePredicateFns {
		err := prePredicate(task, job)
		if err != nil {
			log.InfraLogger.V(6).Do(func() {
				log.InfraLogger.Infof(
					"Failed to run Pre-Predicate on task %s", task.Name)
			})
			return err
		}
	}
	return nil
}

func (ssn *Session) VictimInvariantPrePredicateFailure(
	task *pod_info.PodInfo,
) *api.VictimInvariantPrePredicateFailure {
	for _, prePredicate := range ssn.VictimInvariantPrePredicateFns {
		if failure := prePredicate(task); failure != nil {
			return failure
		}
	}

	return nil
}

func (ssn *Session) PredicateFn(task *pod_info.PodInfo, job *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
	for _, pfn := range ssn.PredicateFns {
		err := pfn(task, job, node)
		if err != nil {
			log.InfraLogger.V(6).Do(func() {
				log.InfraLogger.Infof(
					"Failed to run Predicate on task %s", task.Name)
			})
			return err
		}
	}
	return nil
}

func (ssn *Session) GpuOrderFn(task *pod_info.PodInfo, node *node_info.NodeInfo, gpuIdx string) (float64, error) {
	score := float64(0)
	for _, gof := range ssn.GpuOrderFns {
		pluginScore, err := gof(task, node, gpuIdx)
		if err != nil {
			return 0, err
		}
		score += pluginScore
	}

	return score, nil
}

func (ssn *Session) NodePreOrderFn(task *pod_info.PodInfo, fittingNodes []*node_info.NodeInfo) {
	for _, nodePreOrderFn := range ssn.NodePreOrderFns {
		if err := nodePreOrderFn(task, fittingNodes); err != nil {
			log.InfraLogger.Errorf(
				"Failed to run pre-order on task %s: %v", task.Name, err)
		}
	}
}

func (ssn *Session) NodeOrderFn(task *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
	priorityScore := float64(0)
	for _, nodeOrderFn := range ssn.NodeOrderFns {
		score, err := nodeOrderFn(task, node)
		if err != nil {
			return 0, err
		}
		priorityScore += score
	}
	return priorityScore, nil
}

func (ssn *Session) IsRestrictNodeSchedulingEnabled() bool {
	return ssn.SchedulerParams.RestrictSchedulingNodes
}

func (ssn *Session) MutateBindRequestAnnotations(pod *pod_info.PodInfo, nodeName string) map[string]string {
	annotations := map[string]string{}
	for _, fn := range ssn.BindRequestMutateFns {
		maps.Copy(annotations, fn(pod, nodeName))
	}
	return annotations
}

func (ssn *Session) PreJobAllocation(job *podgroup_info.PodGroupInfo) {
	for _, preJobAllocationFn := range ssn.PreJobAllocationFns {
		preJobAllocationFn(job)
	}
}
