// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solver_comparison

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/deferredresize"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/contractcheck"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

// Capture detaches observable task effects and resource accounting. The immutable
// fixture bytes supplied by the runner preserve the remaining policy inputs.
func Capture(ssn *framework.Session, fixture []byte) contractcheck.Snapshot {
	snapshot := contractcheck.Snapshot{}
	nodes := map[string]any{}
	for name, node := range ssn.ClusterInfo.Nodes {
		nodes[name] = map[string]any{"node": node.Node, "allocatable": node.AllocatableVector, "idle": node.IdleVector, "used": node.UsedVector, "releasing": node.ReleasingVector, "numa": node.NumaTopology, "sharing": canonicalSharing(node), "storage": node.AccessibleStorageCapacities}
	}
	taskDetails := map[string]any{}
	jobDetails := map[string]any{}
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		jobDetails[string(job.UID)] = map[string]any{"queue": job.Queue, "priority": job.Priority, "preemptibility": job.Preemptibility, "hierarchy": hierarchy(job.RootSubGroupSet)}
		for uid, task := range job.GetAllPodsMap() {
			accepted := task.AcceptedResourceVector
			acceptedGPU := task.AcceptedGpuRequirement
			groups := any(task.FractionalGpuGroups)
			numa := any(task.NUMAPlacement)
			if task.Status == pod_status.Pending {
				accepted = nil
				acceptedGPU = *resource_info.NewGpuResourceRequirement()
				if task.NodeName == "" {
					groups = nil
					numa = nil
				}
			}
			taskDetails[string(uid)] = map[string]any{"virtual": task.IsVirtualStatus, "requested": task.ResReqVector, "accepted": accepted, "requestedGPU": gpuRequirement(task.GpuRequirement), "acceptedGPU": gpuRequirement(acceptedGPU), "groups": groups, "numa": numa, "claims": task.ResourceClaimInfo, "extendedClaim": task.ExtendedResourceClaim, "rawNode": task.NodeName}
		}
	}
	payload, err := json.Marshal(map[string]any{"config": ssn.Config, "nodes": nodes, "fixture": fixture, "tasks": taskDetails, "jobs": jobDetails})
	if err != nil {
		panic(err)
	}
	snapshot.Payload = payload
	snapshot.Policy, err = json.Marshal(jobDetails)
	if err != nil {
		panic(err)
	}
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		for _, task := range job.GetAllPodsMap() {
			state := contractcheck.TaskState{UID: string(task.UID), JobUID: string(job.UID), Status: fmt.Sprint(int(task.Status))}
			if pod_status.IsActiveAllocatedStatus(task.Status) {
				state.Location.Node = task.NodeName
				state.Running = task.Status != pod_status.Pipelined
				state.Active = true
				for _, group := range task.FractionalGpuGroups {
					state.Location.Devices = append(state.Location.Devices, "fractional:"+identityJSON(group))
				}
				for name, claim := range task.ResourceClaimInfo {
					state.Location.Devices = append(state.Location.Devices, "claim:"+name+":"+identityJSON(claim))
				}
				if task.ExtendedResourceClaim != nil {
					state.Location.Devices = append(state.Location.Devices, "extended:"+identityJSON(task.ExtendedResourceClaim))
				}
				for _, zone := range task.NUMAPlacement.Zones {
					state.Location.NUMA = append(state.Location.NUMA, "zone:"+identityJSON(zone))
				}
				for _, group := range task.NUMAPlacement.MemoryGroups {
					state.Location.NUMA = append(state.Location.NUMA, "memory:"+identityJSON(group))
				}
				sort.Strings(state.Location.Devices)
				sort.Strings(state.Location.NUMA)
			}
			snapshot.Tasks = append(snapshot.Tasks, state)
		}
	}
	sort.Slice(snapshot.Tasks, func(i, j int) bool { return snapshot.Tasks[i].UID < snapshot.Tasks[j].UID })
	return snapshot
}

func Evictions(before, after contractcheck.Snapshot) []string {
	final := map[string]contractcheck.TaskState{}
	for _, task := range after.Tasks {
		final[task.UID] = task
	}
	var effects []string
	for _, task := range before.Tasks {
		if task.Running && (!final[task.UID].Running || !reflect.DeepEqual(task.Location, final[task.UID].Location)) {
			effects = append(effects, task.UID)
		}
	}
	sort.Strings(effects)
	return effects
}

// ReclaimQueue mirrors reclaim's retained candidate filter and queue options;
// resize limits victims to jobs with an active task on the target node.
func ReclaimQueue(ssn *framework.Session, job *podgroup_info.PodGroupInfo, resizeNode string) solvers.GenerateVictimsQueue {
	return utils.NewCachedVictimsQueueGenerator(ssn, func() map[common_info.PodGroupID]*podgroup_info.PodGroupInfo {
		jobs := map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{}
		for uid, victim := range ssn.ClusterInfo.PodGroupInfos {
			if victim.Queue == job.Queue || !ssn.ReclaimVictimFilter(job, victim) {
				continue
			}
			if resizeNode != "" && !deferredresize.HasActiveAllocatedTaskOnNode(victim, resizeNode) {
				continue
			}
			jobs[uid] = victim
		}
		return jobs
	}, utils.JobsOrderInitOptions{FilterNonPreemptible: true, FilterNonActiveAllocated: true})
}

// validateFinalCapacity checks eventual accounting after releasing pods depart.
// Specialized retained simulation/predicate tests still own device/storage fit.
func validateFinalCapacity(ssn *framework.Session) error {
	for name, node := range ssn.ClusterInfo.Nodes {
		for index, idle := range node.IdleVector {
			if idle+node.ReleasingVector.Get(index) < -1e-7 {
				return fmt.Errorf("negative eventual capacity on node %s resource %s", name, node.VectorMap.ResourceAt(index))
			}
		}
	}
	return nil
}

// Zero-valued sparse map entries have the same accounting meaning as absence;
// Add/Discard can leave tombstones for speculative GPU group identities.
func canonicalSharing(node *node_info.NodeInfo) *node_info.GpuSharingNodeInfo {
	result := node.GpuSharingNodeInfo.Clone()
	for _, values := range []map[string]int64{result.UsedSharedGPUsMemory, result.ReleasingSharedGPUsMemory, result.AllocatedSharedGPUsMemory} {
		for key, value := range values {
			if value == 0 {
				delete(values, key)
			}
		}
	}
	for key, value := range result.DRASharedDeviceRefCount {
		if value == 0 {
			delete(result.DRASharedDeviceRefCount, key)
		}
	}
	for key, value := range result.ReleasingSharedGPUs {
		if !value {
			delete(result.ReleasingSharedGPUs, key)
		}
	}
	return result
}

func identityJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func gpuRequirement(value resource_info.GpuResourceRequirement) any {
	return map[string]any{"devices": value.GetNumOfGpuDevices(), "portion": value.GpuFractionalPortion(), "memory": value.GpuMemory(), "mig": value.MigResources(), "dra": value.DraGpuCounts()}
}

// PendingScratch retains diagnostics excluded from scheduling-state equality.
// These fields are overwritten before allocation and charge no node while the
// task remains Pending without a node; claims and virtual status are not scratch.
func PendingScratch(ssn *framework.Session) []byte {
	result := map[string]any{}
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		for uid, task := range job.GetAllPodsMap() {
			if task.Status == pod_status.Pending {
				result[string(uid)] = map[string]any{"accepted": task.AcceptedResourceVector, "acceptedGPU": gpuRequirement(task.AcceptedGpuRequirement), "groups": task.FractionalGpuGroups, "numa": task.NUMAPlacement}
			}
		}
	}
	data, err := json.Marshal(result)
	if err != nil {
		panic(err)
	}
	return data
}

func hierarchy(group *subgroup_info.SubGroupSet) any {
	if group == nil {
		return nil
	}
	children := map[string]any{}
	podsets := map[string]any{}
	for _, child := range group.GetDirectSubgroupsSets() {
		children[child.GetName()] = hierarchy(child)
	}
	for _, podset := range group.GetDirectPodSets() {
		tasks := make([]string, 0, len(podset.GetPodInfos()))
		for uid := range podset.GetPodInfos() {
			tasks = append(tasks, string(uid))
		}
		sort.Strings(tasks)
		podsets[podset.GetName()] = map[string]any{"minimum": podset.GetMinAvailable(), "topology": podset.GetTopologyConstraint(), "tasks": tasks}
	}
	return map[string]any{"name": group.GetName(), "minimum": group.GetMinSubGroup(), "topology": group.GetTopologyConstraint(), "children": children, "podsets": podsets}
}
