// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func TestRollbackOfSameNodeNumaMoveKeepsEvictedTaskOnNode(t *testing.T) {
	jobs := []*jobs_fake.TestJobBasic{
		{
			Name:                "running_job0",
			RequiredCPUsPerTask: 1,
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
		map[string]nodes_fake.TestNodeBasic{"node0": {CPUMillis: 4000}},
		tasksToNodeMap, nil, vectorMap)
	ssn := &Session{ClusterInfo: &api.ClusterInfo{PodGroupInfos: jobsInfoMap, Nodes: nodesInfoMap}}
	s := ssn.Statement()
	task := jobsInfoMap["running_job0"].GetAllPodsMap()["running_job0-0"]
	node := nodesInfoMap["node0"]

	amount := v1.ResourceList{v1.ResourceCPU: resource.MustParse("1")}
	originalPlacement := pod_info.NUMAPlacement{{ZoneIndex: 0, Amount: amount}}
	task.NUMAPlacement = originalPlacement.Clone()
	node.PodInfos[pod_info.PodKey(task.Pod)].NUMAPlacement = originalPlacement.Clone()
	originalJobs, originalNodes := extractSessionAssertedData(ssn)

	cpInitial := s.Checkpoint()
	require.NoError(t, s.Evict(task, "evicting task",
		eviction_info.EvictionMetadata{Action: "action", EvictionGangSize: 1}))
	evictedJobs, evictedNodes := extractSessionAssertedData(ssn)
	cpAfterEvict := s.Checkpoint()

	task.NUMAPlacement = pod_info.NUMAPlacement{{ZoneIndex: 1, Amount: amount.DeepCopy()}}
	require.NoError(t, s.Pipeline(task, "node0", false))
	require.Equal(t, pod_status.Pipelined, task.Status)

	require.NoError(t, s.Rollback(cpAfterEvict))
	require.Equal(t, pod_status.Releasing, task.Status)
	require.True(t, task.NUMAPlacement.Equal(originalPlacement))
	nodeTask, found := node.PodInfos[pod_info.PodKey(task.Pod)]
	require.True(t, found)
	require.True(t, nodeTask.NUMAPlacement.Equal(originalPlacement))

	postRollbackJobs, postRollbackNodes := extractSessionAssertedData(ssn)
	assertEqualSessionData(t, postRollbackJobs, evictedJobs, postRollbackNodes, evictedNodes)

	require.NoError(t, s.Rollback(cpInitial))
	updatedJobs, updatedNodes := extractSessionAssertedData(ssn)
	assertEqualSessionData(t, updatedJobs, originalJobs, updatedNodes, originalNodes)
}
