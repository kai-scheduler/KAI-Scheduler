// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/multinodegang"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/nodeassignment"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	commonconstants "github.com/kai-scheduler/api/constants"
)

func assignedReclaimSession(tb testing.TB, nodes, ownedNodes, gpusPerTask int, enable bool) *framework.Session {
	tb.Helper()
	params := largeJobReclaimParams{
		TopologyName: "assigned-node reclaim", PendingJobName: "assigned-pending", NumNodes: nodes, GPUsPerNode: 8,
		NumRunningJobs: nodes * 8, RunningJobGPUsPerTask: 1, PendingJobGPUsPerTask: float64(gpusPerTask), PendingJobTasks: 2,
		Queue0DeservedGPUs: nodes*8 - 16, Queue1DeservedGPUs: 16,
		NumberOfCacheBinds: 2, NumberOfCacheEvictions: 2 * gpusPerTask, NumberOfPipelineActions: 2,
	}
	ssn := test_utils.BuildSession(buildLargeJobReclaimTopology(params), gomock.NewController(tb))
	for i := range ownedNodes {
		name := fmt.Sprintf("node%d", i)
		ssn.ClusterInfo.Nodes[name].Node.Labels = map[string]string{nodeassignment.DefaultLabelKey: "queue-1"}
	}
	p := nodeassignment.New(nil)
	p.OnSessionOpen(ssn)
	if enable {
		general := ssn.ScenarioGeneratorRegistrations
		ssn.ScenarioGeneratorRegistrations = nil
		multinodegang.NewAssigned(nil).OnSessionOpen(ssn)
		ssn.ScenarioGeneratorRegistrations = append(ssn.ScenarioGeneratorRegistrations, general...)
	}
	// Both portfolios use identical overall budgets.
	ssn.Config.ScenarioSearchBudgets.MaxJobSearchDuration = &metav1.Duration{Duration: 5 * time.Second}
	ssn.Config.ScenarioSearchBudgets.MaxGeneratorSearchDuration = map[string]metav1.Duration{
		commonconstants.GeneratorNodeLocalGreedy: {Duration: 2 * time.Second},
		commonconstants.GeneratorMultiNodeGang:   {Duration: 2 * time.Second},
	}
	if enable {
		ssn.Config.ScenarioSearchBudgets.MaxGeneratorSearchDuration[multinodegang.AssignedGeneratorName] = metav1.Duration{Duration: time.Second}
	}
	require.NoError(tb, ssn.ValidateScenarioGeneratorBudgetKeys())
	return ssn
}

func TestAssignedNodesReclaimActionCommits(t *testing.T) {
	defer gock.Off()
	ssn := assignedReclaimSession(t, 4, 2, 8, true)
	filtered := 0
	ssn.AddReclaimVictimFilterFn(func(_, job *podgroup_info.PodGroupInfo) bool {
		filtered++
		for _, task := range job.GetAllPodsMap() {
			require.Contains(t, []string{"node0", "node1"}, task.NodeName)
		}
		return true
	})
	reclaim.New().Execute(ssn)
	require.Equal(t, 16, filtered, "candidate discovery should run once across all probes")
	job := ssn.ClusterInfo.PodGroupInfos[common_info.PodGroupID("assigned-pending")]
	require.Empty(t, job.PodStatusIndex[pod_status.Pending])
	require.Len(t, job.PodStatusIndex[pod_status.Pipelined], 2)
	released := 0
	for _, victim := range ssn.ClusterInfo.PodGroupInfos {
		for _, task := range victim.PodStatusIndex[pod_status.Releasing] {
			released++
			require.Contains(t, []string{"node0", "node1"}, task.NodeName)
		}
	}
	require.Equal(t, 16, released)
}

func TestAssignedNodesReclaimElasticVictim(t *testing.T) {
	defer gock.Off()
	test_utils.InitTestingInfrastructure()
	for _, tc := range []struct {
		name         string
		minAvailable int32
		wantReleased []string
	}{
		{"skip unnecessary earlier batch", 1, []string{"b"}},
		{"include pods left below the gang minimum", 2, []string{"a", "b", "c"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assigned := map[string]string{nodeassignment.DefaultLabelKey: "queue-1"}
			ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
				Name: tc.name,
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"a": {GPUs: 1, Labels: assigned},
					"b": {GPUs: 8, Labels: assigned},
					"c": {GPUs: 8},
				},
				Queues: []test_utils.TestQueueBasic{{Name: "queue-0"}, {Name: "queue-1", DeservedGPUs: 8}},
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name: "victim", QueueName: "queue-0", Priority: constants.PriorityTrainNumber,
						RequiredGPUsPerTask: 8, RootSubGroupSet: jobs_fake.DefaultSubGroup(tc.minAvailable),
						// The first eviction candidate on a cannot free enough GPUs for the pending pod.
						Tasks: []*tasks_fake.TestTaskBasic{
							{NodeName: "a", State: pod_status.Running, Priority: ptr.To(1), RequiredGPUs: ptr.To(int64(1))},
							{NodeName: "b", State: pod_status.Running, Priority: ptr.To(2)},
							{NodeName: "c", State: pod_status.Running, Priority: ptr.To(3)},
						},
					},
					{
						Name: "pending", QueueName: "queue-1", Priority: constants.PriorityTrainNumber,
						RequiredGPUsPerTask: 8, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
					},
				},
				Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
					NumberOfCacheEvictions: 3, NumberOfPipelineActions: 1,
				}},
			}, gomock.NewController(t))
			nodeassignment.New(nil).OnSessionOpen(ssn)
			ssn.ScenarioGeneratorRegistrations = nil
			multinodegang.NewAssigned(nil).OnSessionOpen(ssn)

			reclaim.New().Execute(ssn)

			require.Len(t, ssn.ClusterInfo.PodGroupInfos["pending"].PodStatusIndex[pod_status.Pipelined], 1)
			victim := ssn.ClusterInfo.PodGroupInfos["victim"]
			var released []string
			for _, task := range victim.PodStatusIndex[pod_status.Releasing] {
				released = append(released, task.NodeName)
			}
			require.ElementsMatch(t, tc.wantReleased, released)
			require.Len(t, victim.PodStatusIndex[pod_status.Running], 3-len(tc.wantReleased))
		})
	}
}

func TestAssignedNodesReclaimFallsBackWhenOwnedCapacityIsInsufficient(t *testing.T) {
	defer gock.Off()
	ssn := assignedReclaimSession(t, 4, 1, 8, true)
	reclaim.New().Execute(ssn)
	job := ssn.ClusterInfo.PodGroupInfos["assigned-pending"]
	require.Len(t, job.PodStatusIndex[pod_status.Pipelined], 2)
}

func TestAssignedNodesReclaimRespectsVictimFilter(t *testing.T) {
	defer gock.Off()
	ssn := assignedReclaimSession(t, 4, 2, 8, true)
	ssn.AddReclaimVictimFilterFn(func(_, job *podgroup_info.PodGroupInfo) bool {
		for _, task := range job.GetAllPodsMap() {
			if task.NodeName == "node0" {
				return false
			}
		}
		return true
	})
	reclaim.New().Execute(ssn)
	require.Len(t, ssn.ClusterInfo.PodGroupInfos["assigned-pending"].PodStatusIndex[pod_status.Pipelined], 2)
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		for _, task := range job.PodStatusIndex[pod_status.Releasing] {
			require.NotEqual(t, "node0", task.NodeName)
		}
	}
}

func BenchmarkAssignedNodesReclaim(b *testing.B) {
	defer gock.Off()
	for _, tc := range []struct{ nodes, owned int }{{128, 2}, {1024, 2}, {128, 128}} {
		for _, enable := range []bool{false, true} {
			b.Run(fmt.Sprintf("nodes=%d/owned=%d/assigned=%t", tc.nodes, tc.owned, enable), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					b.StopTimer()
					ssn := assignedReclaimSession(b, tc.nodes, tc.owned, 8, enable)
					b.StartTimer()
					reclaim.New().Execute(ssn)
					b.StopTimer()
					job := ssn.ClusterInfo.PodGroupInfos[common_info.PodGroupID("assigned-pending")]
					require.Len(b, job.PodStatusIndex[pod_status.Pipelined], 2, "benchmark must measure successful scheduling")
					b.StartTimer()
				}
			})
		}
	}
}

func TestAssignedSubNodeReclaimActionCommits(t *testing.T) {
	defer gock.Off()
	ssn := assignedReclaimSession(t, 4, 1, 1, true)
	// Require this generator to solve the request without general-generator fallback.
	ssn.ScenarioGeneratorRegistrations = ssn.ScenarioGeneratorRegistrations[:1]
	reclaim.New().Execute(ssn)
	job := ssn.ClusterInfo.PodGroupInfos[common_info.PodGroupID("assigned-pending")]
	require.Empty(t, job.PodStatusIndex[pod_status.Pending])
	require.Len(t, job.PodStatusIndex[pod_status.Pipelined], 2)
	nodes := map[string]bool{}
	for _, task := range job.PodStatusIndex[pod_status.Pipelined] {
		nodes[task.NodeName] = true
	}
	require.Len(t, nodes, 1, "both 1-GPU pods should share a single assigned node")
	released := 0
	for _, victim := range ssn.ClusterInfo.PodGroupInfos {
		released += len(victim.PodStatusIndex[pod_status.Releasing])
	}
	require.Equal(t, 2, released)
}
