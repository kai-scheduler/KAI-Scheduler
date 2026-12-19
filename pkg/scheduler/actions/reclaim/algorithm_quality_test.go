// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/solver_comparison"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	"github.com/kai-scheduler/api/constants"
	scheduling "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func TestAlgorithmProtectsLaterDirectVictimsBeforeDisruptionCounts(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	for _, generator := range []string{constants.GeneratorNodeLocalGreedy, constants.GeneratorMultiNodeGang} {
		t.Run(generator, func(t *testing.T) {
			running := func(node string) *tasks_fake.TestTaskBasic {
				return &tasks_fake.TestTaskBasic{State: pod_status.Running, NodeName: node}
			}
			topology := test_utils.TestTopologyBasic{
				Name: "earlier direct queue prefix beats later one-job gang",
				Jobs: []*jobs_fake.TestJobBasic{
					{Name: "small-first", QueueName: "victims", Priority: 100, Preemptibility: scheduling.Preemptible, RequiredGPUsPerTask: 1, Tasks: []*tasks_fake.TestTaskBasic{running("small")}},
					{Name: "small-second", QueueName: "victims", Priority: 100, Preemptibility: scheduling.Preemptible, RequiredGPUsPerTask: 1, Tasks: []*tasks_fake.TestTaskBasic{running("small")}},
					{Name: "large-gang", QueueName: "victims", Priority: 101, Preemptibility: scheduling.Preemptible, RequiredGPUsPerTask: 1, RootSubGroupSet: jobs_fake.DefaultSubGroup(2), Tasks: []*tasks_fake.TestTaskBasic{running("large"), running("large")}},
					{Name: "pending", QueueName: "target", Priority: 200, RequiredGPUsPerTask: 2, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}},
				},
				Nodes:  map[string]nodes_fake.TestNodeBasic{"small": {GPUs: 2}, "large": {GPUs: 2}},
				Queues: []test_utils.TestQueueBasic{{Name: "victims", DeservedGPUs: 0}, {Name: "target", DeservedGPUs: 2}},
				Mocks:  &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{}},
			}
			prepare := func(ssn *framework.Session) {
				for _, registration := range ssn.ScenarioGeneratorRegistrations {
					if registration.Name == generator {
						ssn.ScenarioGeneratorRegistrations = []framework.ScenarioGeneratorRegistration{registration}
						return
					}
				}
				t.Fatalf("missing generator %s", generator)
			}
			releasingJobs := func(ssn *framework.Session) int {
				count := 0
				for _, job := range ssn.ClusterInfo.PodGroupInfos {
					if len(job.PodStatusIndex[pod_status.Releasing]) > 0 {
						count++
					}
				}
				return count
			}
			baseline := test_utils.BuildSession(topology, gomock.NewController(t))
			prepare(baseline)
			var pending *podgroup_info.PodGroupInfo
			for _, job := range baseline.ClusterInfo.PodGroupInfos {
				if job.Name == "pending" {
					pending = job
				}
			}
			require.NotNil(t, pending)
			baseline.OnJobSolutionStart()
			solved, statement, _, _ := solver_comparison.Baseline(baseline, pending, baseline.ReclaimScenarioValidatorFn, solver_comparison.ReclaimQueue(baseline, pending, ""), nil)
			require.True(t, solved)
			require.NotNil(t, statement)
			require.Equal(t, 2, releasingJobs(baseline))
			statement.Discard()
			stats := solver_comparison.CompareFixture(t, topology, solver_comparison.Options{
				Prepare: prepare,
				Candidate: func(ssn *framework.Session, job *podgroup_info.PodGroupInfo, validator solvers.SolutionValidator, queue solvers.GenerateVictimsQueue, budget *solvers.ActionSearchBudget) (bool, *framework.Statement, []string, *solvers.SearchResult) {
					solved, statement, victims, result := solver_comparison.Current(ssn, job, validator, queue, budget)
					require.True(t, solved)
					require.NotNil(t, statement)
					require.Equal(t, 2, releasingJobs(ssn))
					return solved, statement, victims, result
				},
			})
			require.Equal(t, 1, stats.Solved)
		})
	}
}

func TestAlgorithmReducesDownstreamDisruptionWithSameDirectVictim(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	running := func(node string) *tasks_fake.TestTaskBasic {
		return &tasks_fake.TestTaskBasic{State: pod_status.Running, NodeName: node}
	}
	topology := test_utils.TestTopologyBasic{
		Name: "same direct victim with cheaper downstream restoration",
		Jobs: []*jobs_fake.TestJobBasic{
			{Name: "secondary-first", QueueName: "secondary", Priority: 100, Preemptibility: scheduling.Preemptible, RequiredGPUsPerTask: 2, Tasks: []*tasks_fake.TestTaskBasic{running("node1")}},
			{Name: "secondary-second", QueueName: "secondary", Priority: 100, Preemptibility: scheduling.Preemptible, RequiredGPUsPerTask: 2, Tasks: []*tasks_fake.TestTaskBasic{running("node1")}},
			{Name: "secondary-large", QueueName: "secondary", Priority: 101, Preemptibility: scheduling.Preemptible, RequiredGPUsPerTask: 4, Tasks: []*tasks_fake.TestTaskBasic{running("node2")}},
			{Name: "direct", QueueName: "direct", Priority: 150, Preemptibility: scheduling.Preemptible, RequiredGPUsPerTask: 4, Tasks: []*tasks_fake.TestTaskBasic{running("node0")}},
			{Name: "pending", QueueName: "target", Priority: 200, RequiredGPUsPerTask: 4, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending, NodeAffinityNames: []string{"node0"}}}},
		},
		Nodes:  map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 4}, "node1": {GPUs: 4}, "node2": {GPUs: 4}},
		Queues: []test_utils.TestQueueBasic{{Name: "direct", DeservedGPUs: 4}, {Name: "secondary", DeservedGPUs: 0}, {Name: "target", DeservedGPUs: 4, Priority: ptr.To(200)}},
		Mocks:  &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{}},
	}
	assertEffects := func(ssn *framework.Session, wantReleasing int, restoredNode string) {
		releasing := 0
		for _, job := range ssn.ClusterInfo.PodGroupInfos {
			if job.Name == "pending" {
				for _, task := range job.GetAllPodsMap() {
					require.Equal(t, "node0", task.NodeName)
				}
			}
			if job.Name == "direct" {
				require.Len(t, job.PodStatusIndex[pod_status.Pipelined], 1)
				for _, task := range job.GetAllPodsMap() {
					require.Equal(t, restoredNode, task.NodeName)
				}
			}
			releasing += len(job.PodStatusIndex[pod_status.Releasing])
		}
		require.Equal(t, wantReleasing, releasing)
	}
	// Higher target queue priority breaks the equal-entitlement allocation tie so
	// the target reserves node0 before the entitled direct victim is restored.
	// In-quota priority reclaim stays disabled: abandoning that victim is rejected.
	baseline := test_utils.BuildSession(topology, gomock.NewController(t))
	var pending *podgroup_info.PodGroupInfo
	for _, job := range baseline.ClusterInfo.PodGroupInfos {
		if job.Name == "pending" {
			pending = job
		}
	}
	require.NotNil(t, pending)
	baseline.OnJobSolutionStart()
	solved, statement, _, _ := solver_comparison.Baseline(baseline, pending, baseline.ReclaimScenarioValidatorFn, solver_comparison.ReclaimQueue(baseline, pending, ""), nil)
	require.True(t, solved)
	require.NotNil(t, statement)
	assertEffects(baseline, 2, "node1")
	statement.Discard()
	stats := solver_comparison.CompareFixture(t, topology, solver_comparison.Options{
		Candidate: func(ssn *framework.Session, job *podgroup_info.PodGroupInfo, validator solvers.SolutionValidator, queue solvers.GenerateVictimsQueue, budget *solvers.ActionSearchBudget) (bool, *framework.Statement, []string, *solvers.SearchResult) {
			solved, statement, victims, result := solver_comparison.Current(ssn, job, validator, queue, budget)
			require.True(t, solved)
			require.NotNil(t, statement)
			assertEffects(ssn, 1, "node2")
			return solved, statement, victims, result
		},
	})
	require.Equal(t, 1, stats.Solved)
}
