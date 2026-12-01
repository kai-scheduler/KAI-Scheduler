// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func TestStatementUnevict(t *testing.T) {
	tests := []struct {
		name          string
		fn            func(t *testing.T, s *Statement, tasks []*pod_info.PodInfo)
		expectedValid []bool
		expectedState []pod_status.PodStatus
	}{
		{
			name: "undoes only the eviction of the given task",
			fn: func(t *testing.T, s *Statement, tasks []*pod_info.PodInfo) {
				evictForTest(t, s, tasks[0])
				evictForTest(t, s, tasks[1])
				evictForTest(t, s, tasks[2])
				require.NoError(t, s.Unevict(tasks[1]))
			},
			expectedValid: []bool{true, false, true, true},
			expectedState: []pod_status.PodStatus{pod_status.Releasing, pod_status.Running, pod_status.Releasing},
		},
		{
			name: "skips an eviction of the same task that was already undone",
			fn: func(t *testing.T, s *Statement, tasks []*pod_info.PodInfo) {
				evictForTest(t, s, tasks[0])
				require.NoError(t, s.Unevict(tasks[0]))
				evictForTest(t, s, tasks[0])
				require.NoError(t, s.Unevict(tasks[0]))
			},
			expectedValid: []bool{false, true, false, true},
			expectedState: []pod_status.PodStatus{pod_status.Running, pod_status.Running, pod_status.Running},
		},
		{
			name: "fails when the task has no eviction in effect",
			fn: func(t *testing.T, s *Statement, tasks []*pod_info.PodInfo) {
				evictForTest(t, s, tasks[0])
				require.NoError(t, s.Unevict(tasks[0]))
				assert.Error(t, s.Unevict(tasks[0]))
				assert.Error(t, s.Unevict(tasks[1]))
			},
			expectedValid: []bool{false, true},
			expectedState: []pod_status.PodStatus{pod_status.Running, pod_status.Running, pod_status.Running},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s, tasks := newUnevictTestStatement()
			test.fn(t, s, tasks)

			actualValid := make([]bool, len(s.operations))
			for i := range s.operations {
				actualValid[i] = s.operationValid(i)
			}
			assert.Equal(t, test.expectedValid, actualValid)
			for i, status := range test.expectedState {
				assert.Equal(t, status, tasks[i].Status, "task %d", i)
			}
		})
	}
}

func newUnevictTestStatement() (*Statement, []*pod_info.PodInfo) {
	jobs := []*jobs_fake.TestJobBasic{
		{
			Name:                "running_job0",
			RequiredGPUsPerTask: 1,
			QueueName:           "queue0",
			Priority:            constants.PriorityTrainNumber,
			Tasks: []*tasks_fake.TestTaskBasic{
				{State: pod_status.Running, NodeName: "node0"},
				{State: pod_status.Running, NodeName: "node0"},
				{State: pod_status.Running, NodeName: "node0"},
			},
		},
	}
	vectorMap := resource_info.NewResourceVectorMap()
	jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(jobs, vectorMap)
	nodesInfoMap := nodes_fake.BuildNodesInfoMap(
		map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 4}}, tasksToNodeMap, nil, vectorMap)
	ssn := &Session{ClusterInfo: &api.ClusterInfo{PodGroupInfos: jobsInfoMap, Nodes: nodesInfoMap}}

	podsByName := jobsInfoMap["running_job0"].GetAllPodsMap()
	var tasks []*pod_info.PodInfo
	for _, name := range []string{"running_job0-0", "running_job0-1", "running_job0-2"} {
		tasks = append(tasks, podsByName[common_info.PodID(name)])
	}

	return &Statement{ssn: ssn, sessionID: "1234"}, tasks
}

func evictForTest(t *testing.T, s *Statement, task *pod_info.PodInfo) {
	t.Helper()
	require.NoError(t, s.Evict(task, "evicting task",
		eviction_info.EvictionMetadata{Action: "action", EvictionGangSize: 1}))
}

func TestStatementUnpipeline(t *testing.T) {
	t.Run("cross-node pipeline then unpipeline restores releasing state and cleans target node", func(t *testing.T) {
		jobs := []*jobs_fake.TestJobBasic{
			{
				Name:                "running_job0",
				RequiredGPUsPerTask: 1,
				QueueName:           "queue0",
				Priority:            constants.PriorityTrainNumber,
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Running, NodeName: "node0"},
				},
			},
		}
		vectorMap := resource_info.NewResourceVectorMap()
		jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(jobs, vectorMap)
		nodesInfoMap := nodes_fake.BuildNodesInfoMap(
			map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 1}, "node1": {GPUs: 1}},
			tasksToNodeMap, nil, vectorMap)
		ssn := &Session{ClusterInfo: &api.ClusterInfo{PodGroupInfos: jobsInfoMap, Nodes: nodesInfoMap}}
		s := ssn.Statement()
		task := jobsInfoMap["running_job0"].GetAllPodsMap()["running_job0-0"]
		originalJobs, originalNodes := extractSessionAssertedData(ssn)

		cp := s.Checkpoint()
		evictForTest(t, s, task)
		require.NoError(t, s.Pipeline(task, "node1", true))
		require.True(t, s.HasValidPipeline(task))
		require.Equal(t, pod_status.Pipelined, task.Status)
		require.Equal(t, "node1", task.NodeName)

		require.NoError(t, s.Unpipeline(task))
		require.False(t, s.HasValidPipeline(task))
		require.Equal(t, pod_status.Releasing, task.Status)
		require.Equal(t, "node0", task.NodeName)
		require.True(t, task.IsVirtualStatus)
		require.NotContains(t, nodesInfoMap["node1"].PodInfos, pod_info.PodKey(task.Pod))
		require.Contains(t, nodesInfoMap["node0"].PodInfos, pod_info.PodKey(task.Pod))
		require.Zero(t, nodesInfoMap["node1"].ReleasingVector.Get(resource_info.GPUIndex))

		require.NoError(t, s.Rollback(cp))
		updatedJobs, updatedNodes := extractSessionAssertedData(ssn)
		assertEqualSessionData(t, updatedJobs, originalJobs, updatedNodes, originalNodes)
	})

	t.Run("same-node pipeline without eviction undo restores releasing record on node", func(t *testing.T) {
		s, tasks := newUnevictTestStatement()
		task := tasks[0]
		node := s.ssn.ClusterInfo.Nodes["node0"]
		originalJobs, originalNodes := extractSessionAssertedData(s.ssn)

		cpInitial := s.Checkpoint()
		evictForTest(t, s, task)
		evictedJobs, evictedNodes := extractSessionAssertedData(s.ssn)
		cpAfterEvict := s.Checkpoint()

		require.NoError(t, s.Pipeline(task, "node0", false))
		require.True(t, s.HasValidPipeline(task))
		require.Equal(t, pod_status.Pipelined, task.Status)

		require.NoError(t, s.Unpipeline(task))
		require.False(t, s.HasValidPipeline(task))
		require.Equal(t, pod_status.Releasing, task.Status)
		require.Equal(t, "node0", task.NodeName)
		nodeTask, found := node.PodInfos[pod_info.PodKey(task.Pod)]
		require.True(t, found)
		require.Equal(t, pod_status.Releasing, nodeTask.Status)

		postUnpipelineJobs, postUnpipelineNodes := extractSessionAssertedData(s.ssn)
		assertEqualSessionData(t, postUnpipelineJobs, evictedJobs, postUnpipelineNodes, evictedNodes)

		require.NoError(t, s.Rollback(cpAfterEvict))
		afterEvictRollbackJobs, afterEvictRollbackNodes := extractSessionAssertedData(s.ssn)
		assertEqualSessionData(t, afterEvictRollbackJobs, evictedJobs, afterEvictRollbackNodes, evictedNodes)

		require.NoError(t, s.Rollback(cpInitial))
		updatedJobs, updatedNodes := extractSessionAssertedData(s.ssn)
		assertEqualSessionData(t, updatedJobs, originalJobs, updatedNodes, originalNodes)
	})

	t.Run("same-node fractional GPU shift then unpipeline restores original gpu group", func(t *testing.T) {
		jobs := []*jobs_fake.TestJobBasic{
			{
				Name:                "running_job0",
				RequiredGPUsPerTask: 0.5,
				QueueName:           "queue0",
				Priority:            constants.PriorityTrainNumber,
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Running, NodeName: "node0", GPUGroups: []string{"gpu-0"}},
				},
			},
		}
		vectorMap := resource_info.NewResourceVectorMap()
		jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(jobs, vectorMap)
		nodesInfoMap := nodes_fake.BuildNodesInfoMap(
			map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 2}},
			tasksToNodeMap, nil, vectorMap)
		ssn := &Session{ClusterInfo: &api.ClusterInfo{PodGroupInfos: jobsInfoMap, Nodes: nodesInfoMap}}
		s := ssn.Statement()
		task := jobsInfoMap["running_job0"].GetAllPodsMap()["running_job0-0"]
		node := nodesInfoMap["node0"]
		originalJobs, originalNodes := extractSessionAssertedData(ssn)

		cp := s.Checkpoint()
		evictForTest(t, s, task)
		task.SetFractionalGpuGroups([]schedulingv1alpha2.FractionalGpuGroup{{ID: "gpu-1"}})
		require.NoError(t, s.Pipeline(task, "node0", true))
		require.True(t, s.HasValidPipeline(task))
		require.Equal(t, pod_status.Pipelined, task.Status)

		require.NoError(t, s.Unpipeline(task))
		require.False(t, s.HasValidPipeline(task))
		require.Equal(t, pod_status.Releasing, task.Status)
		require.Equal(t, []string{"gpu-0"}, task.GPUGroupIDs())
		nodeTask, found := node.PodInfos[pod_info.PodKey(task.Pod)]
		require.True(t, found)
		require.Equal(t, []string{"gpu-0"}, nodeTask.GPUGroupIDs())
		require.Zero(t, node.UsedSharedGPUsMemory["gpu-1"])
		require.Greater(t, node.ReleasingSharedGPUsMemory["gpu-0"], int64(0))

		require.NoError(t, s.Rollback(cp))
		updatedJobs, updatedNodes := extractSessionAssertedData(ssn)
		maps.DeleteFunc(updatedNodes["node0"].gpuSharingNodeInfo.UsedSharedGPUsMemory, func(_ string, v int64) bool { return v == 0 })
		maps.DeleteFunc(updatedNodes["node0"].gpuSharingNodeInfo.ReleasingSharedGPUsMemory, func(_ string, v int64) bool { return v == 0 })
		assertEqualSessionData(t, updatedJobs, originalJobs, updatedNodes, originalNodes)
	})

	t.Run("unpipeline fails when no active pipeline operation exists", func(t *testing.T) {
		s, tasks := newUnevictTestStatement()
		assert.Error(t, s.Unpipeline(tasks[0]))
	})
}

func TestStatementReevict(t *testing.T) {
	s, tasks := newUnevictTestStatement()
	task := tasks[0]
	originalJobs, originalNodes := extractSessionAssertedData(s.ssn)
	cp := s.Checkpoint()

	assert.Error(t, s.Reevict(task))

	evictForTest(t, s, task)
	require.Equal(t, pod_status.Releasing, task.Status)
	// Idempotent when eviction is still active.
	require.NoError(t, s.Reevict(task))

	require.NoError(t, s.Unevict(task))
	require.Equal(t, pod_status.Running, task.Status)
	require.False(t, task.IsVirtualStatus)

	require.NoError(t, s.Reevict(task))
	require.Equal(t, pod_status.Releasing, task.Status)
	require.True(t, task.IsVirtualStatus)

	// Re-applied eviction can be unevicted again.
	require.NoError(t, s.Unevict(task))
	require.Equal(t, pod_status.Running, task.Status)
	require.False(t, task.IsVirtualStatus)

	require.NoError(t, s.Rollback(cp))
	updatedJobs, updatedNodes := extractSessionAssertedData(s.ssn)
	assertEqualSessionData(t, updatedJobs, originalJobs, updatedNodes, originalNodes)
}
