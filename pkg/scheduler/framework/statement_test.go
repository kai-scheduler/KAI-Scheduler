// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	resourceapi "k8s.io/api/resource/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	schedulercache "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func TestStatementCommitRecordsOneEvictionEventPerPodGroup(t *testing.T) {
	vectorMap := resource_info.NewResourceVectorMap()
	jobs, tasksToNodes, _ := jobs_fake.BuildJobsAndTasksMaps([]*jobs_fake.TestJobBasic{
		{
			Name:      "victim-a",
			QueueName: "queue0",
			Tasks: []*tasks_fake.TestTaskBasic{
				{State: pod_status.Running, NodeName: "node0"},
				{State: pod_status.Running, NodeName: "node0"},
			},
		},
		{
			Name:      "victim-b",
			QueueName: "queue0",
			Tasks: []*tasks_fake.TestTaskBasic{
				{State: pod_status.Running, NodeName: "node0"},
			},
		},
	}, vectorMap)
	nodes := nodes_fake.BuildNodesInfoMap(map[string]nodes_fake.TestNodeBasic{
		"node0": {CPUMillis: 10000},
	}, tasksToNodes, nil, vectorMap)

	controller := gomock.NewController(t)
	cache := schedulercache.NewMockCache(controller)
	cache.EXPECT().Evict(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(3)
	cache.EXPECT().RecordPodGroupEvictionEvent(jobs["victim-a"], "preempt").Times(1)
	cache.EXPECT().RecordPodGroupEvictionEvent(jobs["victim-b"], "preempt").Times(1)

	session := &Session{ClusterInfo: &api.ClusterInfo{
		SnapshotTime:  time.Now().Add(-time.Hour),
		PodGroupInfos: jobs,
		Nodes:         nodes,
	}, Cache: cache}
	statement := session.Statement()
	for _, job := range jobs {
		for _, task := range job.GetAllPodsMap() {
			require.NoError(t, statement.Evict(task, "evicted", eviction_info.EvictionMetadata{
				Action:           "preempt",
				EvictionGangSize: 3,
			}))
		}
	}

	commitTime := time.Now()
	require.NoError(t, statement.Commit())
	for _, job := range jobs {
		assert.WithinRange(t, *job.LastEvictionTimestamp, commitTime, time.Now(), "eviction time, not session start")
	}
}

func TestStatementCommitRestoresRunningPodWhenRelocationEvictionFails(t *testing.T) {
	vectorMap := resource_info.NewResourceVectorMap()
	jobs, tasksToNodes, _ := jobs_fake.BuildJobsAndTasksMaps([]*jobs_fake.TestJobBasic{
		{
			Name:                "victim",
			QueueName:           "queue0",
			RequiredGPUsPerTask: 1,
			Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "source"}},
		},
	}, vectorMap)
	nodes := nodes_fake.BuildNodesInfoMap(map[string]nodes_fake.TestNodeBasic{
		"source":      {GPUs: 1},
		"destination": {GPUs: 1},
	}, tasksToNodes, nil, vectorMap)
	job := jobs["victim"]
	task := job.GetAllPodsMap()["victim-0"]
	require.NotNil(t, task)

	evictionError := errors.New("eviction failed")
	cache := schedulercache.NewMockCache(gomock.NewController(t))
	cache.EXPECT().Evict(task.Pod, job, gomock.Any(), gomock.Any()).Return(evictionError)
	var publishedPipeline bool
	cache.EXPECT().TaskPipelined(task, gomock.Any()).Do(func(*pod_info.PodInfo, string) {
		publishedPipeline = true
	}).MaxTimes(1)

	session := &Session{ClusterInfo: &api.ClusterInfo{PodGroupInfos: jobs, Nodes: nodes}, Cache: cache}
	allocatedGPUs := 1.0
	session.AddEventHandler(&EventHandler{
		AllocateFunc: func(event *Event) {
			allocatedGPUs += event.Task.AcceptedResourceVector.Get(resource_info.GPUIndex)
		},
		DeallocateFunc: func(event *Event) {
			allocatedGPUs -= event.Task.AcceptedResourceVector.Get(resource_info.GPUIndex)
		},
	})

	statement := session.Statement()
	require.NoError(t, statement.Evict(task, "relocate", eviction_info.EvictionMetadata{}))
	require.NoError(t, statement.Pipeline(task, "destination", true))
	require.Equal(t, pod_status.Pipelined, task.Status)
	require.Equal(t, 1.0, allocatedGPUs)

	require.ErrorIs(t, statement.Commit(), evictionError)

	assert.Equal(t, pod_status.Running.String(), task.Status.String(), "task status in the session")
	assert.Equal(t, "source", task.NodeName)
	key := pod_info.PodKey(task.Pod)
	if sourceTask := nodes["source"].PodInfos[key]; assert.NotNil(t, sourceTask) {
		assert.Equal(t, pod_status.Running.String(), sourceTask.Status.String(), "task status on the source node")
	}
	assert.NotContains(t, nodes["destination"].PodInfos, key)
	assert.Equal(t, 1.0, allocatedGPUs)
	assert.False(t, publishedPipeline, "the failed move should not publish a pipeline")
}

func TestStatementCommitCancelsPlacementOnNodeWithFailedEviction(t *testing.T) {
	vectorMap := resource_info.NewResourceVectorMap()
	jobs, tasksToNodes, _ := jobs_fake.BuildJobsAndTasksMaps([]*jobs_fake.TestJobBasic{
		{Name: "other-victim", RequiredGPUsPerTask: 1, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "other-source"}}},
		{Name: "victim", RequiredGPUsPerTask: 2, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "source"}}},
		{Name: "replacement", RequiredGPUsPerTask: 1, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}},
		{Name: "unrelated", RequiredGPUsPerTask: 1, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}},
	}, vectorMap)
	nodes := nodes_fake.BuildNodesInfoMap(map[string]nodes_fake.TestNodeBasic{
		"other-source": {GPUs: 1},
		"source":       {GPUs: 2},
		"free":         {GPUs: 1},
	}, tasksToNodes, nil, vectorMap)
	otherVictim := jobs["other-victim"].GetAllPodsMap()["other-victim-0"]
	victim := jobs["victim"].GetAllPodsMap()["victim-0"]
	replacement := jobs["replacement"].GetAllPodsMap()["replacement-0"]
	unrelated := jobs["unrelated"].GetAllPodsMap()["unrelated-0"]

	evictionError := errors.New("eviction failed")
	cache := schedulercache.NewMockCache(gomock.NewController(t))
	cache.EXPECT().Evict(otherVictim.Pod, jobs["other-victim"], gomock.Any(), gomock.Any()).Return(nil)
	cache.EXPECT().RecordPodGroupEvictionEvent(jobs["other-victim"], "reclaim")
	cache.EXPECT().Evict(victim.Pod, jobs["victim"], gomock.Any(), gomock.Any()).Return(evictionError)
	cache.EXPECT().Bind(gomock.Any(), "free", gomock.Any(), gomock.Any()).Return(nil)

	session := &Session{ClusterInfo: &api.ClusterInfo{PodGroupInfos: jobs, Nodes: nodes}, Cache: cache}
	statement := session.Statement()
	metadata := eviction_info.EvictionMetadata{Action: "reclaim"}
	require.NoError(t, statement.Evict(otherVictim, "reclaim", metadata))
	require.NoError(t, statement.Evict(victim, "reclaim", metadata))
	require.NoError(t, statement.Pipeline(otherVictim, "source", true))
	require.NoError(t, statement.Pipeline(replacement, "source", true))
	require.NoError(t, statement.Allocate(unrelated, "free"))

	require.ErrorIs(t, statement.Commit(), evictionError)

	assert.Equal(t, pod_status.Releasing, otherVictim.Status)
	assert.False(t, otherVictim.IsVirtualStatus)
	assert.Equal(t, "other-source", otherVictim.NodeName)
	assert.Equal(t, pod_status.Running, victim.Status)
	assert.Equal(t, pod_status.Pending, replacement.Status)
	assert.Empty(t, replacement.NodeName)
	assert.NotContains(t, nodes["source"].PodInfos, pod_info.PodKey(replacement.Pod))
	assert.Equal(t, "free", unrelated.NodeName)
	assert.Equal(t, pod_status.Binding, jobs["unrelated"].GetAllPodsMap()["unrelated-0"].Status)
}

func TestStatement_Evict_Unevict(t *testing.T) {
	type args struct {
		jobName common_info.PodGroupID
		podName common_info.PodID
	}
	type expected struct {
		jobGpuAllocation float64
		usedGpuOnNode    float64
	}
	tests := []struct {
		name         string
		testMetadata nodes_fake.TestClusterTopology
		args         args
		expected     expected
	}{
		{
			"Running pod evict/unevict",
			nodes_fake.TestClusterTopology{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:    pod_status.Running,
								NodeName: "node0",
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
				},
			},
			args{
				jobName: "running_job0",
				podName: "running_job0-0",
			},
			expected{
				jobGpuAllocation: 1,
				usedGpuOnNode:    1,
			},
		},
		{
			"Running fractional pod evict/unevict",
			nodes_fake.TestClusterTopology{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 0.5,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Running,
								NodeName:  "node0",
								GPUGroups: []string{"1"},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
				},
			},
			args{
				jobName: "running_job0",
				podName: "running_job0-0",
			},
			expected{
				jobGpuAllocation: 0.5,
				usedGpuOnNode:    0,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(tt.testMetadata.Jobs, vectorMap)
			nodesInfoMap := nodes_fake.BuildNodesInfoMap(tt.testMetadata.Nodes, tasksToNodeMap, nil, vectorMap)
			ssn := &Session{
				ClusterInfo: &api.ClusterInfo{},
			}
			ssn.ClusterInfo.PodGroupInfos = jobsInfoMap
			ssn.ClusterInfo.Nodes = nodesInfoMap

			s := &Statement{
				operations: []Operation{},
				ssn:        ssn,
				sessionID:  "1234",
			}

			originalTask := jobsInfoMap[tt.args.jobName].GetAllPodsMap()[tt.args.podName].Clone()
			originalJob := jobsInfoMap[tt.args.jobName].Clone()
			originalNodeInfo := extractNodeAssertedInfo(nodesInfoMap[originalTask.NodeName])

			if err := s.Evict(originalTask, "eviction message", eviction_info.EvictionMetadata{
				Action:           "action",
				EvictionGangSize: 1,
			}); err != nil {
				t.Errorf("Evict() error = %v", err)
			}
			if err := s.undoOperation(0); err != nil {
				t.Errorf("unevict() error = %v", err)
			}

			actualTask := ssn.ClusterInfo.PodGroupInfos[tt.args.jobName].GetAllPodsMap()[tt.args.podName]
			assert.Equal(t, actualTask.NodeName, originalTask.NodeName)
			assert.Equal(t, actualTask.Status, originalTask.Status)
			assert.Equal(t, actualTask.GpuRequirement, originalTask.GpuRequirement)
			assert.Equal(t, actualTask.ResReqVector, originalTask.ResReqVector)
			assert.Equal(t, actualTask.GPUGroupIDs(), originalTask.GPUGroupIDs())

			actualJob := ssn.ClusterInfo.PodGroupInfos[tt.args.jobName]
			assert.Equal(t, originalJob.AllocatedVector, actualJob.AllocatedVector)
			assert.Equal(t, tt.expected.jobGpuAllocation, actualJob.AllocatedVector.Get(resource_info.GPUIndex))

			actualNodeInfo := extractNodeAssertedInfo(nodesInfoMap[actualTask.NodeName])
			originalNodeInfo.assertEqual(t, actualNodeInfo)
			assert.Equal(t, tt.expected.usedGpuOnNode, actualNodeInfo.used.Get(resource_info.GPUIndex))
		})
	}
}

func TestStatement_Evict(t *testing.T) {
	type args struct {
		jobName common_info.PodGroupID
		podName common_info.PodID
	}
	type expected struct {
		err              error
		jobGpuAllocation float64
	}
	type originalState struct {
		task *pod_info.PodInfo
		job  *podgroup_info.PodGroupInfo
		node *nodeAssertedInfo
	}
	tests := []struct {
		name         string
		testMetadata nodes_fake.TestClusterTopology
		args         args
		expected     expected
	}{
		{
			"Pending job eviction",
			nodes_fake.TestClusterTopology{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "pending_job0",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
				},
			},
			args{
				jobName: "pending_job0",
				podName: "pending_job0-0",
			},
			expected{
				err:              fmt.Errorf("node doesn't exist in sesssion: <>"),
				jobGpuAllocation: 0,
			},
		},
		{
			"Running job eviction",
			nodes_fake.TestClusterTopology{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:    pod_status.Running,
								NodeName: "node0",
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
				},
			},
			args{
				jobName: "running_job0",
				podName: "running_job0-0",
			},
			expected{
				err:              nil,
				jobGpuAllocation: 1,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(tt.testMetadata.Jobs, vectorMap)
			nodesInfoMap := nodes_fake.BuildNodesInfoMap(tt.testMetadata.Nodes, tasksToNodeMap, nil, vectorMap)
			task := jobsInfoMap[tt.args.jobName].GetAllPodsMap()[tt.args.podName]

			s := &Statement{
				operations: []Operation{},
				ssn: &Session{
					ClusterInfo: &api.ClusterInfo{
						PodGroupInfos: jobsInfoMap,
						Nodes:         nodesInfoMap,
					},
				},
				sessionID: "1234",
			}

			dataBeforeEvict := originalState{
				task: task.Clone(),
				job:  jobsInfoMap[tt.args.jobName].Clone(),
			}
			if task.NodeName != "" {
				dataBeforeEvict.node = extractNodeAssertedInfo(nodesInfoMap[task.NodeName])
			}

			err := s.Evict(task, "message", eviction_info.EvictionMetadata{
				Action:           "action",
				EvictionGangSize: 1,
			})
			if err != tt.expected.err && tt.expected.err.Error() != err.Error() {
				t.Errorf("Evict() expected error = %v, actual error %v", tt.expected.err, err)
			}
			if err != nil {
				return
			}

			validateEvictedTask(t, s.ssn, tt.args.jobName, tt.args.podName, dataBeforeEvict.task)
			validateEvictedJob(t, s.ssn, tt.args.jobName,
				dataBeforeEvict.task, dataBeforeEvict.job, buildGpuVector(vectorMap, tt.expected.jobGpuAllocation))
			validateEvictedFromNode(t, nodesInfoMap[task.NodeName], dataBeforeEvict.node,
				dataBeforeEvict.task.ResReqVector, dataBeforeEvict.task.VectorMap)
		})
	}
}

func TestStatement_Evict_Undo_Undo(t *testing.T) {
	type args struct {
		jobName common_info.PodGroupID
		podName common_info.PodID
	}
	type expected struct {
		err              error
		jobGpuAllocation float64
	}
	type originalState struct {
		task *pod_info.PodInfo
		job  *podgroup_info.PodGroupInfo
		node *nodeAssertedInfo
	}
	tests := []struct {
		name         string
		testMetadata nodes_fake.TestClusterTopology
		args         args
		expected     expected
	}{
		{
			"Pending job eviction undo undo",
			nodes_fake.TestClusterTopology{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "pending_job0",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
				},
			},
			args{
				jobName: "pending_job0",
				podName: "pending_job0-0",
			},
			expected{
				err:              fmt.Errorf("node doesn't exist in sesssion: <>"),
				jobGpuAllocation: 0,
			},
		},
		{
			"Running job eviction undo undo",
			nodes_fake.TestClusterTopology{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:    pod_status.Running,
								NodeName: "node0",
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
				},
			},
			args{
				jobName: "running_job0",
				podName: "running_job0-0",
			},
			expected{
				err:              nil,
				jobGpuAllocation: 1,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(tt.testMetadata.Jobs, vectorMap)
			nodesInfoMap := nodes_fake.BuildNodesInfoMap(tt.testMetadata.Nodes, tasksToNodeMap, nil, vectorMap)
			task := jobsInfoMap[tt.args.jobName].GetAllPodsMap()[tt.args.podName]

			s := &Statement{
				operations: []Operation{},
				ssn: &Session{
					ClusterInfo: &api.ClusterInfo{
						PodGroupInfos: jobsInfoMap,
						Nodes:         nodesInfoMap,
					},
				},
				sessionID: "1234",
			}

			dataBeforeEvict := originalState{
				task: task.Clone(),
				job:  jobsInfoMap[tt.args.jobName].Clone(),
			}
			if task.NodeName != "" {
				dataBeforeEvict.node = extractNodeAssertedInfo(nodesInfoMap[task.NodeName])
			}

			err := s.Evict(task, "message", eviction_info.EvictionMetadata{
				Action:           "action",
				EvictionGangSize: 1,
			})
			if err != tt.expected.err && tt.expected.err.Error() != err.Error() {
				t.Errorf("Evict() expected error = %v, actual error %v", tt.expected.err, err)
			}
			if err != nil {
				return
			}
			if err = s.undoOperation(0); err != nil {
				t.Errorf("unevict() error = %v", err)
			}
			if err = s.undoOperation(1); err != nil {
				t.Errorf("unevict() error = %v", err)
			}

			validateEvictedTask(t, s.ssn, tt.args.jobName, tt.args.podName, dataBeforeEvict.task)
			validateEvictedJob(t, s.ssn, tt.args.jobName,
				dataBeforeEvict.task, dataBeforeEvict.job, buildGpuVector(vectorMap, tt.expected.jobGpuAllocation))
			validateEvictedFromNode(t, nodesInfoMap[task.NodeName], dataBeforeEvict.node,
				dataBeforeEvict.task.ResReqVector, dataBeforeEvict.task.VectorMap)
		})
	}
}

func TestStatement_Pipeline_Unpipeline(t *testing.T) {
	type args struct {
		jobName        common_info.PodGroupID
		podName        common_info.PodID
		nodeToPipeline string
	}
	type expected struct {
		jobGpuAllocated             float64
		usedGpuOnPipelineOriginNode float64
		usedGpuOnPipelinedNode      float64
	}
	tests := []struct {
		name         string
		testMetadata nodes_fake.TestClusterTopology
		args         args
		expected     expected
	}{
		{
			"basic pipeline/unpipeline",
			nodes_fake.TestClusterTopology{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "pending_job0",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:    pod_status.Running,
								NodeName: "node0",
							},
							{
								State:    pod_status.Running,
								NodeName: "node0",
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
				},
			},
			args{
				jobName:        "pending_job0",
				podName:        "pending_job0-0",
				nodeToPipeline: "node0",
			},
			expected{
				jobGpuAllocated:             0,
				usedGpuOnPipelineOriginNode: 0,
				usedGpuOnPipelinedNode:      2,
			},
		},
		{
			"pipeline/unpipeline for running pod",
			nodes_fake.TestClusterTopology{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "pending_job0",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:    pod_status.Running,
								NodeName: "node1",
							},
						},
					},
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:    pod_status.Running,
								NodeName: "node0",
							},
							{
								State:    pod_status.Running,
								NodeName: "node0",
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
					"node1": {
						GPUs: 1,
					},
				},
			},
			args{
				jobName:        "pending_job0",
				podName:        "pending_job0-0",
				nodeToPipeline: "node0",
			},
			expected{
				jobGpuAllocated:             1,
				usedGpuOnPipelineOriginNode: 1,
				usedGpuOnPipelinedNode:      2,
			},
		},
		{
			"pipeline/unpipeline for fractional running pod",
			nodes_fake.TestClusterTopology{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "pending_job0",
						RequiredGPUsPerTask: 0.5,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Running,
								NodeName:  "node1",
								GPUGroups: []string{"0"},
							},
						},
					},
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 0.5,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:     pod_status.Running,
								NodeName:  "node0",
								GPUGroups: []string{"0"},
							},
							{
								State:     pod_status.Running,
								NodeName:  "node0",
								GPUGroups: []string{"1"},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
					"node1": {
						GPUs: 1,
					},
				},
			},
			args{
				jobName:        "pending_job0",
				podName:        "pending_job0-0",
				nodeToPipeline: "node0",
			},
			expected{
				jobGpuAllocated:             0.5,
				usedGpuOnPipelineOriginNode: 0,
				usedGpuOnPipelinedNode:      0,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(tt.testMetadata.Jobs, vectorMap)
			nodesInfoMap := nodes_fake.BuildNodesInfoMap(tt.testMetadata.Nodes, tasksToNodeMap, nil, vectorMap)
			ssn := &Session{
				ClusterInfo: &api.ClusterInfo{},
			}
			ssn.ClusterInfo.PodGroupInfos = jobsInfoMap
			ssn.ClusterInfo.Nodes = nodesInfoMap

			s := &Statement{
				operations: []Operation{},
				ssn:        ssn,
				sessionID:  "1234",
			}

			pipelinedTask := jobsInfoMap[tt.args.jobName].GetAllPodsMap()[tt.args.podName]

			originalPipelineJob := jobsInfoMap[tt.args.jobName].Clone()
			originalPipelineTask := pipelinedTask.Clone()

			var originalPipelinedNodeInfo *nodeAssertedInfo
			if pipelinedTask.NodeName != "" {
				originalPipelinedNodeInfo = extractNodeAssertedInfo(nodesInfoMap[pipelinedTask.NodeName])
			}
			originalPipelinedToNodeInfo := extractNodeAssertedInfo(nodesInfoMap[tt.args.nodeToPipeline])

			if err := s.Pipeline(pipelinedTask, tt.args.nodeToPipeline, pipelinedTask.NodeName == ""); err != nil {
				t.Errorf("Pipeline() error = %v", err)
			}
			if err := s.undoOperation(0); err != nil {
				t.Errorf("unpipeline() error = %v", err)
			}

			actualTask := ssn.ClusterInfo.PodGroupInfos[tt.args.jobName].GetAllPodsMap()[tt.args.podName]
			assert.Equal(t, actualTask.NodeName, originalPipelineTask.NodeName)
			assert.Equal(t, actualTask.Status, originalPipelineTask.Status)
			assert.Equal(t, actualTask.GpuRequirement, originalPipelineTask.GpuRequirement)
			assert.Equal(t, actualTask.ResReqVector, originalPipelineTask.ResReqVector)
			assert.Equal(t, actualTask.GPUGroupIDs(), originalPipelineTask.GPUGroupIDs())

			actualPipelinedJob := ssn.ClusterInfo.PodGroupInfos[tt.args.jobName]
			assert.Equal(t, originalPipelineJob.AllocatedVector, actualPipelinedJob.AllocatedVector)
			assert.Equal(t, tt.expected.jobGpuAllocated, actualPipelinedJob.AllocatedVector.Get(resource_info.GPUIndex))

			if pipelinedTask.NodeName != "" {
				pipelinedFromNodeInfo := extractNodeAssertedInfo(nodesInfoMap[pipelinedTask.NodeName])
				originalPipelinedNodeInfo.assertEqual(t, pipelinedFromNodeInfo)
				assert.Equal(t, tt.expected.usedGpuOnPipelineOriginNode, originalPipelinedNodeInfo.used.Get(resource_info.GPUIndex))
			}
			pipelinedToNodeInfo := extractNodeAssertedInfo(nodesInfoMap[tt.args.nodeToPipeline])
			originalPipelinedToNodeInfo.assertEqual(t, pipelinedToNodeInfo)
			assert.Equal(t, tt.expected.usedGpuOnPipelinedNode, originalPipelinedToNodeInfo.used.Get(resource_info.GPUIndex))
		})
	}
}

func TestStatement_Pipeline(t *testing.T) {
	type args struct {
		jobName         common_info.PodGroupID
		podName         common_info.PodID
		nodeToPipeline  string
		canUndoEviction bool
	}
	type expected struct {
		err              error
		jobGpuAllocation float64
	}
	type originalState struct {
		task     *pod_info.PodInfo
		job      *podgroup_info.PodGroupInfo
		fromNode *nodeAssertedInfo
		toNode   *nodeAssertedInfo
	}
	tests := []struct {
		name         string
		testMetadata nodes_fake.TestClusterTopology
		args         args
		expected     expected
	}{
		{
			"Pending job pipeline",
			nodes_fake.TestClusterTopology{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "pending_job0",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
					{
						Name:                "releasing_job1",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:    pod_status.Releasing,
								NodeName: "node0",
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 1,
					},
				},
			},
			args{
				jobName:         "pending_job0",
				podName:         "pending_job0-0",
				nodeToPipeline:  "node0",
				canUndoEviction: false,
			},
			expected{
				err:              nil,
				jobGpuAllocation: 0,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(tt.testMetadata.Jobs, vectorMap)
			nodesInfoMap := nodes_fake.BuildNodesInfoMap(tt.testMetadata.Nodes, tasksToNodeMap, nil, vectorMap)
			pipelinedTask := jobsInfoMap[tt.args.jobName].GetAllPodsMap()[tt.args.podName]

			s := &Statement{
				operations: []Operation{},
				ssn: &Session{
					ClusterInfo: &api.ClusterInfo{
						PodGroupInfos: jobsInfoMap,
						Nodes:         nodesInfoMap,
					},
				},
				sessionID: "1234",
			}

			dataBeforeEvict := originalState{
				task:   pipelinedTask.Clone(),
				job:    jobsInfoMap[tt.args.jobName].Clone(),
				toNode: extractNodeAssertedInfo(nodesInfoMap[tt.args.nodeToPipeline]),
			}
			if pipelinedTask.NodeName != "" {
				dataBeforeEvict.fromNode = extractNodeAssertedInfo(nodesInfoMap[pipelinedTask.NodeName])
			}

			err := s.Pipeline(pipelinedTask, tt.args.nodeToPipeline, tt.args.canUndoEviction)
			if err != tt.expected.err && tt.expected.err.Error() != err.Error() {
				t.Errorf("Pipeline() expected error = %v, actual error %v", tt.expected.err, err)
			}
			if err != nil {
				return
			}

			validatePipelinedTask(t, s.ssn, tt.args.jobName, tt.args.podName, tt.args.nodeToPipeline,
				dataBeforeEvict.task)
			validatePipelinedJob(t, s.ssn, tt.args.jobName, dataBeforeEvict.task, dataBeforeEvict.job,
				buildGpuVector(vectorMap, tt.expected.jobGpuAllocation))

			if dataBeforeEvict.task.NodeName != tt.args.nodeToPipeline {
				validateEvictedFromNode(t, nodesInfoMap[pipelinedTask.NodeName], dataBeforeEvict.fromNode,
					dataBeforeEvict.task.ResReqVector, dataBeforeEvict.task.VectorMap)
				validatePipelinedToNode(t, nodesInfoMap[tt.args.nodeToPipeline], dataBeforeEvict.toNode,
					dataBeforeEvict.task.ResReqVector, dataBeforeEvict.task.VectorMap)
			}
		})
	}
}

func TestStatement_Pipeline_Undo_Undo(t *testing.T) {
	type args struct {
		jobName         common_info.PodGroupID
		podName         common_info.PodID
		nodeToPipeline  string
		canUndoEviction bool
	}
	type expected struct {
		err              error
		jobGpuAllocation float64
	}
	type originalState struct {
		task     *pod_info.PodInfo
		job      *podgroup_info.PodGroupInfo
		fromNode *nodeAssertedInfo
		toNode   *nodeAssertedInfo
	}
	tests := []struct {
		name         string
		testMetadata nodes_fake.TestClusterTopology
		args         args
		expected     expected
	}{
		{
			"Pending job pipeline",
			nodes_fake.TestClusterTopology{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "pending_job0",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
					{
						Name:                "releasing_job1",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State:    pod_status.Releasing,
								NodeName: "node0",
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 1,
					},
				},
			},
			args{
				jobName:         "pending_job0",
				podName:         "pending_job0-0",
				nodeToPipeline:  "node0",
				canUndoEviction: false,
			},
			expected{
				err:              nil,
				jobGpuAllocation: 0,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(tt.testMetadata.Jobs, vectorMap)
			nodesInfoMap := nodes_fake.BuildNodesInfoMap(tt.testMetadata.Nodes, tasksToNodeMap, nil, vectorMap)
			pipelinedTask := jobsInfoMap[tt.args.jobName].GetAllPodsMap()[tt.args.podName]

			s := &Statement{
				operations: []Operation{},
				ssn: &Session{
					ClusterInfo: &api.ClusterInfo{
						PodGroupInfos: jobsInfoMap,
						Nodes:         nodesInfoMap,
					},
				},
				sessionID: "1234",
			}

			dataBeforeEvict := originalState{
				task:   pipelinedTask.Clone(),
				job:    jobsInfoMap[tt.args.jobName].Clone(),
				toNode: extractNodeAssertedInfo(nodesInfoMap[tt.args.nodeToPipeline]),
			}
			if pipelinedTask.NodeName != "" {
				dataBeforeEvict.fromNode = extractNodeAssertedInfo(nodesInfoMap[pipelinedTask.NodeName])
			}

			err := s.Pipeline(pipelinedTask, tt.args.nodeToPipeline, tt.args.canUndoEviction)
			if err != tt.expected.err && tt.expected.err.Error() != err.Error() {
				t.Errorf("Pipeline() expected error = %v, actual error %v", tt.expected.err, err)
			}
			if err != nil {
				return
			}

			if err = s.undoOperation(0); err != nil {
				t.Errorf("unpipeline() error = %v", err)
			}
			if err = s.undoOperation(1); err != nil {
				t.Errorf("undo unpipeline() error = %v", err)
			}

			validatePipelinedTask(t, s.ssn, tt.args.jobName, tt.args.podName, tt.args.nodeToPipeline,
				dataBeforeEvict.task)
			validatePipelinedJob(t, s.ssn, tt.args.jobName, dataBeforeEvict.task, dataBeforeEvict.job,
				buildGpuVector(vectorMap, tt.expected.jobGpuAllocation))

			if dataBeforeEvict.task.NodeName != tt.args.nodeToPipeline {
				validateEvictedFromNode(t, nodesInfoMap[pipelinedTask.NodeName], dataBeforeEvict.fromNode,
					dataBeforeEvict.task.ResReqVector, dataBeforeEvict.task.VectorMap)
				validatePipelinedToNode(t, nodesInfoMap[tt.args.nodeToPipeline], dataBeforeEvict.toNode,
					dataBeforeEvict.task.ResReqVector, dataBeforeEvict.task.VectorMap)
			}
		})
	}
}

func TestStatement_Allocate_Unallocate(t *testing.T) {
	type args struct {
		jobName        common_info.PodGroupID
		podName        common_info.PodID
		nodeToPipeline string
	}
	type expected struct {
		jobGpuAllocated float64
		usedGpuOnNode   float64
	}
	tests := []struct {
		name         string
		testMetadata nodes_fake.TestClusterTopology
		args         args
		expected     expected
	}{
		{
			"basic allocate/unallocate",
			nodes_fake.TestClusterTopology{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "pending_job0",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
				},
			},
			args{
				jobName:        "pending_job0",
				podName:        "pending_job0-0",
				nodeToPipeline: "node0",
			},
			expected{
				jobGpuAllocated: 0,
				usedGpuOnNode:   0,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(tt.testMetadata.Jobs, vectorMap)
			nodesInfoMap := nodes_fake.BuildNodesInfoMap(tt.testMetadata.Nodes, tasksToNodeMap, nil, vectorMap)
			ssn := &Session{
				ClusterInfo: &api.ClusterInfo{},
			}
			ssn.ClusterInfo.PodGroupInfos = jobsInfoMap
			ssn.ClusterInfo.Nodes = nodesInfoMap

			s := &Statement{
				operations: []Operation{},
				ssn:        ssn,
				sessionID:  "1234",
			}

			allocateTask := jobsInfoMap[tt.args.jobName].GetAllPodsMap()[tt.args.podName]

			originalAllocateJob := jobsInfoMap[tt.args.jobName].Clone()
			originalAllocateTask := allocateTask.Clone()
			originalNodeInfo := extractNodeAssertedInfo(nodesInfoMap[tt.args.nodeToPipeline])

			for i := 0; i < 10; i++ {
				if err := s.Allocate(allocateTask, tt.args.nodeToPipeline); err != nil {
					t.Errorf("Evict() error = %v", err)
				}
				if err := s.undoOperation(len(s.operations) - 1); err != nil {
					t.Errorf("unevict() error = %v", err)
				}
			}

			actualAllocatedTask := ssn.ClusterInfo.PodGroupInfos[tt.args.jobName].GetAllPodsMap()[tt.args.podName]
			assert.Equal(t, actualAllocatedTask.NodeName, originalAllocateTask.NodeName)
			assert.Equal(t, actualAllocatedTask.Status, originalAllocateTask.Status)
			assert.Equal(t, actualAllocatedTask.GpuRequirement, originalAllocateTask.GpuRequirement)
			assert.Equal(t, actualAllocatedTask.ResReqVector, originalAllocateTask.ResReqVector)
			assert.Equal(t, actualAllocatedTask.GPUGroupIDs(), originalAllocateTask.GPUGroupIDs())

			actualAllocatedJob := ssn.ClusterInfo.PodGroupInfos[tt.args.jobName]
			assert.Equal(t, originalAllocateJob.AllocatedVector, actualAllocatedJob.AllocatedVector)
			assert.Equal(t, tt.expected.jobGpuAllocated, actualAllocatedJob.AllocatedVector.Get(resource_info.GPUIndex))

			actualNodeInfo := extractNodeAssertedInfo(nodesInfoMap[tt.args.nodeToPipeline])
			originalNodeInfo.assertEqual(t, actualNodeInfo)
			assert.Equal(t, tt.expected.usedGpuOnNode, actualNodeInfo.used.Get(resource_info.GPUIndex))
		})
	}
}

func TestStatement_Allocate(t *testing.T) {
	type args struct {
		jobName         common_info.PodGroupID
		podName         common_info.PodID
		nodeToAllocate  string
		canUndoEviction bool
	}
	type expected struct {
		err              error
		jobGpuAllocation float64
	}
	type originalState struct {
		task   *pod_info.PodInfo
		job    *podgroup_info.PodGroupInfo
		toNode *nodeAssertedInfo
	}
	tests := []struct {
		name         string
		testMetadata nodes_fake.TestClusterTopology
		args         args
		expected     expected
	}{
		{
			"Pending job allocate",
			nodes_fake.TestClusterTopology{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "pending_job0",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
					"node1": {
						GPUs: 2,
					},
				},
			},
			args{
				jobName:         "pending_job0",
				podName:         "pending_job0-0",
				nodeToAllocate:  "node1",
				canUndoEviction: false,
			},
			expected{
				err:              nil,
				jobGpuAllocation: 1,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(tt.testMetadata.Jobs, vectorMap)
			nodesInfoMap := nodes_fake.BuildNodesInfoMap(tt.testMetadata.Nodes, tasksToNodeMap, nil, vectorMap)
			allocatedTask := jobsInfoMap[tt.args.jobName].GetAllPodsMap()[tt.args.podName]

			s := &Statement{
				operations: []Operation{},
				ssn: &Session{
					ClusterInfo: &api.ClusterInfo{
						PodGroupInfos: jobsInfoMap,
						Nodes:         nodesInfoMap,
					},
				},
				sessionID: "1234",
			}

			dataBeforeEvict := originalState{
				task:   allocatedTask.Clone(),
				job:    jobsInfoMap[tt.args.jobName].Clone(),
				toNode: extractNodeAssertedInfo(nodesInfoMap[tt.args.nodeToAllocate]),
			}

			err := s.Allocate(allocatedTask, tt.args.nodeToAllocate)
			if err != tt.expected.err &&
				(err == nil || tt.expected.err == nil || tt.expected.err.Error() != err.Error()) {
				t.Errorf("Allocate() expected error = %v, actual error %v", tt.expected.err, err)
			}
			if err != nil {
				return
			}

			validateAllocatedTask(t, s.ssn, tt.args.jobName, tt.args.podName, tt.args.nodeToAllocate,
				dataBeforeEvict.task)
			validateAllocatedJob(t, s.ssn, tt.args.jobName, dataBeforeEvict.task, dataBeforeEvict.job,
				buildGpuVector(vectorMap, tt.expected.jobGpuAllocation))
			validateAllocatedToNode(t, nodesInfoMap[tt.args.nodeToAllocate], dataBeforeEvict.toNode,
				dataBeforeEvict.task.ResReqVector, dataBeforeEvict.task.VectorMap)
		})
	}
}

func TestStatement_Allocate_Undo_Undo(t *testing.T) {
	type args struct {
		jobName         common_info.PodGroupID
		podName         common_info.PodID
		nodeToAllocate  string
		canUndoEviction bool
	}
	type expected struct {
		err              error
		jobGpuAllocation float64
	}
	type originalState struct {
		task   *pod_info.PodInfo
		job    *podgroup_info.PodGroupInfo
		toNode *nodeAssertedInfo
	}
	tests := []struct {
		name         string
		testMetadata nodes_fake.TestClusterTopology
		args         args
		expected     expected
	}{
		{
			"Pending job allocate",
			nodes_fake.TestClusterTopology{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "pending_job0",
						RequiredGPUsPerTask: 1,
						QueueName:           "queue0",
						Priority:            constants.PriorityTrainNumber,
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
					"node1": {
						GPUs: 2,
					},
				},
			},
			args{
				jobName:         "pending_job0",
				podName:         "pending_job0-0",
				nodeToAllocate:  "node1",
				canUndoEviction: false,
			},
			expected{
				err:              nil,
				jobGpuAllocation: 1,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(tt.testMetadata.Jobs, vectorMap)
			nodesInfoMap := nodes_fake.BuildNodesInfoMap(tt.testMetadata.Nodes, tasksToNodeMap, nil, vectorMap)
			allocatedTask := jobsInfoMap[tt.args.jobName].GetAllPodsMap()[tt.args.podName]

			s := &Statement{
				operations: []Operation{},
				ssn: &Session{
					ClusterInfo: &api.ClusterInfo{
						PodGroupInfos: jobsInfoMap,
						Nodes:         nodesInfoMap,
					},
				},
				sessionID: "1234",
			}

			dataBeforeEvict := originalState{
				task:   allocatedTask.Clone(),
				job:    jobsInfoMap[tt.args.jobName].Clone(),
				toNode: extractNodeAssertedInfo(nodesInfoMap[tt.args.nodeToAllocate]),
			}

			err := s.Allocate(allocatedTask, tt.args.nodeToAllocate)
			if err != tt.expected.err &&
				(err == nil || tt.expected.err == nil || tt.expected.err.Error() != err.Error()) {
				t.Errorf("Allocate() expected error = %v, actual error %v", tt.expected.err, err)
			}
			if err != nil {
				return
			}
			if err = s.undoOperation(0); err != nil {
				t.Errorf("unallocate() error = %v", err)
			}
			if err = s.undoOperation(1); err != nil {
				t.Errorf("undo unallocate() error = %v", err)
			}

			validateAllocatedTask(t, s.ssn, tt.args.jobName, tt.args.podName, tt.args.nodeToAllocate,
				dataBeforeEvict.task)
			validateAllocatedJob(t, s.ssn, tt.args.jobName, dataBeforeEvict.task, dataBeforeEvict.job,
				buildGpuVector(vectorMap, tt.expected.jobGpuAllocation))
			validateAllocatedToNode(t, nodesInfoMap[tt.args.nodeToAllocate], dataBeforeEvict.toNode,
				dataBeforeEvict.task.ResReqVector, dataBeforeEvict.task.VectorMap)
		})
	}
}

func newMockAllocation(device string) *resourceapi.AllocationResult {
	return &resourceapi.AllocationResult{
		Devices: resourceapi.DeviceAllocationResult{
			Results: []resourceapi.DeviceRequestAllocationResult{
				{Request: "req0", Driver: "gpu.example.com", Pool: "pool0", Device: device},
			},
		},
	}
}

// TestStatement_Evict_Undo_Undo_DRA_ResourceClaimInfo verifies that the
// evict → undo → undo (re-evict) sequence does not corrupt the
// ResourceClaimInfo captured by the original evict's reverse closure.
func TestStatement_Evict_Undo_Undo_DRA_ResourceClaimInfo(t *testing.T) {
	clusterTopology := nodes_fake.TestClusterTopology{
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:                "running_job0",
				RequiredGPUsPerTask: 1,
				QueueName:           "queue0",
				Priority:            constants.PriorityTrainNumber,
				Tasks: []*tasks_fake.TestTaskBasic{
					{
						State:    pod_status.Running,
						NodeName: "node0",
					},
				},
			},
		},
		Nodes: map[string]nodes_fake.TestNodeBasic{
			"node0": {GPUs: 2},
		},
	}

	vectorMap := resource_info.NewResourceVectorMap()
	jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(clusterTopology.Jobs, vectorMap)
	nodesInfoMap := nodes_fake.BuildNodesInfoMap(clusterTopology.Nodes, tasksToNodeMap, nil, vectorMap)
	task := jobsInfoMap["running_job0"].GetAllPodsMap()["running_job0-0"]

	task.ResourceClaimInfo = bindrequest_info.ResourceClaimInfo{
		"claim1": &schedulingv1alpha2.ResourceClaimAllocation{
			Name:       "claim1",
			Allocation: newMockAllocation("gpu-0"),
		},
	}

	ssn := &Session{
		ClusterInfo: &api.ClusterInfo{
			PodGroupInfos: jobsInfoMap,
			Nodes:         nodesInfoMap,
		},
	}

	// Simulate DRA plugin event handlers.
	// DeallocateFunc: nils Allocation through the pointer (like deallocateResourceClaim).
	// AllocateFunc: only recovers from memory when existing Allocation is non-nil
	// (like allocateResourceClaim line 291). Without a real DRA allocator, a nil
	// existing allocation means the claim stays unallocated — exposing the corruption.
	ssn.AddEventHandler(&EventHandler{
		DeallocateFunc: func(event *Event) {
			for _, claimInfo := range event.Task.ResourceClaimInfo {
				if claimInfo != nil {
					claimInfo.Allocation = nil
				}
			}
		},
		AllocateFunc: func(event *Event) {
			for name, claimInfo := range event.Task.ResourceClaimInfo {
				if claimInfo != nil && claimInfo.Allocation != nil {
					event.Task.ResourceClaimInfo[name] = &schedulingv1alpha2.ResourceClaimAllocation{
						Name:       name,
						Allocation: newMockAllocation("gpu-0"),
					}
				}
			}
		},
	})

	s := &Statement{
		operations: []Operation{},
		ssn:        ssn,
		sessionID:  "1234",
	}

	// Evict (op[0])
	err := s.Evict(task, "message", eviction_info.EvictionMetadata{
		Action:           "action",
		EvictionGangSize: 1,
	})
	assert.NoError(t, err)

	// Undo evict (op[1]) — unevict aliases previousRCI onto task, AllocateFunc replaces entries
	err = s.undoOperation(0)
	assert.NoError(t, err)

	// Undo the undo (op[2], op[3]) — re-evict. DeallocateFunc corrupts the original closure's RCI.
	err = s.undoOperation(1)
	assert.NoError(t, err)

	// Undo the original evict again (op[0] is valid). revOp_0 runs unevict with the now-corrupted
	// previousResourceClaimInfo. AllocateFunc sees nil Allocation and cannot recover from memory.
	err = s.undoOperation(0)
	assert.NoError(t, err)

	for name, claim := range task.ResourceClaimInfo {
		assert.NotNilf(t, claim, "ResourceClaimInfo[%s] should not be nil", name)
		if claim != nil {
			assert.NotNilf(t, claim.Allocation,
				"ResourceClaimInfo[%s].Allocation should not be nil after evict/undo/undo roundtrip", name)
		}
	}
}

// TestStatement_Pipeline_Undo_Undo_DRA_ResourceClaimInfo verifies that the
// pipeline → undo → undo (re-pipeline) sequence preserves the original
// ResourceClaimInfo in the pipeline closure, not stale data from a later
// AllocateFunc call.
func TestStatement_Pipeline_Undo_Undo_DRA_ResourceClaimInfo(t *testing.T) {
	clusterTopology := nodes_fake.TestClusterTopology{
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:                "pending_job0",
				RequiredGPUsPerTask: 1,
				QueueName:           "queue0",
				Priority:            constants.PriorityTrainNumber,
				Tasks: []*tasks_fake.TestTaskBasic{
					{
						State: pod_status.Pending,
					},
				},
			},
		},
		Nodes: map[string]nodes_fake.TestNodeBasic{
			"node0": {GPUs: 2},
		},
	}

	vectorMap := resource_info.NewResourceVectorMap()
	jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(clusterTopology.Jobs, vectorMap)
	nodesInfoMap := nodes_fake.BuildNodesInfoMap(clusterTopology.Nodes, tasksToNodeMap, nil, vectorMap)
	task := jobsInfoMap["pending_job0"].GetAllPodsMap()["pending_job0-0"]

	task.ResourceClaimInfo = bindrequest_info.ResourceClaimInfo{
		"claim1": &schedulingv1alpha2.ResourceClaimAllocation{
			Name:       "claim1",
			Allocation: newMockAllocation("original-gpu"),
		},
	}

	ssn := &Session{
		ClusterInfo: &api.ClusterInfo{
			PodGroupInfos: jobsInfoMap,
			Nodes:         nodesInfoMap,
		},
	}

	// Track the device name seen by DeallocateFunc on every call. After the
	// final unpipeline the restored RCI should carry the original allocation
	// ("original-gpu"), not a stale one injected by a later AllocateFunc.
	var lastDeallocatedDevice string
	ssn.AddEventHandler(&EventHandler{
		DeallocateFunc: func(event *Event) {
			for _, claimInfo := range event.Task.ResourceClaimInfo {
				if claimInfo != nil {
					if claimInfo.Allocation != nil && len(claimInfo.Allocation.Devices.Results) > 0 {
						lastDeallocatedDevice = claimInfo.Allocation.Devices.Results[0].Device
					}
					claimInfo.Allocation = nil
				}
			}
		},
		AllocateFunc: func(event *Event) {
			for name := range event.Task.ResourceClaimInfo {
				event.Task.ResourceClaimInfo[name] = &schedulingv1alpha2.ResourceClaimAllocation{
					Name:       name,
					Allocation: newMockAllocation("fresh-gpu"),
				}
			}
		},
	})

	s := &Statement{
		operations: []Operation{},
		ssn:        ssn,
		sessionID:  "1234",
	}

	// Pipeline (op[0])
	err := s.Pipeline(task, "node0", false)
	assert.NoError(t, err)

	// Undo pipeline (op[1]) — unpipeline restores RCI, DeallocateFunc nils allocations
	err = s.undoOperation(0)
	assert.NoError(t, err)

	// Undo the undo (op[2], op[3]) — re-pipeline. AllocateFunc replaces entries.
	err = s.undoOperation(1)
	assert.NoError(t, err)

	// Undo the original pipeline again (op[0] is valid). unpipeline should restore
	// from the original previousRCI ("original-gpu"), not the re-pipeline's data.
	lastDeallocatedDevice = ""
	err = s.undoOperation(0)
	assert.NoError(t, err)

	assert.Equal(t, "original-gpu", lastDeallocatedDevice,
		"unpipeline should restore the original allocation, not a stale one from a later AllocateFunc")
}

// TestStatement_Allocate_Undo_Undo_DRA_ResourceClaimInfo verifies that DRA
// resource claims survive an allocate → undo → undo (re-allocate) cycle.
// Unlike evict/pipeline, allocate does not capture previousResourceClaimInfo
// in a closure, so there is no aliasing bug — this test guards against
// regressions in the allocate/unallocate event-handler interaction.
func TestStatement_Allocate_Undo_Undo_DRA_ResourceClaimInfo(t *testing.T) {
	clusterTopology := nodes_fake.TestClusterTopology{
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:                "pending_job0",
				RequiredGPUsPerTask: 1,
				QueueName:           "queue0",
				Priority:            constants.PriorityTrainNumber,
				Tasks: []*tasks_fake.TestTaskBasic{
					{
						State: pod_status.Pending,
					},
				},
			},
		},
		Nodes: map[string]nodes_fake.TestNodeBasic{
			"node0": {GPUs: 2},
		},
	}

	vectorMap := resource_info.NewResourceVectorMap()
	jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(clusterTopology.Jobs, vectorMap)
	nodesInfoMap := nodes_fake.BuildNodesInfoMap(clusterTopology.Nodes, tasksToNodeMap, nil, vectorMap)
	task := jobsInfoMap["pending_job0"].GetAllPodsMap()["pending_job0-0"]

	task.ResourceClaimInfo = bindrequest_info.ResourceClaimInfo{
		"claim1": &schedulingv1alpha2.ResourceClaimAllocation{
			Name:       "claim1",
			Allocation: newMockAllocation("gpu-0"),
		},
	}

	ssn := &Session{
		ClusterInfo: &api.ClusterInfo{
			PodGroupInfos: jobsInfoMap,
			Nodes:         nodesInfoMap,
		},
	}

	ssn.AddEventHandler(&EventHandler{
		DeallocateFunc: func(event *Event) {
			for _, claimInfo := range event.Task.ResourceClaimInfo {
				if claimInfo != nil {
					claimInfo.Allocation = nil
				}
			}
		},
		AllocateFunc: func(event *Event) {
			for name := range event.Task.ResourceClaimInfo {
				event.Task.ResourceClaimInfo[name] = &schedulingv1alpha2.ResourceClaimAllocation{
					Name:       name,
					Allocation: newMockAllocation("gpu-0"),
				}
			}
		},
	})

	s := &Statement{
		operations: []Operation{},
		ssn:        ssn,
		sessionID:  "1234",
	}

	// Allocate (op[0]) — AllocateFunc sets claims
	err := s.Allocate(task, "node0")
	assert.NoError(t, err)
	for name, claim := range task.ResourceClaimInfo {
		assert.NotNilf(t, claim.Allocation,
			"ResourceClaimInfo[%s].Allocation should not be nil after allocate", name)
	}

	// Undo allocate (op[1]) — unallocate calls DeallocateFunc
	err = s.undoOperation(0)
	assert.NoError(t, err)
	for name, claim := range task.ResourceClaimInfo {
		assert.Nilf(t, claim.Allocation,
			"ResourceClaimInfo[%s].Allocation should be nil after unallocate", name)
	}

	// Undo the undo (op[2], op[3]) — re-allocate, AllocateFunc sets claims again.
	// allocateOperation stores task.Clone() as taskInfo, so the redo operates on
	// the clone; verify the sequence completes without errors.
	err = s.undoOperation(1)
	assert.NoError(t, err)
}

func TestStatement_Pipeline_TaskNotInJob(t *testing.T) {
	// Pipeline must stop before mutating the task or node when UpdateTaskStatus detects an
	// inconsistent session.
	testMetadata := nodes_fake.TestClusterTopology{
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:                "pending_job0",
				RequiredGPUsPerTask: 1,
				QueueName:           "queue0",
				Priority:            constants.PriorityTrainNumber,
				Tasks: []*tasks_fake.TestTaskBasic{
					{
						State: pod_status.Pending,
					},
				},
			},
		},
		Nodes: map[string]nodes_fake.TestNodeBasic{
			"node0": {
				GPUs: 1,
			},
		},
	}
	vectorMap := resource_info.NewResourceVectorMap()
	jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(testMetadata.Jobs, vectorMap)
	nodesInfoMap := nodes_fake.BuildNodesInfoMap(testMetadata.Nodes, tasksToNodeMap, nil, vectorMap)

	staleTask := jobsInfoMap["pending_job0"].GetAllPodsMap()["pending_job0-0"].Clone()
	staleTask.UID = common_info.PodID("stale-uid-not-in-job")

	s := &Statement{
		operations: []Operation{},
		ssn: &Session{
			ClusterInfo: &api.ClusterInfo{
				PodGroupInfos: jobsInfoMap,
				Nodes:         nodesInfoMap,
			},
		},
		sessionID: "1234",
	}
	nodeBefore := extractNodeAssertedInfo(nodesInfoMap["node0"])

	err := s.Pipeline(staleTask, "node0", false)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to find task")
	assert.Equal(t, pod_status.Pending, staleTask.Status, "task status must not change")
	assert.Equal(t, "", staleTask.NodeName, "task must not be assigned a node")
	assert.False(t, staleTask.IsVirtualStatus, "task must not be marked virtual")
	assert.Empty(t, s.operations, "no operation must be recorded for a failed pipeline")
	assert.NotContains(t, nodesInfoMap["node0"].PodInfos, pod_info.PodKey(staleTask.Pod), "task must not be added to the node")
	assert.Equal(t, nodeBefore, extractNodeAssertedInfo(nodesInfoMap["node0"]), "node accounting must not change")
}
