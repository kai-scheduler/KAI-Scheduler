// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package consolidation_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/integration_tests/integration_tests_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/topology_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	kaiv1alpha1 "github.com/kai-scheduler/api/kai/v1alpha1"
	corev1 "k8s.io/api/core/v1"
)

func TestConsolidationRelocatesSameSessionAllocation(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	topology := getConsolidateTestsMetadata()[0].TestTopologyBasic
	topology.Jobs[1].Tasks[0].State = pod_status.Pending
	topology.Jobs[1].Tasks[0].NodeName = ""
	topology.Mocks.CacheRequirements = &test_utils.CacheMocking{}

	ssn := test_utils.BuildSession(topology, gomock.NewController(t))
	small := ssn.ClusterInfo.PodGroupInfos["running_job1"].GetAllPodsMap()["running_job1-0"]
	uid := small.Pod.UID
	ssn.AddNodeOrderFn(func(_ *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
		if node.Name == "node1" {
			return 100, nil
		}
		return 0, nil
	})
	ssn.AddConsolidationVictimFilterFn(func(_, victim *podgroup_info.PodGroupInfo) bool {
		return victim.UID == small.Job
	})

	consolidating := false
	ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
		if consolidating && task.Job == small.Job && node.Name == "node1" {
			return fmt.Errorf("small Pod must relocate during consolidation")
		}
		if task.Job == "pending_job0" && node.Name != "node1" {
			return fmt.Errorf("large Pod requires node1")
		}
		return nil
	})
	var calls []string
	cacheMock := ssn.Cache.(*cache.MockCache)
	cacheMock.EXPECT().Bind(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(task *pod_info.PodInfo, _ string, _ map[string]string, _ cache.NUMAPrediction) error {
			if task.Pod.UID != uid {
				return fmt.Errorf("unexpected bind UID %s", task.Pod.UID)
			}
			calls = append(calls, "Bind")
			return nil
		}).AnyTimes()
	cacheMock.EXPECT().Evict(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(pod *corev1.Pod, _ *podgroup_info.PodGroupInfo, metadata eviction_info.EvictionMetadata, _ string) error {
			if pod.UID != uid || metadata.Action != "consolidation" {
				return fmt.Errorf("unexpected eviction %s %s", pod.UID, metadata.Action)
			}
			calls = append(calls, "Evict")
			return nil
		}).AnyTimes()
	cacheMock.EXPECT().TaskPipelined(gomock.Any(), gomock.Any()).AnyTimes()
	allocate.New().Execute(ssn)
	small = ssn.ClusterInfo.PodGroupInfos["running_job1"].GetAllPodsMap()["running_job1-0"]
	require.Contains(t, []pod_status.PodStatus{pod_status.Allocated, pod_status.Binding}, small.Status)
	require.Equal(t, "node1", small.NodeName)

	consolidating = true
	consolidation.New().Execute(ssn)
	small = ssn.ClusterInfo.PodGroupInfos["running_job1"].GetAllPodsMap()["running_job1-0"]
	require.Equal(t, pod_status.Pipelined, small.Status)
	require.Equal(t, "node0", small.NodeName)
	require.Equal(t, uid, small.Pod.UID)
	t.Logf("cache call sequence for original UID %s: %v", uid, calls)
	require.Empty(t, calls, "want no external effects for relocated Pod")
}

func TestConsolidateIntegrationTest(t *testing.T) {
	integration_tests_utils.RunTests(t, getConsolidateTestsMetadata())
}

func TestConsolidationHonorsMinRuntime(t *testing.T) {
	metadata := getConsolidateTestsMetadata()[0]
	metadata.TestTopologyBasic.Name = "minimum runtime prevents consolidation of fragmented running jobs"
	metadata.Queues[0].ConsolidationMinRuntime = &v1.Duration{Duration: time.Hour}
	metadata.JobExpectedResults["running_job1"] = test_utils.TestExpectedResultBasic{
		NodeName: "node1", GPUsRequired: 1, Status: pod_status.Running,
	}
	metadata.JobExpectedResults["pending_job0"] = test_utils.TestExpectedResultBasic{
		GPUsRequired: 2, Status: pod_status.Pending,
	}
	metadata.Mocks.CacheRequirements = &test_utils.CacheMocking{}
	integration_tests_utils.RunTests(t, []integration_tests_utils.TestTopologyMetadata{metadata})
}

func getConsolidateTestsMetadata() []integration_tests_utils.TestTopologyMetadata {
	return []integration_tests_utils.TestTopologyMetadata{
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "1 train job of 1 GPU running on node0, 1 train job of 1 GPU running on node 0, 1 pending job of 2 GPUs - consolidate",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "node0",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "running_job1",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "node1",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "pending_job0",
						RequiredGPUsPerTask: 2,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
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
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 1,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						NodeName:     "node0",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"running_job1": {
						NodeName:     "node0",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"pending_job0": {
						NodeName:     "node1",
						GPUsRequired: 2,
						Status:       pod_status.Running,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      2,
						NumberOfCacheEvictions:  1,
						NumberOfPipelineActions: 2,
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "1 build job of 1 GPU running on node0, 1 build job of 1 GPU running on node 0, 1 pending job of 2 GPUs - don't consolidate",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job0",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "node0",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "running_job1",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityBuildNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "node1",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "pending_job0",
						RequiredGPUsPerTask: 2,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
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
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 1,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job0": {
						NodeName:     "node0",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"running_job1": {
						NodeName:     "node1",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"pending_job0": {
						GPUsRequired: 2,
						Status:       pod_status.Pending,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:     0,
						NumberOfCacheEvictions: 0,
					},
				},
			},
			RoundsUntilMatch: 1,
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "topology consolidation with required - simple",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job_zone1_rack1",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "zone1-rack1",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "running_job_zone1_rack2",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "zone1-rack2",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "running_job_zone1_rack3",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "zone1-rack3",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "running_job_zone2_rack1",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "zone2-rack1",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "running_job_zone2_rack2",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "zone2-rack2",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "running_job_zone2_rack3",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "zone2-rack3",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "pending_job0",
						RequiredGPUsPerTask: 3,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
							{
								State: pod_status.Pending,
							},
						},
						RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
							&topology_info.TopologyConstraintInfo{
								Topology:      "cluster-topology",
								RequiredLevel: "zone",
							},
						),
					},
				},
				Topologies: []*kaiv1alpha1.Topology{
					{
						ObjectMeta: v1.ObjectMeta{
							Name: "cluster-topology",
						},
						Spec: kaiv1alpha1.TopologySpec{
							Levels: []kaiv1alpha1.TopologyLevel{
								{
									NodeLabel: "zone",
								},
								{
									NodeLabel: "rack",
								},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"zone1-rack1": {
						GPUs: 3,
						Labels: map[string]string{
							"zone": "zone1",
							"rack": "rack1",
						},
					},
					"zone1-rack2": {
						GPUs: 3,
						Labels: map[string]string{
							"zone": "zone1",
							"rack": "rack2",
						},
					},
					"zone1-rack3": {
						GPUs: 3,
						Labels: map[string]string{
							"zone": "zone1",
							"rack": "rack3",
						},
					},
					"zone2-rack1": {
						GPUs: 3,
						Labels: map[string]string{
							"zone": "zone2",
							"rack": "rack1",
						},
					},
					"zone2-rack2": {
						GPUs: 3,
						Labels: map[string]string{
							"zone": "zone2",
							"rack": "rack2",
						},
					},
					"zone2-rack3": {
						GPUs: 3,
						Labels: map[string]string{
							"zone": "zone2",
							"rack": "rack3",
						},
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 1,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job_zone1_rack1": {
						NodeName:     "zone1-rack1",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"running_job_zone1_rack2": {
						NodeName:     "zone1-rack2",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"running_job_zone1_rack3": {
						NodeName:     "zone1-rack3",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"running_job_zone2_rack1": {
						NodeName:     "zone2-rack1",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"running_job_zone2_rack2": {
						NodeName:     "zone1-rack1",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"running_job_zone2_rack3": {
						NodeName:     "zone1-rack1",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"pending_job0": {
						GPUsRequired: 6,
						Status:       pod_status.Running,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      5,
						NumberOfCacheEvictions:  2,
						NumberOfPipelineActions: 4,
					},
				},
			},
		},
		{
			TestTopologyBasic: test_utils.TestTopologyBasic{
				Name: "required topology consolidation with non-feasible nodes",
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:                "running_job_zone1_rack1",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "zone1-rack1",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "running_job_zone1_rack2",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "zone1-rack2",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "running_job_zone1_rack3",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "zone1-rack3",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "running_job_zone2_rack1",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "zone2-rack1",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "running_job_zone2_rack2",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "zone2-rack2",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "running_job_zone2_rack3",
						RequiredGPUsPerTask: 1,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								NodeName: "zone2-rack3",
								State:    pod_status.Running,
							},
						},
					}, {
						Name:                "pending_job0",
						RequiredGPUsPerTask: 3,
						Priority:            constants.PriorityTrainNumber,
						QueueName:           "queue0",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								State: pod_status.Pending,
							},
							{
								State: pod_status.Pending,
							},
						},
						RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
							&topology_info.TopologyConstraintInfo{
								Topology:      "cluster-topology",
								RequiredLevel: "zone",
							},
						),
					},
				},
				Topologies: []*kaiv1alpha1.Topology{
					{
						ObjectMeta: v1.ObjectMeta{
							Name: "cluster-topology",
						},
						Spec: kaiv1alpha1.TopologySpec{
							Levels: []kaiv1alpha1.TopologyLevel{
								{
									NodeLabel: "zone",
								},
								{
									NodeLabel: "rack",
								},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"zone1-rack1": {
						GPUs: 3,
						Labels: map[string]string{
							"zone": "zone1",
							"rack": "rack1",
						},
					},
					"zone1-rack2": {
						GPUs: 3,
						Labels: map[string]string{
							"zone": "zone1",
							"rack": "rack2",
						},
					},
					"zone1-rack3": {
						GPUs: 3,
						Labels: map[string]string{
							"zone": "zone1",
							"rack": "rack3",
						},
					},
					"zone2-rack1": {
						GPUs: 3,
						Labels: map[string]string{
							"zone": "zone2",
							"rack": "rack1",
						},
					},
					"zone2-rack2": {
						GPUs: 3,
						Labels: map[string]string{
							"zone": "zone2",
							"rack": "rack2",
						},
					},
					"zone2-rack3": {
						GPUs: 3,
						Labels: map[string]string{
							"zone": "zone2",
							"rack": "rack3",
						},
					},
					"sneaky-node": {
						GPUs: 0,
						Labels: map[string]string{
							"zone": "zone2",
							"rack": "rack3",
						},
					},
				},
				Queues: []test_utils.TestQueueBasic{
					{
						Name:         "queue0",
						DeservedGPUs: 1,
					},
				},
				JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
					"running_job_zone1_rack1": {
						NodeName:     "zone1-rack1",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"running_job_zone1_rack2": {
						NodeName:     "zone1-rack2",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"running_job_zone1_rack3": {
						NodeName:     "zone1-rack3",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"running_job_zone2_rack1": {
						NodeName:     "zone2-rack1",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"running_job_zone2_rack2": {
						NodeName:     "zone1-rack1",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"running_job_zone2_rack3": {
						NodeName:     "zone1-rack1",
						GPUsRequired: 1,
						Status:       pod_status.Running,
					},
					"pending_job0": {
						GPUsRequired: 6,
						Status:       pod_status.Running,
					},
				},
				Mocks: &test_utils.TestMock{
					CacheRequirements: &test_utils.CacheMocking{
						NumberOfCacheBinds:      5,
						NumberOfCacheEvictions:  2,
						NumberOfPipelineActions: 4,
					},
				},
			},
		},
	}
}
