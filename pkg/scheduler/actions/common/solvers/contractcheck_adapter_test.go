// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/contractcheck"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

// This fixture has homogeneous, whole-GPU requests and no device-level policy.
// The projection checks eventual capacity after the listed victims depart. It
// does not assert that pipelined allocations can immediately run beside victims.
func TestContractCheckLiveReclaimCertificate(t *testing.T) {
	for _, reject := range []bool{false, true} {
		name := "accepted"
		if reject {
			name = "validator rejected"
		}
		t.Run(name, func(t *testing.T) {
			ssn, sn := newByPodSolverRollbackTestScenario(t)
			problem := contractcheck.Problem{
				Nodes:        []contractcheck.Node{{ID: "node-1", Capacity: contractcheck.Resources{"whole-gpu": 1}}},
				Groups:       []contractcheck.Group{{ID: "pending", MinActive: 1}, {ID: "victim", MinActive: 1}},
				PendingGroup: "pending",
			}
			allTasks := append([]*pod_info.PodInfo{}, sn.PendingTasks()...)
			allTasks = append(allTasks, sn.PotentialVictimsTasks()...)
			for _, task := range sn.PendingTasks() {
				problem.RequiredTasks = append(problem.RequiredTasks, string(task.UID))
			}
			type taskState struct {
				node    string
				status  pod_status.PodStatus
				virtual bool
			}
			snapshot := func() map[string]taskState {
				states := map[string]taskState{}
				for _, task := range allTasks {
					states[string(task.UID)] = taskState{task.NodeName, task.Status, task.IsVirtualStatus}
				}
				return states
			}
			before := snapshot()
			for _, task := range allTasks {
				require.Equal(t, float64(1), task.GpuRequirement.GPUs(), "projection only supports this fixture's one-GPU tasks")
				normalized := contractcheck.Task{
					ID: string(task.UID), Group: "pending", Node: task.NodeName,
					Demand: contractcheck.Resources{"whole-gpu": 1}, EligibleNodes: []string{"node-1"},
				}
				if task.NodeName != "" {
					normalized.Group, normalized.Evictable = "victim", true
				}
				problem.Tasks = append(problem.Tasks, normalized)
			}
			var validator SolutionValidator
			if reject {
				validator = func(api.ScenarioInfo) bool { return false }
			}
			feasible := map[string]*node_info.NodeInfo{}
			result := newByPodSolver(feasible, validator, false, framework.Reclaim).solve(ssn, sn)
			if reject {
				require.False(t, result.solved)
				require.Nil(t, result.statement)
				require.Empty(t, result.victimsTasks)
				require.Empty(t, feasible)
				require.Equal(t, before, snapshot())
				require.NoError(t, contractcheck.Check(problem, contractcheck.Candidate{}))
				return
			}
			require.True(t, result.solved)
			require.NotNil(t, result.statement)
			t.Cleanup(result.statement.Discard)
			candidate := contractcheck.Candidate{Solved: result.solved}
			for _, task := range sn.PendingTasks() {
				require.Contains(t, []pod_status.PodStatus{pod_status.Pipelined, pod_status.Allocated}, task.Status)
				candidate.Placements = append(candidate.Placements, contractcheck.Placement{Task: string(task.UID), Node: task.NodeName})
			}
			for _, task := range result.victimsTasks {
				require.Equal(t, pod_status.Releasing, task.Status, "this projection cannot remove a restored victim's reservation")
				candidate.Victims = append(candidate.Victims, string(task.UID))
			}
			require.NoError(t, contractcheck.Check(problem, candidate))
			candidate.Victims = nil
			require.Error(t, contractcheck.Check(problem, candidate), "removing the actual victim must invalidate this certificate")
			result.statement.Discard()
			require.Equal(t, before, snapshot(), "discard restores the projected task state")
		})
	}
}
