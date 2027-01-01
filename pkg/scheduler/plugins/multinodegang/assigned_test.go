// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package multinodegang_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/multinodegang"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func TestAssignedNodeReclaim(t *testing.T) {
	defer gock.Off()
	test_utils.InitTestingInfrastructure()
	for _, tc := range []struct {
		name         string
		minAvailable int32
		owned        []string
		semi         bool
		want         []string
	}{
		{"prefer assigned elastic pod", 1, []string{"c"}, false, []string{"c"}},
		{"keep cross-node gang", 3, []string{"c"}, false, []string{"a", "b", "c"}},
		{"skip the earlier elastic batch", 2, []string{"a", "b"}, false, []string{"b", "c"}},
		{"protect semi-preemptible core", 2, []string{"c"}, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
				Name: tc.name,
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name: "victim", QueueName: "queue-0", RequiredGPUsPerTask: 8,
						Priority: constants.PriorityTrainNumber, RootSubGroupSet: jobs_fake.DefaultSubGroup(tc.minAvailable),
						Tasks: []*tasks_fake.TestTaskBasic{
							{NodeName: "a", State: pod_status.Running, RequiredGPUs: ptr.To(int64(1))},
							{NodeName: "b", State: pod_status.Running},
							{NodeName: "c", State: pod_status.Running},
						},
					},
					{
						Name: "pending", QueueName: "queue-1", RequiredGPUsPerTask: 8,
						Priority: constants.PriorityTrainNumber, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
					},
				},
				Nodes:  map[string]nodes_fake.TestNodeBasic{"a": {GPUs: 1}, "b": {GPUs: 8}, "c": {GPUs: 8}},
				Queues: []test_utils.TestQueueBasic{{Name: "queue-0"}, {Name: "queue-1", DeservedGPUs: 8}},
				Mocks:  &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{}},
			}, gomock.NewController(t))
			victim := findJobByName(t, ssn, "victim")
			if tc.semi {
				victim.Preemptibility = enginev2alpha2.SemiPreemptible
			}
			// Ordinary eviction starts on a, which cannot accommodate the pending pod.
			ssn.TaskOrderFns = nil
			ssn.AddTaskOrderFn(func(l, r interface{}) int {
				return strings.Compare(r.(*pod_info.PodInfo).NodeName, l.(*pod_info.PodInfo).NodeName)
			})
			ssn.ScenarioGeneratorRegistrations = nil
			multinodegang.NewAssigned(nil).OnSessionOpen(ssn)
			factory := ssn.ScenarioGeneratorRegistrations[0].Factory
			ctx := &solvers.SolveContext{
				Session: ssn, ActionType: framework.Reclaim, PartialPendingJob: findJobByName(t, ssn, "pending"),
				FeasibleNodes: ssn.ClusterInfo.Nodes,
				GenerateVictimsQueue: func() *utils.JobsOrderByQueues {
					t.Fatal("unexpected global queue scan")
					return nil
				},
				ScopedVictimsQueue: func() *utils.JobsOrderByQueues {
					return utils.GetVictimsQueue(ssn, func(job *podgroup_info.PodGroupInfo) bool { return job.UID == victim.UID })
				},
			}
			require.Nil(t, factory(ctx))
			assigned := make(map[string]*node_info.NodeInfo)
			for _, name := range tc.owned {
				assigned[name] = ssn.ClusterInfo.Nodes[name]
			}
			ssn.AddAssignedNodesFn(func(queueID common_info.QueueID) map[string]*node_info.NodeInfo {
				require.Equal(t, ctx.PartialPendingJob.Queue, queueID)
				return assigned
			})
			ctx.ActionType = framework.Preempt
			require.Nil(t, factory(ctx))
			ctx.ActionType = framework.Reclaim
			g := factory(ctx)
			require.NotNil(t, g)
			sn := g.Next()
			if tc.want == nil {
				require.Nil(t, sn)
				return
			}
			require.NotNil(t, sn)
			var got []string
			for _, task := range sn.(*scenario.ByNodeScenario).PotentialVictimsTasks() {
				got = append(got, task.NodeName)
			}
			require.ElementsMatch(t, tc.want, got)
			require.Equal(t, 3, victim.GetActiveAllocatedTasksCount())
		})
	}
}
