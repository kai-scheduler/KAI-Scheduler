// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solver_comparison

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

// Reconstruction captures trusted preattempt descriptors, independently of any
// ScenarioInfo supplied by a solver. BeginJob must precede speculative mutation.
// Keep the policy's existing OnJobSolutionStart baseline: resetting it after
// simulation would subtract victims twice and charge admission twice.
type Reconstruction struct {
	session   *framework.Session
	preemptor *podgroup_info.PodGroupInfo
	jobs      map[common_info.PodGroupID]*podgroup_info.PodGroupInfo
	effects   map[common_info.PodID]string
	eligible  map[common_info.PodGroupID]bool
	protected map[common_info.PodID]bool
}

// BeginJob accepts the trusted caller's selected job/batch or resize stand-in.
// Identity and policy metadata come from the session, never the candidate.
func BeginJob(ssn *framework.Session, trustedPreemptor *podgroup_info.PodGroupInfo) (*Reconstruction, error) {
	if ssn == nil || trustedPreemptor == nil {
		return nil, fmt.Errorf("session and trusted preemptor required")
	}
	original := ssn.ClusterInfo.PodGroupInfos[trustedPreemptor.UID]
	if original == nil {
		return nil, fmt.Errorf("unknown trusted preemptor %q", trustedPreemptor.UID)
	}
	r := &Reconstruction{session: ssn, jobs: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{}, effects: map[common_info.PodID]string{}, eligible: map[common_info.PodGroupID]bool{}, protected: map[common_info.PodID]bool{}}
	for id, job := range ssn.ClusterInfo.PodGroupInfos {
		r.jobs[id] = freezeJob(job, nil)
		for uid, task := range job.GetAllPodsMap() {
			r.effects[uid] = effectIdentity(task)
		}
	}
	var tasks []*pod_info.PodInfo
	resize := false
	for uid, selected := range trustedPreemptor.GetAllPodsMap() {
		task := original.GetAllPodsMap()[uid]
		if task == nil {
			return nil, fmt.Errorf("trusted preemptor contains unknown task %q", uid)
		}
		if selected.IsResizeStandIn {
			if !pod_info.IsDeferredResizeTask(task) {
				return nil, fmt.Errorf("task %q is not a deferred resize", uid)
			}
			task = pod_info.NewResizeStandIn(task)
			resize = true
		}
		tasks = append(tasks, task)
	}
	if !resize {
		// Select on a detached preattempt clone with the admission mode, then
		// remove all unselected pending tasks. Partial policy selection must
		// never pick a different (possibly unready) child from the full job.
		selection := freezeJob(original, tasks)
		tasks = append(selection.GetAllAllocatedPods(), podgroup_info.GetTasksToAllocate(selection,
			ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.SimulatedTaskAllocation)...)
	}
	if len(tasks) == 0 {
		return nil, fmt.Errorf("trusted preemptor has no tasks")
	}
	r.preemptor = freezeJob(original, tasks)
	resizeNode := ""
	for _, task := range tasks {
		if task.IsResizeStandIn {
			resizeNode = task.NodeName
		}
	}
	queue := ReclaimQueue(ssn, r.preemptor, resizeNode)()
	for !queue.IsEmpty() {
		r.eligible[queue.PopNextJob().UID] = true
	}
	for _, job := range r.jobs {
		if job.IsSemiPreemptibleJob() {
			for uid := range podgroup_info.GetCoreTasks(job, ssn.TaskOrderFn) {
				r.protected[uid] = true
			}
		}
	}
	return r, nil
}

type reconstructedScenario struct {
	preemptor *podgroup_info.PodGroupInfo
	victims   map[common_info.PodGroupID]*api.VictimInfo
}

func (s *reconstructedScenario) GetPreemptor() *podgroup_info.PodGroupInfo { return s.preemptor }
func (s *reconstructedScenario) GetVictims() map[common_info.PodGroupID]*api.VictimInfo {
	return s.victims
}

// Scenario derives victims from observed effects, including restored reservations
// and claim/device/NUMA changes. Fully undone changes disappear. Original full job
// descriptors preserve subgroup core classification and minimum-runtime policy.
// Each call returns fresh descriptors so validator caches cannot affect later calls.
func (r *Reconstruction) Scenario() (api.ScenarioInfo, error) {
	s := &reconstructedScenario{preemptor: freezeJob(r.preemptor, nil), victims: map[common_info.PodGroupID]*api.VictimInfo{}}
	for id, before := range r.jobs {
		after := r.session.ClusterInfo.PodGroupInfos[id]
		if after == nil {
			return nil, fmt.Errorf("job %q removed during simulation", id)
		}
		for uid, original := range before.GetAllPodsMap() {
			current := after.GetAllPodsMap()[uid]
			if current == nil || current.Job != id || current.UID != uid {
				return nil, fmt.Errorf("task %q removed or changed identity", uid)
			}
			if id == r.preemptor.UID || !pod_status.IsActiveAllocatedStatus(original.Status) || r.effects[uid] == effectIdentity(current) {
				continue
			}
			victim := s.victims[id]
			if victim == nil {
				victim = &api.VictimInfo{Job: freezeJob(before, nil)}
				s.victims[id] = victim
			}
			// Keep immutable requests and full original job policy metadata,
			// but overlay actual final allocation. A GPU-memory reservation
			// restored on a different node can have a different accepted quota.
			task := victim.Job.GetAllPodsMap()[uid].Clone()
			task.Status = current.Status
			task.NodeName = current.NodeName
			task.AcceptedResourceVector = current.AcceptedResourceVector.Clone()
			task.AcceptedGpuRequirement = *current.AcceptedGpuRequirement.Clone()
			task.ResourceReceivedType = current.ResourceReceivedType
			task.IsVirtualStatus = current.IsVirtualStatus
			task.NUMAPlacement = current.NUMAPlacement.Clone()
			task.FractionalGpuGroups = slices.Clone(current.FractionalGpuGroups)
			deepCopy(&task.FractionalGpuGroups)
			task.ResourceClaimInfo = current.ResourceClaimInfo.Clone()
			task.ExtendedResourceClaim = clonePointer(current.ExtendedResourceClaim)
			deepCopy(&task.ExtendedResourceClaim)
			victim.Tasks = append(victim.Tasks, task)
		}
	}
	return s, nil
}

// ValidateFinal does not consume callback arguments or callback acceptance. The
// retained validator must still use the preattempt policy/quota baseline.
func (r *Reconstruction) ValidateFinal(validator api.ScenarioValidatorFn) error {
	if validator == nil {
		return fmt.Errorf("retained scenario validator required")
	}
	scenario, err := r.Scenario()
	if err != nil {
		return err
	}
	for id, before := range r.jobs {
		if id == r.preemptor.UID {
			continue
		}
		for uid, original := range before.GetAllPodsMap() {
			current := r.session.ClusterInfo.PodGroupInfos[id].GetAllPodsMap()[uid]
			if r.effects[uid] == effectIdentity(current) {
				continue
			}
			if !pod_status.IsActiveAllocatedStatus(original.Status) || !r.eligible[id] || r.protected[uid] {
				return fmt.Errorf("independently reconstructed final effects rejected: task %q was not an eligible reclaim victim", uid)
			}
		}
	}
	if !validator(scenario) {
		return fmt.Errorf("independently reconstructed final effects rejected by retained policy")
	}
	return nil
}

func freezeJob(job *podgroup_info.PodGroupInfo, tasks []*pod_info.PodInfo) *podgroup_info.PodGroupInfo {
	if tasks == nil {
		for _, task := range job.GetAllPodsMap() {
			tasks = append(tasks, task)
		}
	}
	copy := job.CloneWithTasks(tasks)
	detachSubgroupMetadata(copy.RootSubGroupSet)
	// CloneWithTasks omits timestamps needed by minimum-runtime protection.
	copy.NamespacedName = job.NamespacedName
	copy.CorePodNames = slices.Clone(job.CorePodNames)
	copy.LastStartTimestamp = clonePointer(job.LastStartTimestamp)
	copy.LastEvictionTimestamp = clonePointer(job.LastEvictionTimestamp)
	copy.PodGroup = job.PodGroup.DeepCopy()
	for _, task := range copy.GetAllPodsMap() {
		task.Pod = task.Pod.DeepCopy()
		task.ResReqVector = task.ResReqVector.Clone()
		task.GpuRequirement = *task.GpuRequirement.Clone()
		// PodInfo.Clone shares device slices and extended claim allocation.
		deepCopy(&task.FractionalGpuGroups)
		deepCopy(&task.ExtendedResourceClaim)
	}
	return copy
}

// Scheduler clones may share immutable configuration pointers. A comparison
// reference must remain immutable even when a candidate edits those pointers.
func detachSubgroupMetadata(group *subgroup_info.SubGroupSet) {
	if group == nil {
		return
	}
	parent := group.GetParent()
	metadata := subgroup_info.NewSubGroupSet(group.GetName(), clonePointer(group.GetTopologyConstraint())).SubGroupInfo
	metadata.SetParent(parent)
	group.SubGroupInfo = metadata
	group.SetMinSubGroup(clonePointer(group.GetMinSubGroup()))
	for _, podset := range group.GetDirectPodSets() {
		metadata := subgroup_info.NewPodSet(podset.GetName(), podset.GetMinAvailable(), clonePointer(podset.GetTopologyConstraint())).SubGroupInfo
		metadata.SetParent(group)
		podset.SubGroupInfo = metadata
	}
	for _, child := range group.GetDirectSubgroupsSets() {
		detachSubgroupMetadata(child)
	}
}

func clonePointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func deepCopy[T any](value *T) {
	data, err := json.Marshal(*value)
	if err != nil {
		panic(err)
	}
	var copy T
	if err := json.Unmarshal(data, &copy); err != nil {
		panic(err)
	}
	*value = copy
}

func effectIdentity(task *pod_info.PodInfo) string {
	devices := make([]string, 0, len(task.FractionalGpuGroups))
	for _, group := range task.FractionalGpuGroups {
		data, err := json.Marshal(group)
		if err != nil {
			panic(err)
		}
		devices = append(devices, string(data))
	}
	sort.Strings(devices)
	// Pending/Released task placements are still retained in the identity:
	// status transitions alone distinguish a real eviction from an undo.
	state := []any{task.Status, task.NodeName, devices, task.NUMAPlacement, task.ResourceClaimInfo, task.ExtendedResourceClaim, task.GetAllStorageClaims()}
	data, err := json.Marshal(state)
	if err != nil {
		panic(err)
	}
	return string(data)
}
