// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solver_comparison_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/solver_comparison"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func reconstructionFixture(t *testing.T, victimQuota ...float64) (*framework.Session, *podgroup_info.PodGroupInfo, *podgroup_info.PodGroupInfo, *pod_info.PodInfo) {
	t.Helper()
	test_utils.InitTestingInfrastructure()
	quota := 0.1
	if len(victimQuota) > 0 {
		quota = victimQuota[0]
	}
	ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
		Nodes:  map[string]nodes_fake.TestNodeBasic{"n": {GPUs: 1}},
		Queues: []test_utils.TestQueueBasic{{Name: "pending-q", DeservedGPUs: 1}, {Name: "victim-q", DeservedGPUs: quota}},
		Jobs: []*jobs_fake.TestJobBasic{
			{Name: "pending", QueueName: "pending-q", RequiredGPUsPerTask: 1, Priority: 100, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}},
			{Name: "victim", QueueName: "victim-q", RequiredGPUsPerTask: 1, Priority: 100, Preemptibility: enginev2alpha2.Preemptible, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "n"}}},
		},
	}, gomock.NewController(t))
	var pending, victim *podgroup_info.PodGroupInfo
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		if job.Name == "pending" {
			pending = job
		} else {
			victim = job
		}
	}
	var task *pod_info.PodInfo
	for _, item := range victim.GetAllPodsMap() {
		task = item
	}
	return ssn, pending, victim, task
}

func TestReconstructFinalEffectsAndFrozenDescriptors(t *testing.T) {
	for _, change := range []string{"unchanged", "undone", "evicted", "restored pipeline", "node", "device", "NUMA", "claim"} {
		t.Run(change, func(t *testing.T) {
			ssn, pending, victim, task := reconstructionFixture(t)
			started := time.Now()
			victim.LastStartTimestamp = &started
			victim.CorePodNames = []string{task.Name}
			capture, err := solver_comparison.BeginJob(ssn, pending)
			require.NoError(t, err)
			switch change {
			case "undone":
				require.NoError(t, victim.UpdateTaskStatus(task, pod_status.Releasing))
				require.NoError(t, victim.UpdateTaskStatus(task, pod_status.Running))
			case "evicted":
				require.NoError(t, victim.UpdateTaskStatus(task, pod_status.Releasing))
			case "restored pipeline":
				require.NoError(t, victim.UpdateTaskStatus(task, pod_status.Pipelined))
			case "node":
				task.NodeName = "other"
			case "device":
				task.SetGPUGroupIDs([]string{"other-device"})
			case "NUMA":
				task.NUMAPlacement = pod_info.NUMAPlacement{Zones: []pod_info.ZonePlacement{{ZoneIndex: 1, Amount: v1.ResourceList{v1.ResourceCPU: resource.MustParse("1")}}}}
			case "claim":
				task.ResourceClaimInfo = nil
				task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{UID: "new-claim"}
			}
			pending.Queue = "fabricated-q"
			victim.LastStartTimestamp = nil
			victim.CorePodNames[0] = "mutated"
			scenario, err := capture.Scenario()
			require.NoError(t, err)
			require.Equal(t, common_info.QueueID("pending-q"), scenario.GetPreemptor().Queue)
			demand := podgroup_info.GetTasksToAllocateInitResourceVector(scenario.GetPreemptor(), ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.PartialTaskAllocation, nil)
			require.Equal(t, float64(1), demand.Get(resource_info.GPUIndex), "final placement must not erase frozen preattempt demand")
			if change == "unchanged" || change == "undone" {
				require.Empty(t, scenario.GetVictims())
				return
			}
			got := scenario.GetVictims()[victim.UID]
			require.NotNil(t, got)
			require.Equal(t, &started, got.Job.LastStartTimestamp)
			require.Equal(t, []string{task.Name}, got.Job.CorePodNames)
			require.Equal(t, pod_status.Running, got.Job.GetAllPodsMap()[task.UID].Status)
			require.Len(t, got.Tasks, 1)
			require.Equal(t, task.Status, got.Tasks[0].Status, "consolidating reclaim needs actual restored status")
			require.Equal(t, float64(1), got.Tasks[0].AcceptedResourceVector.Get(resource_info.GPUIndex))
			got.Job.Queue = "tampered"
			again, err := capture.Scenario()
			require.NoError(t, err)
			require.Equal(t, common_info.QueueID("victim-q"), again.GetVictims()[victim.UID].Job.Queue)
		})
	}
}

// A candidate can supply arbitrary callback descriptors. Final validation never
// reads them: even an accepted fabricated callback cannot authorize invalid effects.
func TestReconstructIgnoresAcceptedCandidateScenario(t *testing.T) {
	for _, forged := range []string{"valid", "omitted victims", "fabricated victims", "wrong preemptor", "resize descriptor"} {
		t.Run(forged, func(t *testing.T) {
			ssn, pending, victim, task := reconstructionFixture(t)
			capture, err := solver_comparison.BeginJob(ssn, pending)
			require.NoError(t, err)
			require.NoError(t, victim.UpdateTaskStatus(task, pod_status.Releasing))
			candidate := &candidateScenario{preemptor: pending, victims: map[common_info.PodGroupID]*api.VictimInfo{victim.UID: {Job: victim, Tasks: []*pod_info.PodInfo{task}}}}
			switch forged {
			case "omitted victims":
				candidate.victims = nil
			case "fabricated victims":
				candidate.victims = map[common_info.PodGroupID]*api.VictimInfo{"invented": {Job: pending}}
			case "wrong preemptor":
				candidate.preemptor = victim
			case "resize descriptor":
				for _, pod := range pending.GetAllPodsMap() {
					candidate.preemptor = pending.CloneWithTasks([]*pod_info.PodInfo{pod_info.NewResizeStandIn(pod)})
				}
			}
			accepted := func(api.ScenarioInfo) bool { return true }
			require.True(t, accepted(candidate), "candidate callback can be accepted independently of its truth")
			checker := func(actual api.ScenarioInfo) bool {
				if actual.GetPreemptor().UID != pending.UID {
					return false
				}
				pods := actual.GetPreemptor().GetAllPodsMap()
				for _, pod := range pods {
					if pod.IsResizeStandIn || pod.Status != pod_status.Pending {
						return false
					}
				}
				got := actual.GetVictims()[victim.UID]
				return len(actual.GetVictims()) == 1 && got != nil && len(got.Tasks) == 1 && got.Tasks[0].UID == task.UID
			}
			require.NoError(t, capture.ValidateFinal(checker))
			require.ErrorContains(t, capture.ValidateFinal(func(api.ScenarioInfo) bool { return false }), "final effects rejected")
		})
	}
}

type candidateScenario struct {
	preemptor *podgroup_info.PodGroupInfo
	victims   map[common_info.PodGroupID]*api.VictimInfo
}

func (s *candidateScenario) GetPreemptor() *podgroup_info.PodGroupInfo              { return s.preemptor }
func (s *candidateScenario) GetVictims() map[common_info.PodGroupID]*api.VictimInfo { return s.victims }

func TestReconstructRetainedQuotaBaselineAndDemand(t *testing.T) {
	ssn, pending, victim, task := reconstructionFixture(t)
	capture, err := solver_comparison.BeginJob(ssn, pending)
	require.NoError(t, err)
	ssn.OnJobSolutionStart()
	require.NoError(t, victim.UpdateTaskStatus(task, pod_status.Releasing))
	for _, pod := range pending.GetAllPodsMap() {
		require.NoError(t, pending.UpdateTaskStatus(pod, pod_status.Pipelined))
	}
	require.NoError(t, capture.ValidateFinal(ssn.ReclaimScenarioValidatorFn))
}

func TestReconstructRejectsActualIllegalEffectsDespiteAcceptedDescriptors(t *testing.T) {
	for _, lie := range []string{"omitted victims", "fabricated victims", "wrong preemptor", "resize descriptor"} {
		t.Run(lie, func(t *testing.T) {
			ssn, pending, victim, task := reconstructionFixture(t, 1)
			capture, err := solver_comparison.BeginJob(ssn, pending)
			require.NoError(t, err)
			ssn.OnJobSolutionStart()
			require.NoError(t, victim.UpdateTaskStatus(task, pod_status.Releasing))
			for _, pod := range pending.GetAllPodsMap() {
				require.NoError(t, pending.UpdateTaskStatus(pod, pod_status.Pipelined))
			}
			candidate := &candidateScenario{preemptor: pending.Clone()}
			switch lie {
			case "fabricated victims":
				candidate.victims = map[common_info.PodGroupID]*api.VictimInfo{"invented": {Job: pending.Clone()}}
			case "wrong preemptor":
				candidate.preemptor.UID = "fabricated-preemptor"
			case "resize descriptor":
				for _, pod := range pending.GetAllPodsMap() {
					candidate.preemptor = pending.CloneWithTasks([]*pod_info.PodInfo{pod_info.NewResizeStandIn(pod)})
				}
			}
			require.True(t, ssn.ReclaimScenarioValidatorFn(candidate), "supplied descriptor hides reclaim of an in-quota queue")
			actual, err := capture.Scenario()
			require.NoError(t, err)
			require.False(t, ssn.ReclaimScenarioValidatorFn(actual), "the SAME retained validator rejects the reconstructed actual effects")
			require.ErrorContains(t, capture.ValidateFinal(ssn.ReclaimScenarioValidatorFn), "final effects rejected")
		})
	}
}

func TestReconstructFreezesExactReadyAdmissionBatch(t *testing.T) {
	ssn, pending, _, _ := reconstructionFixture(t)
	original := podgroup_info.NewPodGroupInfoWithVectorMap(pending.UID, pending.VectorMap)
	original.PodGroup = pending.PodGroup.DeepCopy()
	original.Queue = pending.Queue
	root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	one := int32(1)
	root.SetMinSubGroup(&one)
	root.AddPodSet(subgroup_info.NewPodSet("a-unready", 2, nil))
	root.AddPodSet(subgroup_info.NewPodSet("b-ready", 1, nil))
	original.RootSubGroupSet = root
	original.PodSets = root.GetDescendantPodSets()
	for _, template := range pending.GetAllPodsMap() {
		for _, name := range []string{"a-unready", "b-ready"} {
			pod := template.Clone()
			pod.UID = common_info.PodID(name)
			pod.SubGroupName = name
			pod.Name = name
			pod.Pod = pod.Pod.DeepCopy()
			pod.Pod.Name = name
			original.AddTaskInfo(pod)
		}
	}
	ssn.ClusterInfo.PodGroupInfos[original.UID] = original
	ssn.SubGroupOrderFns = []common_info.CompareFn{func(a, b interface{}) int {
		return strings.Compare(a.(subgroup_info.SubGroupMember).GetName(), b.(subgroup_info.SubGroupMember).GetName())
	}}
	// Partial mode alone chooses a-unready. The trusted admission batch is b-ready.
	partial := podgroup_info.GetTasksToAllocate(original.Clone(), ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.PartialTaskAllocation)
	require.Equal(t, "a-unready", partial[0].Name)
	capture, err := solver_comparison.BeginJob(ssn, original)
	require.NoError(t, err)
	scenario, err := capture.Scenario()
	require.NoError(t, err)
	selected := scenario.GetPreemptor().GetAllPodsMap()
	require.Len(t, selected, 1)
	require.NotNil(t, selected["b-ready"])
	demand := podgroup_info.GetTasksToAllocateInitResourceVector(scenario.GetPreemptor(), ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.PartialTaskAllocation, nil)
	require.Equal(t, float64(1), demand.Get(resource_info.GPUIndex))
}

func TestReconstructDetachesSubgroupMinimumPointers(t *testing.T) {
	ssn, pending, _, _ := reconstructionFixture(t)
	one := int32(1)
	pending.RootSubGroupSet.SetMinSubGroup(&one)
	capture, err := solver_comparison.BeginJob(ssn, pending)
	require.NoError(t, err)
	*pending.RootSubGroupSet.GetMinSubGroup() = 0
	first, err := capture.Scenario()
	require.NoError(t, err)
	require.EqualValues(t, 1, *first.GetPreemptor().RootSubGroupSet.GetMinSubGroup())
	*first.GetPreemptor().RootSubGroupSet.GetMinSubGroup() = 0
	second, err := capture.Scenario()
	require.NoError(t, err)
	require.EqualValues(t, 1, *second.GetPreemptor().RootSubGroupSet.GetMinSubGroup(), "returned descriptors cannot corrupt the frozen reference")
}

func TestReconstructChecksInitialVictimEligibility(t *testing.T) {
	for _, kind := range []string{"non-preemptible", "semi-preemptible core", "minimum runtime"} {
		t.Run(kind, func(t *testing.T) {
			ssn, pending, victim, task := reconstructionFixture(t)
			switch kind {
			case "non-preemptible":
				victim.Preemptibility = enginev2alpha2.NonPreemptible
			case "semi-preemptible core":
				victim.Preemptibility = enginev2alpha2.SemiPreemptible
			case "minimum runtime":
				duration := metav1.Duration{Duration: time.Hour}
				ssn.ClusterInfo.Queues[victim.Queue].ReclaimMinRuntime = &duration
				started := time.Now()
				victim.LastStartTimestamp = &started
				require.False(t, ssn.ReclaimVictimFilter(pending, victim), "actual minimum-runtime filter protects this nonelastic job")
			}
			capture, err := solver_comparison.BeginJob(ssn, pending)
			require.NoError(t, err)
			ssn.OnJobSolutionStart()
			require.NoError(t, victim.UpdateTaskStatus(task, pod_status.Releasing))
			actual, err := capture.Scenario()
			require.NoError(t, err)
			require.True(t, ssn.ReclaimScenarioValidatorFn(actual), "scenario quota checks alone do not authorize the victim")
			require.ErrorContains(t, capture.ValidateFinal(ssn.ReclaimScenarioValidatorFn), "not an eligible reclaim victim")
		})
	}
}

func TestReconstructUsesDestinationAcceptedResourcesForRestoredVictim(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
		Nodes:  map[string]nodes_fake.TestNodeBasic{"small": {GPUs: 1, GPUMemory: 100}, "large": {GPUs: 1, GPUMemory: 200}},
		Queues: []test_utils.TestQueueBasic{{Name: "pending-q", DeservedGPUs: 1}, {Name: "victim-q", DeservedGPUs: 0.1}},
		Jobs: []*jobs_fake.TestJobBasic{
			{Name: "pending", QueueName: "pending-q", RequiredGPUsPerTask: 1, Priority: 100, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}},
			{Name: "victim", QueueName: "victim-q", RequiredGpuMemory: 50, Priority: 100, Preemptibility: enginev2alpha2.Preemptible, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "small", GPUGroups: []string{"old-group"}}}},
		},
	}, gomock.NewController(t))
	pending := ssn.ClusterInfo.PodGroupInfos["pending"]
	victim := ssn.ClusterInfo.PodGroupInfos["victim"]
	var task *pod_info.PodInfo
	for _, pod := range victim.GetAllPodsMap() {
		task = pod
	}
	capture, err := solver_comparison.BeginJob(ssn, pending)
	require.NoError(t, err)
	oldQuota := task.AcceptedResourceVector.Get(resource_info.GPUIndex)
	// Exercise the retained destination-node accounting, rather than assigning
	// a synthetic accepted vector in the expected certificate.
	require.NoError(t, ssn.ClusterInfo.Nodes["small"].RemoveTask(task))
	require.NoError(t, victim.UpdateTaskStatus(task, pod_status.Pipelined))
	task.NodeName = "large"
	task.SetGPUGroupIDs([]string{"new-group"})
	require.NoError(t, ssn.ClusterInfo.Nodes["large"].AddTask(task))
	newQuota := task.AcceptedResourceVector.Get(resource_info.GPUIndex)
	require.NotEqual(t, oldQuota, newQuota)
	actual, err := capture.Scenario()
	require.NoError(t, err)
	reconstructed := actual.GetVictims()[victim.UID]
	require.Len(t, reconstructed.Tasks, 1)
	require.Equal(t, newQuota, reconstructed.Tasks[0].AcceptedResourceVector.Get(resource_info.GPUIndex))
	require.Equal(t, task.AcceptedGpuRequirement.GetGpusQuota(), reconstructed.Tasks[0].AcceptedGpuRequirement.GetGpusQuota())
	require.Equal(t, oldQuota, reconstructed.Job.GetAllPodsMap()[task.UID].AcceptedResourceVector.Get(resource_info.GPUIndex), "original full-job metadata remains frozen")
}
