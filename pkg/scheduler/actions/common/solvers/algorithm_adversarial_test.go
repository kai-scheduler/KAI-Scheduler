// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/solver_comparison"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func TestAlgorithmAdversarialElasticCoreKeepsRemainingVictimGang(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	for _, baseline := range []bool{true, false} {
		name := "candidate"
		if baseline {
			name = "baseline"
		}
		t.Run(name, func(t *testing.T) {
			ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
				Nodes:  map[string]nodes_fake.TestNodeBasic{"node": {GPUs: 3}},
				Queues: []test_utils.TestQueueBasic{{Name: "pending-q", DeservedGPUs: 2}, {Name: "victim-q", DeservedGPUs: 0.1}},
				Jobs: []*jobs_fake.TestJobBasic{
					{Name: "pending", QueueName: "pending-q", RequiredGPUsPerTask: 2, Priority: 100,
						Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}},
					{Name: "victim", QueueName: "victim-q", RequiredGPUsPerTask: 1, Priority: 100, Preemptibility: enginev2alpha2.Preemptible,
						Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node"}, {State: pod_status.Running, NodeName: "node"}, {State: pod_status.Running, NodeName: "node"}}},
				},
			}, gomock.NewController(t))
			pending := findPending(ssn)
			for _, victim := range ssn.ClusterInfo.PodGroupInfos {
				if victim.Name != "victim" {
					continue
				}
				for _, ps := range victim.GetAllPodSets() {
					ps.SetMinAvailable(2)
				}
				victim.PodGroup.Spec.MinMember = ptr.To(int32(2))
				require.True(t, victim.IsGangSatisfied())
				ssn.OnJobSolutionStart()
				nodes := []*node_info.NodeInfo{ssn.ClusterInfo.Nodes["node"]}
				queue := func() *utils.JobsOrderByQueues { return liveVictimQueue(ssn, pending) }
				var solved bool
				var statement *framework.Statement
				if baseline {
					solver_comparison.UseBaselineGenerators(ssn)
					solved, statement, _, _ = solvers.NewBaselineJobsSolver(nodes, ssn.ReclaimScenarioValidatorFn, queue, framework.Reclaim, nil).SolveWithResult(ssn, pending)
				} else {
					solved, statement, _, _ = solvers.NewJobsSolver(nodes, ssn.ReclaimScenarioValidatorFn, queue, framework.Reclaim, nil).SolveWithResult(ssn, pending)
				}
				require.True(t, solved)
				require.NotNil(t, statement)
				defer statement.Discard()
				var survivors []*pod_info.PodInfo
				for _, task := range victim.GetAllPodsMap() {
					if pod_status.IsActiveAllocatedStatus(task.Status) {
						survivors = append(survivors, task)
					}
				}
				t.Logf("surviving victim tasks after releasing tasks terminate: %d", len(survivors))
				require.True(t, len(survivors) == 0 || victim.CloneWithTasks(survivors).IsGangSatisfied(), "eviction must leave no victim tasks or a satisfied original gang")
			}
		})
	}
}
