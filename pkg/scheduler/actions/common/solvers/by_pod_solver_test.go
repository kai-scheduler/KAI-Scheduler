// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/queue_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func TestByPodSolverPrefersVictimOriginalNode(t *testing.T) {
	tests := []struct {
		name                           string
		preferredNode                  string
		victimCanStayOnOriginalNode    bool
		allocateVictimsBeforePreemptor bool
		action                         framework.ActionType
	}{
		{name: "original node has highest score", preferredNode: "node-b", victimCanStayOnOriginalNode: true, action: framework.Reclaim},
		{name: "alternate node has highest score", preferredNode: "node-c", victimCanStayOnOriginalNode: true, action: framework.Reclaim},
		{name: "original node is not feasible", preferredNode: "node-c", victimCanStayOnOriginalNode: false, action: framework.Reclaim},
		{name: "preempt prefers original node", preferredNode: "node-c", victimCanStayOnOriginalNode: true, action: framework.Preempt},
		{name: "reclaim places victims ordered before preemptor without original-node preference", preferredNode: "node-c", victimCanStayOnOriginalNode: true, allocateVictimsBeforePreemptor: true, action: framework.Reclaim},
		{name: "consolidation places victims before preemptor", preferredNode: "node-c", victimCanStayOnOriginalNode: true, allocateVictimsBeforePreemptor: true, action: framework.Consolidation},
		{name: "consolidation does not restore victim on original node after preemptor", preferredNode: "node-c", victimCanStayOnOriginalNode: true, allocateVictimsBeforePreemptor: false, action: framework.Consolidation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ssn := newGeneratorTestSession(t, map[string]int{"node-a": 1, "node-b": 1, "node-c": 1})
			require.NoError(t, ssn.InitNodeScoringPool())
			_, victimTasks := addGeneratorTestJob(t, ssn, 1, 20, "team-victim", "node-a")
			extraVictimJob, extraVictims := addGeneratorTestJob(t, ssn, 1, 30, "team-pending", "node-b")
			victimTasks = append(victimTasks, extraVictims...)
			originalPod := victimTasks[1].Pod
			pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
			if tt.allocateVictimsBeforePreemptor {
				ssn.AddJobOrderFn(func(l, r interface{}) int {
					lJob := l.(*podgroup_info.PodGroupInfo)
					rJob := r.(*podgroup_info.PodGroupInfo)
					if lJob.UID == rJob.UID {
						return 0
					}
					if lJob.UID == extraVictimJob.UID {
						return -1
					}
					if rJob.UID == extraVictimJob.UID {
						return 1
					}
					return 0
				})
			}
			ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
				if (task.Job == pendingJob.UID || task.UID == victimTasks[0].UID) && node.Name != "node-a" {
					return fmt.Errorf("task is pinned to node-a")
				}
				if task.UID == victimTasks[1].UID && !tt.victimCanStayOnOriginalNode && node.Name == "node-b" {
					return fmt.Errorf("victim cannot be reallocated to its original node")
				}
				return nil
			})
			ssn.AddNodeOrderFn(func(_ *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
				if node.Name == tt.preferredNode {
					return 100, nil
				}
				return 0, nil
			})
			pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
				podgroup_info.SimulatedTaskAllocation)
			sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, victimTasks, nil)
			solver := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, tt.action)
			result := solver.solve(ssn, sn)
			require.True(t, result.solved)
			require.NotNil(t, result.statement)
			defer result.statement.Discard()
			require.Same(t, originalPod, victimTasks[1].Pod)
			require.Empty(t, originalPod.Status.NominatedNodeName)
			t.Logf("preferred=%s: victim originally on B now has simulated node=%s, status=%v; eviction candidates=%d",
				tt.preferredNode, victimTasks[1].NodeName, victimTasks[1].Status, len(result.victimsTasks))
			require.Contains(t, result.victimsTasks, victimTasks[0])
			expectStaysOnOriginal := tt.victimCanStayOnOriginalNode && !tt.allocateVictimsBeforePreemptor && tt.action != framework.Consolidation
			if expectStaysOnOriginal {
				require.Equal(t, "node-b", victimTasks[1].NodeName)
				require.Equal(t, pod_status.Running, victimTasks[1].Status)
				require.NotContains(t, result.victimsTasks, victimTasks[1])
				require.Len(t, result.victimsTasks, 1)
			} else {
				require.Equal(t, "node-c", victimTasks[1].NodeName)
				require.Equal(t, pod_status.Pipelined, victimTasks[1].Status)
				require.Contains(t, result.victimsTasks, victimTasks[1])
			}
		})
	}
}

func TestByPodSolverVictimDoesNotStealAnotherVictimsHomeNode(t *testing.T) {
	tests := []struct {
		name              string
		nodes             map[string]int
		expectVictimXNode string
		expectVictimXStat pod_status.PodStatus
	}{
		{
			name:              "two nodes only",
			nodes:             map[string]int{"node-a": 1, "node-b": 1},
			expectVictimXNode: "node-a",
			expectVictimXStat: pod_status.Releasing,
		},
		{
			name:              "with free node-c",
			nodes:             map[string]int{"node-a": 1, "node-b": 1, "node-c": 1},
			expectVictimXNode: "node-c",
			expectVictimXStat: pod_status.Pipelined,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ssn := newGeneratorTestSession(t, tt.nodes)
			require.NoError(t, ssn.InitNodeScoringPool())
			victimXJob, victimXTasks := addGeneratorTestJob(t, ssn, 1, 20, "team-victim", "node-a")
			victimYJob, victimYTasks := addGeneratorTestJob(t, ssn, 1, 30, "team-victim", "node-b")
			victimTasks := append(victimXTasks, victimYTasks...)
			pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")

			// Order Preemptor -> X -> Y so Pass 1 lets X take node-b before Y can restore there.
			addExplicitJobOrder(ssn, pendingJob, victimXJob, victimYJob)
			ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
				if task.Job == pendingJob.UID && node.Name != "node-a" {
					return fmt.Errorf("preemptor is pinned to node-a")
				}
				return nil
			})

			pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
				podgroup_info.SimulatedTaskAllocation)
			sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, victimTasks, nil)
			solver := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Preempt)
			result := solver.solve(ssn, sn)
			require.True(t, result.solved)
			require.NotNil(t, result.statement)
			defer result.statement.Discard()

			require.Equal(t, pod_status.Running, victimYTasks[0].Status)
			require.Equal(t, "node-b", victimYTasks[0].NodeName)
			require.Equal(t, tt.expectVictimXStat, victimXTasks[0].Status)
			require.Equal(t, tt.expectVictimXNode, victimXTasks[0].NodeName)
			require.ElementsMatch(t, []*pod_info.PodInfo{victimXTasks[0]}, result.victimsTasks)
		})
	}
}

func TestByPodSolverKeepsGangVictimsTogether(t *testing.T) {
	t.Run("pinned member lost evicts entire gang", func(t *testing.T) {
		ssn := newGeneratorTestSession(t, map[string]int{"node-a": 1, "node-b": 1, "node-c": 1})
		require.NoError(t, ssn.InitNodeScoringPool())
		victimJob, victimTasks := addGeneratorTestJob(t, ssn, 2, 20, "team-victim", "node-a", "node-b")
		setGeneratorTestMinAvailable(victimJob, 2)
		pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
		ssn.AddTaskOrderFn(func(left, right interface{}) int {
			if left.(*pod_info.PodInfo).UID == right.(*pod_info.PodInfo).UID {
				return 0
			}
			if left.(*pod_info.PodInfo).UID == victimTasks[1].UID {
				return -1
			}
			return 1
		})
		ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
			if (task.Job == pendingJob.UID || task.UID == victimTasks[0].UID) && node.Name != "node-a" {
				return fmt.Errorf("task is pinned to node-a")
			}
			return nil
		})
		ssn.AddNodeOrderFn(func(_ *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
			if node.Name == "node-c" {
				return 100, nil
			}
			return 0, nil
		})
		pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
			podgroup_info.SimulatedTaskAllocation)
		sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, victimTasks, nil)
		solver := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Reclaim)
		result := solver.solve(ssn, sn)
		require.True(t, result.solved)
		require.NotNil(t, result.statement)
		defer result.statement.Discard()

		// Losing the pinned member means the two-member gang cannot be restored;
		// the member on node-b must remain a victim even though node-b is available.
		require.ElementsMatch(t, victimTasks, result.victimsTasks)
		for _, task := range victimTasks {
			require.Equal(t, pod_status.Releasing, task.Status)
			require.Equal(t, task.Pod.Spec.NodeName, task.NodeName)
			require.Empty(t, task.Pod.Status.NominatedNodeName)
		}
	})

	t.Run("partially displaced gang keeps surviving member on original node", func(t *testing.T) {
		ssn := newGeneratorTestSession(t, map[string]int{"node-a": 1, "node-b": 1, "node-c": 1, "node-d": 1})
		require.NoError(t, ssn.InitNodeScoringPool())
		victimJob, victimTasks := addGeneratorTestJob(t, ssn, 2, 20, "team-victim", "node-a", "node-b")
		setGeneratorTestMinAvailable(victimJob, 2)
		pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
		ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
			if task.Job == pendingJob.UID && node.Name != "node-a" {
				return fmt.Errorf("preemptor is pinned to node-a")
			}
			return nil
		})
		ssn.AddNodeOrderFn(func(_ *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
			if node.Name == "node-c" || node.Name == "node-d" {
				return 100, nil
			}
			return 0, nil
		})
		pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
			podgroup_info.SimulatedTaskAllocation)
		sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, victimTasks, nil)
		solver := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Preempt)
		result := solver.solve(ssn, sn)
		require.True(t, result.solved)
		require.NotNil(t, result.statement)
		defer result.statement.Discard()

		require.Equal(t, pod_status.Pipelined, victimTasks[0].Status)
		require.Contains(t, []string{"node-c", "node-d"}, victimTasks[0].NodeName)
		require.Equal(t, pod_status.Running, victimTasks[1].Status)
		require.Equal(t, "node-b", victimTasks[1].NodeName)
		require.ElementsMatch(t, []*pod_info.PodInfo{victimTasks[0]}, result.victimsTasks)
	})

	t.Run("displaced gang does not strand partial member when another victim reclaims target node", func(t *testing.T) {
		ssn := newGeneratorTestSession(t, map[string]int{"node-a": 1, "node-b": 1, "node-c": 1})
		require.NoError(t, ssn.InitNodeScoringPool())
		gangJob, gangTasks := addGeneratorTestJob(t, ssn, 2, 20, "team-victim", "node-a", "node-b")
		setGeneratorTestMinAvailable(gangJob, 2)
		standaloneJob, standaloneTasks := addGeneratorTestJob(t, ssn, 1, 30, "team-victim", "node-c")
		victimTasks := append(gangTasks, standaloneTasks...)
		pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")

		addExplicitJobOrder(ssn, pendingJob, gangJob, standaloneJob)
		ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
			if task.Job == pendingJob.UID && node.Name != "node-a" {
				return fmt.Errorf("preemptor is pinned to node-a")
			}
			return nil
		})
		pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
			podgroup_info.SimulatedTaskAllocation)
		sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, victimTasks, nil)
		solver := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Reclaim)
		result := solver.solve(ssn, sn)
		require.True(t, result.solved)
		require.NotNil(t, result.statement)
		defer result.statement.Discard()

		require.Equal(t, pod_status.Running, standaloneTasks[0].Status)
		require.Equal(t, "node-c", standaloneTasks[0].NodeName)
		require.Equal(t, pod_status.Releasing, gangTasks[0].Status)
		require.Equal(t, pod_status.Releasing, gangTasks[1].Status)
		require.ElementsMatch(t, gangTasks, result.victimsTasks)
	})
}

func TestByPodSolverRespectsAllocationConstraints(t *testing.T) {
	t.Run("quota", func(t *testing.T) {
		ssn := newGeneratorTestSession(t, map[string]int{"node-a": 1, "node-b": 1})
		require.NoError(t, ssn.InitNodeScoringPool())
		_, victims := addGeneratorTestJob(t, ssn, 1, 20, "team-victim", "node-a")
		blockedJob, blockedTasks := addGeneratorTestJob(t, ssn, 1, 30, "team-victim", "node-b")
		victims = append(victims, blockedTasks...)
		pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
		ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
			if (task.Job == pendingJob.UID || task.UID == victims[0].UID) && node.Name != "node-a" {
				return fmt.Errorf("task is pinned to node-a")
			}
			return nil
		})
		ssn.IsJobOverCapacityFns = append(ssn.IsJobOverCapacityFns,
			func(job *podgroup_info.PodGroupInfo, _ []*pod_info.PodInfo) *api.SchedulableResult {
				return &api.SchedulableResult{IsSchedulable: job.UID != blockedJob.UID}
			})
		pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
			podgroup_info.SimulatedTaskAllocation)
		sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, victims, nil)
		solver := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Reclaim)
		result := solver.solve(ssn, sn)
		require.True(t, result.solved)
		require.NotNil(t, result.statement)
		defer result.statement.Discard()
		require.Equal(t, pod_status.Releasing, blockedTasks[0].Status)
		require.Contains(t, result.victimsTasks, blockedTasks[0])
		require.Len(t, ssn.PredicateFns, 1)
	})

	t.Run("same-node priority contention keeps higher priority victim", func(t *testing.T) {
		ssn := newGeneratorTestSession(t, map[string]int{"node-b": 2, "node-c": 1})
		require.NoError(t, ssn.InitNodeScoringPool())
		highJob, highTasks := addGeneratorTestJob(t, ssn, 1, 20, "team-victim", "node-b")
		lowJob, lowTasks := addGeneratorTestJob(t, ssn, 1, 30, "team-victim", "node-b")
		victims := append(highTasks, lowTasks...)
		pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")

		addExplicitJobOrder(ssn, pendingJob, highJob, lowJob)
		ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
			if task.Job == pendingJob.UID && node.Name != "node-b" {
				return fmt.Errorf("preemptor is pinned to node-b")
			}
			return nil
		})
		ssn.AddNodeOrderFn(func(_ *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
			if node.Name == "node-c" {
				return 100, nil
			}
			return 0, nil
		})

		pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
			podgroup_info.SimulatedTaskAllocation)
		sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, victims, nil)
		solver := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Preempt)
		result := solver.solve(ssn, sn)
		require.True(t, result.solved)
		require.NotNil(t, result.statement)
		defer result.statement.Discard()

		require.Equal(t, pod_status.Running, highTasks[0].Status)
		require.Equal(t, "node-b", highTasks[0].NodeName)
		require.Equal(t, pod_status.Pipelined, lowTasks[0].Status)
		require.Equal(t, "node-c", lowTasks[0].NodeName)
		require.ElementsMatch(t, []*pod_info.PodInfo{lowTasks[0]}, result.victimsTasks)
	})
}

func TestByPodSolverSameNodePlacementChangeDoesNotStealSlotInStep2(t *testing.T) {
	vectorMap := resource_info.NewResourceVectorMap()
	jobs := []*jobs_fake.TestJobBasic{
		{
			Name: "keeper-0", QueueName: "q", Priority: constants.PriorityTrainNumber, RequiredGPUsPerTask: 0.2,
			Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node-a", GPUGroups: []string{"gpu-0"}}},
		},
		{
			Name: "keeper-1", QueueName: "q", Priority: constants.PriorityTrainNumber, RequiredGPUsPerTask: 0.2,
			Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node-a", GPUGroups: []string{"gpu-1"}}},
		},
		{
			Name: "victim-x", QueueName: "q", Priority: constants.PriorityTrainNumber, RequiredGPUsPerTask: 0.6,
			Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node-a", GPUGroups: []string{"gpu-0"}}},
		},
		{
			Name: "victim-y", QueueName: "q", Priority: constants.PriorityTrainNumber, RequiredGPUsPerTask: 0.6,
			Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node-a", GPUGroups: []string{"gpu-1"}}},
		},
		{
			Name: "pending", QueueName: "q", Priority: constants.PriorityBuildNumber, RequiredGPUsPerTask: 0.5,
			Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
		},
	}
	jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(jobs, vectorMap)
	nodesInfoMap := nodes_fake.BuildNodesInfoMap(
		map[string]nodes_fake.TestNodeBasic{"node-a": {GPUs: 2}}, tasksToNodeMap, nil, vectorMap)
	q := createQueue("q")
	q.ParentQueue = ""
	ssn := &framework.Session{
		ClusterInfo: &api.ClusterInfo{
			PodGroupInfos: jobsInfoMap,
			Nodes:         nodesInfoMap,
			Queues:        map[common_info.QueueID]*queue_info.QueueInfo{q.UID: q},
		},
	}
	require.NoError(t, ssn.InitNodeScoringPool())

	pendingJob := jobsInfoMap["pending"]
	victimXJob := jobsInfoMap["victim-x"]
	victimYJob := jobsInfoMap["victim-y"]
	victimX := victimXJob.GetAllPodsMap()["victim-x-0"]
	victimY := victimYJob.GetAllPodsMap()["victim-y-0"]
	pendingTask := pendingJob.GetAllPodsMap()["pending-0"]

	addExplicitJobOrder(ssn, pendingJob, victimXJob, victimYJob)
	ssn.AddGPUOrderFn(func(task *pod_info.PodInfo, _ *node_info.NodeInfo, gpuIdx string) (float64, error) {
		if task.UID == pendingTask.UID && gpuIdx == "gpu-0" {
			return 100, nil
		}
		if task.UID == victimX.UID && gpuIdx == "gpu-1" {
			return 100, nil
		}
		return 0, nil
	})

	pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.SimulatedTaskAllocation)
	sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, []*pod_info.PodInfo{victimX, victimY}, nil)
	solver := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Preempt)
	result := solver.solve(ssn, sn)
	require.True(t, result.solved)
	require.NotNil(t, result.statement)
	defer result.statement.Discard()

	require.Equal(t, pod_status.Running, victimY.Status)
	require.Equal(t, []string{"gpu-1"}, victimY.GPUGroupIDs())
	require.Equal(t, pod_status.Releasing, victimX.Status)
	require.Equal(t, []string{"gpu-0"}, victimX.GPUGroupIDs())
	require.ElementsMatch(t, []*pod_info.PodInfo{victimX}, result.victimsTasks)
}

func addExplicitJobOrder(ssn *framework.Session, orderedJobs ...*podgroup_info.PodGroupInfo) {
	rank := make(map[common_info.PodGroupID]int, len(orderedJobs))
	for i, job := range orderedJobs {
		rank[job.UID] = i
	}
	ssn.AddJobOrderFn(func(l, r interface{}) int {
		lJob := l.(*podgroup_info.PodGroupInfo)
		rJob := r.(*podgroup_info.PodGroupInfo)
		lRank, lFound := rank[lJob.UID]
		rRank, rFound := rank[rJob.UID]
		if !lFound || !rFound || lRank == rRank {
			return 0
		}
		if lRank < rRank {
			return -1
		}
		return 1
	})
}

func TestSolveRollsBackFeasibleNodeAdditionsOnValidatorRejection(t *testing.T) {
	ssn, sn := newByPodSolverRollbackTestScenario(t)
	feasibleNodes := map[string]*node_info.NodeInfo{}
	rejectAll := func(api.ScenarioInfo) bool { return false }
	solver := newByPodSolver(feasibleNodes, rejectAll, false, framework.Reclaim)

	result := solver.solve(ssn, sn)

	require.False(t, result.solved)
	require.Empty(t, feasibleNodes, "rejected scenario must not leak its victim nodes into the shared map")
}

// Positive control: the same scenario solves without a validator, proving the
// rejection test exercises the post-allocation validator path rather than an
// allocation failure.
func TestSolveSolvesSameScenarioWithoutValidator(t *testing.T) {
	ssn, sn := newByPodSolverRollbackTestScenario(t)
	solver := newByPodSolver(map[string]*node_info.NodeInfo{}, nil, false, framework.Reclaim)

	result := solver.solve(ssn, sn)

	require.True(t, result.solved)
	require.NotNil(t, result.statement)
	result.statement.Discard()
}

func newByPodSolverRollbackTestScenario(t *testing.T) (*framework.Session, *scenario.ByNodeScenario) {
	t.Helper()

	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	_, victimTasks := addGeneratorTestJob(t, ssn, 1, 20, "team-victim", "node-1")
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
	pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.SimulatedTaskAllocation)
	return ssn, scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, victimTasks, nil)
}

func TestByPodSolverHigherOrderedVictimBeforePreemptor(t *testing.T) {
	t.Run("higher-ordered victim on preemptor's only node moves to higher-scored node leaving preemptor node free", func(t *testing.T) {
		ssn := newGeneratorTestSession(t, map[string]int{"node-a": 1, "node-b": 1})
		require.NoError(t, ssn.InitNodeScoringPool())
		victimAJob, victimATasks := addGeneratorTestJob(t, ssn, 1, 20, "team-shared", "node-a")
		pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-shared")
		addExplicitJobOrder(ssn, victimAJob, pendingJob)
		ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
			if task.Job == pendingJob.UID && node.Name != "node-a" {
				return fmt.Errorf("pending is pinned to node-a")
			}
			return nil
		})
		ssn.AddNodeOrderFn(func(_ *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
			if node.Name == "node-b" {
				return 100, nil
			}
			return 0, nil
		})

		pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
			podgroup_info.SimulatedTaskAllocation)
		sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, victimATasks, nil)
		solver := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Reclaim)
		result := solver.solve(ssn, sn)

		require.True(t, result.solved)
		require.NotNil(t, result.statement)
		defer result.statement.Discard()
		require.Equal(t, pod_status.Pipelined, pendingTasks[0].Status)
		require.Equal(t, "node-a", pendingTasks[0].NodeName)
		require.Equal(t, pod_status.Pipelined, victimATasks[0].Status)
		require.Equal(t, "node-b", victimATasks[0].NodeName)
	})

	t.Run("higher-ordered victim on preemptor's only node reclaims its own node", func(t *testing.T) {
		ssn := newGeneratorTestSession(t, map[string]int{"node-a": 1})
		require.NoError(t, ssn.InitNodeScoringPool())
		victimJob, victimTasks := addGeneratorTestJob(t, ssn, 1, 20, "team-shared", "node-a")
		pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-shared")
		addExplicitJobOrder(ssn, victimJob, pendingJob)

		pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
			podgroup_info.SimulatedTaskAllocation)
		sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, victimTasks, nil)
		solver := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Reclaim)
		result := solver.solve(ssn, sn)

		require.False(t, result.solved)
	})
}

func TestByPodSolverRollsBackPartialSubgroup(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"a": 1, "b": 1, "c": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	job, tasks := addGeneratorTestJob(t, ssn, 3, 20, "team", "a", "b", "c")
	// The running sibling satisfies the root even if only one worker survives.
	root := subgroup_info.NewSubGroupSet("root", nil)
	root.SetMinSubGroup(ptr.To(int32(1)))
	workers := subgroup_info.NewPodSet("workers", 2, nil)
	sibling := subgroup_info.NewPodSet("sibling", 1, nil)
	root.AddPodSet(workers)
	root.AddPodSet(sibling)
	job.RootSubGroupSet = root
	job.PodSets = root.GetDescendantPodSets()
	for i, task := range tasks {
		task.SubGroupName = "workers"
		if i == 2 {
			task.SubGroupName = "sibling"
		}
		job.PodSets[task.SubGroupName].AssignTask(task)
	}
	pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team")
	addExplicitJobOrder(ssn, pending, job)
	ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
		if (task.Job == pending.UID || task == tasks[0]) && node.Name != "a" {
			return fmt.Errorf("pinned to a")
		}
		return nil
	})
	pendingTasks := podgroup_info.GetTasksToAllocate(pending, ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.SimulatedTaskAllocation)
	sn := scenario.NewByNodeScenario(ssn, pending, pendingTasks, tasks[:2], nil)
	result := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Preempt).solve(ssn, sn)
	require.True(t, result.solved)
	require.NotNil(t, result.statement)
	defer result.statement.Discard()
	require.True(t, root.IsMinRequirementSatisfied())
	require.Equal(t, pod_status.Running, tasks[2].Status)
	require.Equal(t, pod_status.Releasing, tasks[0].Status)
	require.Equal(t, pod_status.Releasing, tasks[1].Status)
	require.ElementsMatch(t, tasks[:2], result.victimsTasks)
}

func TestByPodSolverRollsBackPartialSubgroupWhenAllocateJobSucceeds(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"a": 1, "b": 1, "c": 1, "d": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	job, tasks := addGeneratorTestJob(t, ssn, 3, 20, "team", "a", "b", "c")
	root := subgroup_info.NewSubGroupSet("root", nil)
	root.SetMinSubGroup(ptr.To(int32(1)))
	workers := subgroup_info.NewPodSet("workers", 2, nil)
	sibling := subgroup_info.NewPodSet("sibling", 1, nil)
	root.AddPodSet(workers)
	root.AddPodSet(sibling)
	job.RootSubGroupSet = root
	job.PodSets = root.GetDescendantPodSets()
	for i, task := range tasks {
		task.SubGroupName = "workers"
		if i == 2 {
			task.SubGroupName = "sibling"
		}
		job.PodSets[task.SubGroupName].AssignTask(task)
	}
	pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team")
	addExplicitJobOrder(ssn, pending, job)
	ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
		if (task.Job == pending.UID || task == tasks[0]) && node.Name != "a" {
			return fmt.Errorf("pinned to a")
		}
		if task == tasks[2] && node.Name == "c" {
			return fmt.Errorf("cannot restore on c")
		}
		return nil
	})
	ssn.AddNodeOrderFn(func(_ *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
		if node.Name == "d" {
			return 100, nil
		}
		return 0, nil
	})
	pendingTasks := podgroup_info.GetTasksToAllocate(pending, ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.SimulatedTaskAllocation)
	sn := scenario.NewByNodeScenario(ssn, pending, pendingTasks, tasks, nil)
	result := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Preempt).solve(ssn, sn)
	require.True(t, result.solved)
	require.NotNil(t, result.statement)
	defer result.statement.Discard()
	require.True(t, root.IsMinRequirementSatisfied())
	require.Equal(t, pod_status.Pipelined, tasks[2].Status)
	require.Equal(t, "d", tasks[2].NodeName)
	require.Equal(t, pod_status.Releasing, tasks[0].Status)
	require.Equal(t, pod_status.Releasing, tasks[1].Status)
	require.ElementsMatch(t, tasks, result.victimsTasks)
}

func TestByPodSolverRollsBackWhenRestoredPodSetAncestorUnsatisfied(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"a": 1, "b": 1, "c": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	job, tasks := addGeneratorTestJob(t, ssn, 3, 20, "team", "a", "b", "c")
	root := subgroup_info.NewSubGroupSet("root", nil)
	root.SetMinSubGroup(ptr.To(int32(1)))
	branch := subgroup_info.NewSubGroupSet("branch", nil)
	branch.SetMinSubGroup(ptr.To(int32(2)))
	ps1 := subgroup_info.NewPodSet("ps1", 1, nil)
	ps2 := subgroup_info.NewPodSet("ps2", 1, nil)
	sibling := subgroup_info.NewPodSet("sibling", 1, nil)
	branch.AddPodSet(ps1)
	branch.AddPodSet(ps2)
	root.AddSubGroup(branch)
	root.AddPodSet(sibling)
	job.RootSubGroupSet = root
	job.PodSets = root.GetDescendantPodSets()
	for i, task := range tasks {
		switch i {
		case 0:
			task.SubGroupName = "ps1"
		case 1:
			task.SubGroupName = "ps2"
		case 2:
			task.SubGroupName = "sibling"
		}
		job.PodSets[task.SubGroupName].AssignTask(task)
	}
	pending := addGeneratorTestPendingJob(t, ssn, 1, 10, "team")
	addExplicitJobOrder(ssn, pending, job)
	ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
		if (task.Job == pending.UID || task == tasks[0]) && node.Name != "a" {
			return fmt.Errorf("pinned to a")
		}
		return nil
	})
	pendingTasks := podgroup_info.GetTasksToAllocate(pending, ssn.SubGroupOrderFn, ssn.TaskOrderFn, podgroup_info.SimulatedTaskAllocation)
	sn := scenario.NewByNodeScenario(ssn, pending, pendingTasks, tasks[:2], nil)
	result := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Preempt).solve(ssn, sn)
	require.True(t, result.solved)
	require.NotNil(t, result.statement)
	defer result.statement.Discard()
	require.True(t, root.IsMinRequirementSatisfied())
	require.Equal(t, pod_status.Running, tasks[2].Status)
	require.Equal(t, pod_status.Releasing, tasks[0].Status)
	require.Equal(t, pod_status.Releasing, tasks[1].Status)
	require.ElementsMatch(t, tasks[:2], result.victimsTasks)
}

func TestByPodSolverBrokenGangRollbackFreesNodeForOtherVictim(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-a": 2, "node-b": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	gangJob, gangTasks := addGeneratorTestJob(t, ssn, 2, 20, "team-victim", "node-a", "node-b")
	setGeneratorTestMinAvailable(gangJob, 2)
	otherJob, otherTasks := addGeneratorTestJob(t, ssn, 1, 30, "team-victim", "node-a")
	pendingJob := addGeneratorTestPendingJob(t, ssn, 2, 10, "team-pending")
	setGeneratorTestMinAvailable(pendingJob, 2)

	addExplicitJobOrder(ssn, pendingJob, gangJob, otherJob)
	ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
		if (task.Job == pendingJob.UID || task.UID == gangTasks[0].UID) && node.Name != "node-a" {
			return fmt.Errorf("task is pinned to node-a")
		}
		return nil
	})

	victims := make([]*pod_info.PodInfo, 0, len(gangTasks)+len(otherTasks))
	victims = append(victims, gangTasks...)
	victims = append(victims, otherTasks...)

	pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.SimulatedTaskAllocation)
	sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, victims, nil)
	solver := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Preempt)
	result := solver.solve(ssn, sn)

	require.True(t, result.solved)
	require.NotNil(t, result.statement)
	defer result.statement.Discard()

	require.Equal(t, pod_status.Releasing, gangTasks[0].Status)
	require.Equal(t, pod_status.Releasing, gangTasks[1].Status)
	require.Equal(t, pod_status.Pipelined, otherTasks[0].Status)
	require.Equal(t, "node-b", otherTasks[0].NodeName)
	require.ElementsMatch(t, victims, result.victimsTasks)
}

func TestByPodSolverBrokenGangRollsBackAndReallocatesTogether(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-a": 1, "node-b": 1, "node-c": 2})
	require.NoError(t, ssn.InitNodeScoringPool())
	gangJob, gangTasks := addGeneratorTestJob(t, ssn, 2, 20, "team-victim", "node-a", "node-b")
	setGeneratorTestMinAvailable(gangJob, 2)
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")

	addExplicitJobOrder(ssn, pendingJob, gangJob)
	ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
		if task.Job == pendingJob.UID && node.Name != "node-a" {
			return fmt.Errorf("preemptor is pinned to node-a")
		}
		return nil
	})
	ssn.AddSubsetNodesFn(func(podGroup *podgroup_info.PodGroupInfo, _ *subgroup_info.SubGroupInfo,
		_ map[string]*subgroup_info.PodSet, _ []*pod_info.PodInfo, nodeSet node_info.NodeSet,
	) ([]node_info.NodeSet, error) {
		if podGroup.UID != gangJob.UID {
			return []node_info.NodeSet{nodeSet}, nil
		}
		target := "node-c"
		if gangTasks[1].Status == pod_status.Running {
			target = "node-b"
		}
		var filtered node_info.NodeSet
		for _, node := range nodeSet {
			if node.Name == target {
				filtered = append(filtered, node)
			}
		}
		if len(filtered) == 0 {
			return nil, nil
		}
		return []node_info.NodeSet{filtered}, nil
	})

	pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.SimulatedTaskAllocation)
	sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, gangTasks, nil)
	solver := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Preempt)
	result := solver.solve(ssn, sn)

	require.True(t, result.solved)
	require.NotNil(t, result.statement)
	defer result.statement.Discard()

	require.Equal(t, pod_status.Pipelined, gangTasks[0].Status)
	require.Equal(t, "node-c", gangTasks[0].NodeName)
	require.Equal(t, pod_status.Pipelined, gangTasks[1].Status)
	require.Equal(t, "node-c", gangTasks[1].NodeName)
	require.ElementsMatch(t, gangTasks, result.victimsTasks)
}
