// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package dynamicresources_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	. "go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"
	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/dynamic-resource-allocation/cel"
	"k8s.io/dynamic-resource-allocation/structured"

	featuregates "github.com/kai-scheduler/KAI-scheduler/pkg/common/feature_gates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/dra_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	"github.com/kai-scheduler/api/constants"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestStatementAllocateRollback_WithDRAClaims(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	type testMetadata struct {
		name     string
		topology test_utils.TestTopologyBasic
		nodeName string
	}

	for i, test := range []testMetadata{
		{
			name: "Allocate then rollback pod with DRA claim",
			topology: test_utils.TestTopologyBasic{
				Queues: []test_utils.TestQueueBasic{
					{Name: "q-1"},
				},
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-test",
						Namespace: "test",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:               "task-1",
								State:              pod_status.Pending,
								ResourceClaimNames: []string{"gpu-claim"},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 1,
					},
				},
				TestDRAObjects: dra_fake.TestDRAObjects{
					DeviceClasses: []string{"nvidia.com/gpu"},
					ResourceSlices: []*dra_fake.TestResourceSlice{
						{
							Name:            "node0-gpu",
							DeviceClassName: "nvidia.com/gpu",
							NodeName:        "node0",
							Count:           1,
						},
					},
					ResourceClaims: []*dra_fake.TestResourceClaim{
						{
							Name:            "gpu-claim",
							Namespace:       "test",
							DeviceClassName: "nvidia.com/gpu",
							Count:           1,
							Labels: map[string]string{
								constants.DefaultQueueLabel: "q-1",
							},
						},
					},
				},
			},
			nodeName: "node0",
		},
		{
			name: "Allocate then rollback pod with multiple DRA claims",
			topology: test_utils.TestTopologyBasic{
				Queues: []test_utils.TestQueueBasic{
					{Name: "q-1"},
				},
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-test",
						Namespace: "test",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:               "task-1",
								State:              pod_status.Pending,
								ResourceClaimNames: []string{"gpu-claim-1", "gpu-claim-2"},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
				},
				TestDRAObjects: dra_fake.TestDRAObjects{
					DeviceClasses: []string{"nvidia.com/gpu"},
					ResourceSlices: []*dra_fake.TestResourceSlice{
						{
							Name:            "node0-gpu",
							DeviceClassName: "nvidia.com/gpu",
							NodeName:        "node0",
							Count:           2,
						},
					},
					ResourceClaims: []*dra_fake.TestResourceClaim{
						{
							Name:            "gpu-claim-1",
							Namespace:       "test",
							DeviceClassName: "nvidia.com/gpu",
							Count:           1,
							Labels: map[string]string{
								constants.DefaultQueueLabel: "q-1",
							},
						},
						{
							Name:            "gpu-claim-2",
							Namespace:       "test",
							DeviceClassName: "nvidia.com/gpu",
							Count:           1,
							Labels: map[string]string{
								constants.DefaultQueueLabel: "q-1",
							},
						},
					},
				},
			},
			nodeName: "node0",
		},
		{
			name: "Allocate then rollback pod where claim is already allocated to another pod (shared claim)",
			topology: test_utils.TestTopologyBasic{
				Queues: []test_utils.TestQueueBasic{
					{Name: "q-1"},
				},
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-other",
						Namespace: "test",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:               "other-task",
								State:              pod_status.Running,
								NodeName:           "node0",
								ResourceClaimNames: []string{"shared-gpu-claim"},
							},
						},
					},
					{
						Name:      "job-test",
						Namespace: "test",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:               "task-1",
								State:              pod_status.Pending,
								ResourceClaimNames: []string{"shared-gpu-claim"},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 1,
					},
				},
				TestDRAObjects: dra_fake.TestDRAObjects{
					DeviceClasses: []string{"nvidia.com/gpu"},
					ResourceSlices: []*dra_fake.TestResourceSlice{
						{
							Name:            "node0-gpu",
							DeviceClassName: "nvidia.com/gpu",
							NodeName:        "node0",
							Count:           1,
						},
					},
					ResourceClaims: []*dra_fake.TestResourceClaim{
						{
							Name:            "shared-gpu-claim",
							Namespace:       "test",
							DeviceClassName: "nvidia.com/gpu",
							Count:           1,
							Labels: map[string]string{
								constants.DefaultQueueLabel: "q-1",
							},
							ClaimStatus: &resourceapi.ResourceClaimStatus{
								Allocation: &resourceapi.AllocationResult{
									Devices: resourceapi.DeviceAllocationResult{
										Results: []resourceapi.DeviceRequestAllocationResult{
											{
												Request: "gpu",
												Driver:  "gpu.resource.k8s.io",
												Pool:    "node0",
												Device:  "gpu-0",
											},
										},
									},
								},
								ReservedFor: []resourceapi.ResourceClaimConsumerReference{
									{
										Resource: "pods",
										Name:     "job-other-other-task",
										UID:      "other-pod-uid",
									},
								},
							},
						},
					},
				},
			},
			nodeName: "node0",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Logf("Running test number: %d, test name: %s", i, test.name)

			ssn := setupTestSession(t, test.topology, controller)
			task := getTaskByStatus(t, ssn, "job-test", pod_status.Pending)

			stmt := ssn.Statement()
			cp := stmt.Checkpoint()

			initialState := captureTaskState(task)
			expectedClaimCount := len(test.topology.TestDRAObjects.ResourceClaims)
			assert.Equal(t, expectedClaimCount, initialState.claimInfoCount, "Task should have ResourceClaimInfo entries for each claim")

			err := stmt.Allocate(task, test.nodeName)
			assert.NoError(t, err)

			assert.Equal(t, test.nodeName, task.NodeName)
			assert.Equal(t, pod_status.Allocated, task.Status)
			assert.Equal(t, initialState.claimInfoCount, len(task.ResourceClaimInfo))
			assertClaimAllocationsExist(t, task)

			err = stmt.Rollback(cp)
			assert.NoError(t, err)

			assertTaskStateRestored(t, task, initialState, "rollback")
		})
	}
}

func TestStatementEvictUnevict_WithDRAClaims(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	type testMetadata struct {
		name                string
		topology            test_utils.TestTopologyBasic
		bindRequest         *schedulingv1alpha2.BindRequest
		bindRequestNodeName string
	}

	for i, test := range []testMetadata{
		{
			name: "Evict then unevict running pod with DRA claim",
			topology: test_utils.TestTopologyBasic{
				Queues: []test_utils.TestQueueBasic{
					{Name: "q-1"},
				},
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "test-job",
						Namespace: "test",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:               "test-task",
								State:              pod_status.Running,
								NodeName:           "node0",
								ResourceClaimNames: []string{"gpu-claim"},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 1,
					},
				},
				TestDRAObjects: dra_fake.TestDRAObjects{
					DeviceClasses: []string{"nvidia.com/gpu"},
					ResourceSlices: []*dra_fake.TestResourceSlice{
						{
							Name:            "node0-gpu",
							DeviceClassName: "nvidia.com/gpu",
							NodeName:        "node0",
							Count:           1,
						},
					},
					ResourceClaims: []*dra_fake.TestResourceClaim{
						{
							Name:            "gpu-claim",
							Namespace:       "test",
							DeviceClassName: "nvidia.com/gpu",
							Count:           1,
							Labels: map[string]string{
								constants.DefaultQueueLabel: "q-1",
							},
							ClaimStatus: &resourceapi.ResourceClaimStatus{
								Allocation: &resourceapi.AllocationResult{
									Devices: resourceapi.DeviceAllocationResult{
										Results: []resourceapi.DeviceRequestAllocationResult{
											{
												Request: "gpu",
												Driver:  "gpu.resource.k8s.io",
												Pool:    "node0",
												Device:  "gpu-0",
											},
										},
									},
								},
								ReservedFor: []resourceapi.ResourceClaimConsumerReference{
									{
										Resource: "pods",
										Name:     "job-running-task-running",
										UID:      "running-pod-uid",
									},
								},
							},
						},
					},
				},
			},
		},
		{
			name: "Evict then unevict running pod with shared DRA claim (multiple consumers)",
			topology: test_utils.TestTopologyBasic{
				Queues: []test_utils.TestQueueBasic{
					{Name: "q-1"},
				},
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-other",
						Namespace: "test",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:               "task-other",
								State:              pod_status.Running,
								NodeName:           "node0",
								ResourceClaimNames: []string{"shared-gpu-claim"},
							},
						},
					},
					{
						Name:      "test-job",
						Namespace: "test",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:               "test-task",
								State:              pod_status.Running,
								NodeName:           "node0",
								ResourceClaimNames: []string{"shared-gpu-claim"},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 1,
					},
				},
				TestDRAObjects: dra_fake.TestDRAObjects{
					DeviceClasses: []string{"nvidia.com/gpu"},
					ResourceSlices: []*dra_fake.TestResourceSlice{
						{
							Name:            "node0-gpu",
							DeviceClassName: "nvidia.com/gpu",
							NodeName:        "node0",
							Count:           1,
						},
					},
					ResourceClaims: []*dra_fake.TestResourceClaim{
						{
							Name:            "shared-gpu-claim",
							Namespace:       "test",
							DeviceClassName: "nvidia.com/gpu",
							Count:           1,
							Labels: map[string]string{
								constants.DefaultQueueLabel: "q-1",
							},
							ClaimStatus: &resourceapi.ResourceClaimStatus{
								Allocation: &resourceapi.AllocationResult{
									Devices: resourceapi.DeviceAllocationResult{
										Results: []resourceapi.DeviceRequestAllocationResult{
											{
												Request: "gpu",
												Driver:  "gpu.resource.k8s.io",
												Pool:    "node0",
												Device:  "gpu-0",
											},
										},
									},
								},
								ReservedFor: []resourceapi.ResourceClaimConsumerReference{
									{
										Resource: "pods",
										Name:     "job-other-task-other",
										UID:      "other-pod-uid",
									},
									{
										Resource: "pods",
										Name:     "job-running-task-running",
										UID:      "running-pod-uid",
									},
								},
							},
						},
					},
				},
			},
		},
		{
			name: "Evict then unevict pod in Binding state with BindRequest and DRA claim",
			bindRequest: &schedulingv1alpha2.BindRequest{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-bind-request",
					Namespace: "test",
				},
				Spec: schedulingv1alpha2.BindRequestSpec{
					PodName:      "test-pod",
					SelectedNode: "node0",
					ResourceClaimAllocations: []schedulingv1alpha2.ResourceClaimAllocation{
						{
							Name: "gpu-claim",
							Allocation: &resourceapi.AllocationResult{
								Devices: resourceapi.DeviceAllocationResult{
									Results: []resourceapi.DeviceRequestAllocationResult{
										{
											Request: "gpu",
											Driver:  "gpu.resource.k8s.io",
											Pool:    "node0",
											Device:  "gpu-0",
										},
									},
								},
							},
						},
					},
				},
			},
			bindRequestNodeName: "node0",
			topology: test_utils.TestTopologyBasic{
				Queues: []test_utils.TestQueueBasic{
					{Name: "q-1"},
				},
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "test-job",
						Namespace: "test",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:               "test-task",
								State:              pod_status.Binding,
								NodeName:           "node0",
								ResourceClaimNames: []string{"gpu-claim"},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 1,
					},
				},
				TestDRAObjects: dra_fake.TestDRAObjects{
					DeviceClasses: []string{"nvidia.com/gpu"},
					ResourceSlices: []*dra_fake.TestResourceSlice{
						{
							Name:            "node0-gpu",
							DeviceClassName: "nvidia.com/gpu",
							NodeName:        "node0",
							Count:           1,
						},
					},
					ResourceClaims: []*dra_fake.TestResourceClaim{
						{
							Name:            "gpu-claim",
							Namespace:       "test",
							DeviceClassName: "nvidia.com/gpu",
							Count:           1,
							Labels: map[string]string{
								constants.DefaultQueueLabel: "q-1",
							},
							ClaimStatus: &resourceapi.ResourceClaimStatus{
								Allocation: &resourceapi.AllocationResult{
									Devices: resourceapi.DeviceAllocationResult{
										Results: []resourceapi.DeviceRequestAllocationResult{
											{
												Request: "gpu",
												Driver:  "gpu.resource.k8s.io",
												Pool:    "node0",
												Device:  "gpu-0",
											},
										},
									},
								},
								ReservedFor: []resourceapi.ResourceClaimConsumerReference{
									{
										Resource: "pods",
										Name:     "job-binding-task-binding",
										UID:      "binding-pod-uid",
									},
								},
							},
						},
					},
				},
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Logf("Running test number: %d, test name: %s", i, test.name)

			ssn := setupTestSession(t, test.topology, controller)
			job := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("test", "test-job")]
			task := job.GetAllPodsMap()[common_info.PodID("test-job-0")]

			if test.bindRequest != nil {
				bindRequestInfo := bindrequest_info.NewBindRequestInfo(test.bindRequest)
				newTask := pod_info.NewTaskInfo(task.Pod, resource_info.NewResourceVectorMap(), pod_info.TaskInfoOptions{
					BindRequest:  bindRequestInfo,
					DraPodClaims: ssn.ClusterInfo.ResourceClaims,
				})

				for _, podSet := range job.PodSets {
					if _, exists := podSet.GetPodInfos()[task.UID]; exists {
						delete(podSet.GetPodInfos(), task.UID)
						podSet.GetPodInfos()[newTask.UID] = newTask
						break
					}
				}
				task = newTask
			}

			stmt := ssn.Statement()
			cp := stmt.Checkpoint()

			initialState := captureTaskState(task)
			assert.Greater(t, initialState.claimInfoCount, 0, "Task should have ResourceClaimInfo")

			err := stmt.Evict(task, "test eviction", eviction_info.EvictionMetadata{
				EvictionGangSize: 1,
				Action:           "reclaim",
			})
			assert.NoError(t, err)

			assert.Equal(t, pod_status.Releasing, task.Status)
			assert.Equal(t, initialState.claimInfoCount, len(task.ResourceClaimInfo))

			err = stmt.Rollback(cp)
			assert.NoError(t, err)

			assertTaskStateRestored(t, task, initialState, "unevict")
		})
	}
}

func TestStatementPipelineUnpipeline_WithDRAClaims(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	type testMetadata struct {
		name     string
		topology test_utils.TestTopologyBasic
		nodeName string
	}

	for i, test := range []testMetadata{
		{
			name: "Pipeline then unpipeline pod with DRA claim",
			topology: test_utils.TestTopologyBasic{
				Queues: []test_utils.TestQueueBasic{
					{Name: "q-1"},
				},
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-pending",
						Namespace: "test",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:               "task-pending",
								State:              pod_status.Pending,
								ResourceClaimNames: []string{"gpu-claim"},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 1,
					},
				},
				TestDRAObjects: dra_fake.TestDRAObjects{
					DeviceClasses: []string{"nvidia.com/gpu"},
					ResourceSlices: []*dra_fake.TestResourceSlice{
						{
							Name:            "node0-gpu",
							DeviceClassName: "nvidia.com/gpu",
							NodeName:        "node0",
							Count:           1,
						},
					},
					ResourceClaims: []*dra_fake.TestResourceClaim{
						{
							Name:            "gpu-claim",
							Namespace:       "test",
							DeviceClassName: "nvidia.com/gpu",
							Count:           1,
							Labels: map[string]string{
								constants.DefaultQueueLabel: "q-1",
							},
						},
					},
				},
			},
			nodeName: "node0",
		},
		{
			name: "Pipeline then unpipeline pod with multiple DRA claims",
			topology: test_utils.TestTopologyBasic{
				Queues: []test_utils.TestQueueBasic{
					{Name: "q-1"},
				},
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:      "job-pending",
						Namespace: "test",
						QueueName: "q-1",
						Tasks: []*tasks_fake.TestTaskBasic{
							{
								Name:               "task-pending",
								State:              pod_status.Pending,
								ResourceClaimNames: []string{"gpu-claim-1", "gpu-claim-2"},
							},
						},
					},
				},
				Nodes: map[string]nodes_fake.TestNodeBasic{
					"node0": {
						GPUs: 2,
					},
				},
				TestDRAObjects: dra_fake.TestDRAObjects{
					DeviceClasses: []string{"nvidia.com/gpu"},
					ResourceSlices: []*dra_fake.TestResourceSlice{
						{
							Name:            "node0-gpu",
							DeviceClassName: "nvidia.com/gpu",
							NodeName:        "node0",
							Count:           2,
						},
					},
					ResourceClaims: []*dra_fake.TestResourceClaim{
						{
							Name:            "gpu-claim-1",
							Namespace:       "test",
							DeviceClassName: "nvidia.com/gpu",
							Count:           1,
							Labels: map[string]string{
								constants.DefaultQueueLabel: "q-1",
							},
						},
						{
							Name:            "gpu-claim-2",
							Namespace:       "test",
							DeviceClassName: "nvidia.com/gpu",
							Count:           1,
							Labels: map[string]string{
								constants.DefaultQueueLabel: "q-1",
							},
						},
					},
				},
			},
			nodeName: "node0",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Logf("Running test number: %d, test name: %s", i, test.name)

			ssn := setupTestSession(t, test.topology, controller)
			task := getTaskByStatus(t, ssn, "job-pending", pod_status.Pending)

			stmt := ssn.Statement()
			cp := stmt.Checkpoint()

			initialState := captureTaskState(task)
			assert.Greater(t, initialState.claimInfoCount, 0, "Pending task should have ResourceClaimInfo")

			err := stmt.Pipeline(task, test.nodeName, true)
			assert.NoError(t, err)

			assert.Equal(t, test.nodeName, task.NodeName)
			assert.Equal(t, pod_status.Pipelined, task.Status)
			assert.Equal(t, initialState.claimInfoCount, len(task.ResourceClaimInfo))
			assertClaimAllocationsExist(t, task)

			for _, claimAlloc := range task.ResourceClaimInfo {
				for _, deviceResult := range claimAlloc.Allocation.Devices.Results {
					assert.NotEmpty(t, deviceResult.Pool, "Pool should be specified")
				}
			}

			err = stmt.Rollback(cp)
			assert.NoError(t, err)

			assertTaskStateRestored(t, task, initialState, "unpipeline")
		})
	}
}

func sharedClaimRollbackTopology() test_utils.TestTopologyBasic {
	pendingTask := func(name, claim string) *tasks_fake.TestTaskBasic {
		return &tasks_fake.TestTaskBasic{
			Name:               name,
			State:              pod_status.Pending,
			ResourceClaimNames: []string{claim},
		}
	}
	return test_utils.TestTopologyBasic{
		Queues: []test_utils.TestQueueBasic{{Name: "q-1"}},
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:      "job-a",
				Namespace: "test",
				QueueName: "q-1",
				Tasks: []*tasks_fake.TestTaskBasic{
					pendingTask("pod-1", "shared-claim"),
					pendingTask("pod-2", "shared-claim"),
				},
			},
			{
				Name:      "job-b",
				Namespace: "test",
				QueueName: "q-1",
				Tasks:     []*tasks_fake.TestTaskBasic{pendingTask("other", "other-claim")},
			},
		},
		Nodes: map[string]nodes_fake.TestNodeBasic{"node-a": {GPUs: 2}},
		TestDRAObjects: dra_fake.TestDRAObjects{
			DeviceClasses: []string{"nvidia.com/gpu"},
			ResourceSlices: []*dra_fake.TestResourceSlice{
				{Name: "node-a-gpu", DeviceClassName: "nvidia.com/gpu", NodeName: "node-a", Count: 2},
			},
			ResourceClaims: []*dra_fake.TestResourceClaim{
				dra_fake.NewTestResourceClaim("shared-claim", "test", "q-1"),
				dra_fake.NewTestResourceClaim("other-claim", "test", "q-1"),
			},
		},
	}
}

func TestStatementRollback_SharedClaimDoesNotReuseDeviceTakenByAnotherClaim(t *testing.T) {
	test_utils.InitTestingInfrastructure()

	for _, test := range []struct {
		name     string
		pipeline bool
	}{
		{name: "allocate"},
		{name: "pipeline", pipeline: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			controller := NewController(t)
			defer controller.Finish()
			defer gock.Off()
			ssn := setupTestSession(t, sharedClaimRollbackTopology(), controller)
			node := ssn.ClusterInfo.Nodes["node-a"]
			jobA := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("test", "job-a")]
			jobB := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("test", "job-b")]
			pod1 := jobA.GetAllPodsMap()["job-a-0"]
			pod2 := jobA.GetAllPodsMap()["job-a-1"]
			other := jobB.GetAllPodsMap()["job-b-0"]

			stmt := ssn.Statement()
			cp := stmt.Checkpoint()
			for _, task := range []*pod_info.PodInfo{pod1, pod2} {
				require.NoError(t, ssn.PredicateFn(task, jobA, node))
				if test.pipeline {
					require.NoError(t, stmt.Pipeline(task, node.Name, false))
				} else {
					require.NoError(t, stmt.Allocate(task, node.Name))
				}
			}
			require.NoError(t, stmt.Rollback(cp))

			require.NoError(t, stmt.Allocate(other, node.Name))
			require.NoError(t, ssn.PredicateFn(pod2, jobA, node))
			require.NoError(t, stmt.Allocate(pod2, node.Name))

			otherDevice := allocatedClaimDevice(t, ssn, "other-claim")
			sharedDevice := allocatedClaimDevice(t, ssn, "shared-claim")
			assert.NotEqual(t, otherDevice, sharedDevice,
				"shared-claim has device %s and other-claim has device %s", sharedDevice, otherDevice)
		})
	}
}

func TestStatementRollback_SharedClaimDoesNotRestoreStaleAllocation(t *testing.T) {
	test_utils.InitTestingInfrastructure()

	for _, test := range []struct {
		name     string
		pipeline bool
	}{
		{name: "allocate"},
		{name: "pipeline", pipeline: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			controller := NewController(t)
			defer controller.Finish()
			defer gock.Off()

			topology := sharedClaimRollbackTopology()
			topology.Nodes["node-b"] = nodes_fake.TestNodeBasic{GPUs: 1}
			topology.ResourceSlices = append(topology.ResourceSlices, &dra_fake.TestResourceSlice{
				Name: "node-b-gpu", DeviceClassName: "nvidia.com/gpu", NodeName: "node-b", Count: 1,
			})
			job := topology.Jobs[0]
			job.Tasks[0].State = pod_status.Running
			job.Tasks[0].NodeName = "node-a"
			job.Tasks = append(job.Tasks, &tasks_fake.TestTaskBasic{
				Name: "pod-3", State: pod_status.Pending, ResourceClaimNames: []string{"shared-claim"},
			})
			nodeSelector := func(node string) *v1.NodeSelector {
				return &v1.NodeSelector{NodeSelectorTerms: []v1.NodeSelectorTerm{{
					MatchFields: []v1.NodeSelectorRequirement{{Key: "metadata.name", Operator: v1.NodeSelectorOpIn, Values: []string{node}}},
				}}}
			}
			claim := topology.ResourceClaims[0].WithAllocation("node-a", "0", "job-a-0")
			claim.ClaimStatus.Allocation.NodeSelector = nodeSelector("node-a")
			ssn := setupTestSession(t, topology, controller)
			nodeA, nodeB := ssn.ClusterInfo.Nodes["node-a"], ssn.ClusterInfo.Nodes["node-b"]
			jobA := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("test", "job-a")]
			jobB := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("test", "job-b")]
			tasks := jobA.GetAllPodsMap()
			pod1, pod2, pod3 := tasks["job-a-0"], tasks["job-a-1"], tasks["job-a-2"]
			other := jobB.GetAllPodsMap()["job-b-0"]
			remembered := pod2.ResourceClaimInfo["shared-claim"].Allocation
			require.NotNil(t, remembered)
			require.Equal(t, "node-a", remembered.Devices.Results[0].Pool)
			require.Equal(t, "0", remembered.Devices.Results[0].Device)

			sharedAllocation := func() *resourceapi.AllocationResult {
				t.Helper()
				claim, err := ssn.InternalK8sPlugins().SessionDRAManager.ResourceClaims().Get("test", "shared-claim")
				require.NoError(t, err)
				return claim.Status.Allocation
			}
			stmt := ssn.Statement()
			require.NoError(t, stmt.Evict(pod1, "test eviction", eviction_info.EvictionMetadata{}))
			require.Nil(t, sharedAllocation())
			require.NoError(t, stmt.Allocate(other, nodeA.Name))
			otherDevice := allocatedClaimDevice(t, ssn, "other-claim")
			require.Equal(t, remembered.Devices.Results[0].Device, otherDevice)
			require.Equal(t, "node-a", other.ResourceClaimInfo["other-claim"].Allocation.Devices.Results[0].Pool)

			beforePod3 := stmt.Checkpoint()
			require.NoError(t, ssn.PredicateFn(pod3, jobA, nodeB))
			require.NoError(t, stmt.Allocate(pod3, nodeB.Name))
			live := sharedAllocation()
			require.NotNil(t, live)
			require.Equal(t, "node-b", live.Devices.Results[0].Pool)

			beforePod2 := stmt.Checkpoint()
			require.NoError(t, ssn.PredicateFn(pod2, jobA, nodeB))
			if test.pipeline {
				require.NoError(t, stmt.Pipeline(pod2, nodeB.Name, false))
			} else {
				require.NoError(t, stmt.Allocate(pod2, nodeB.Name))
			}
			require.Equal(t, "node-b", pod2.ResourceClaimInfo["shared-claim"].Allocation.Devices.Results[0].Pool)
			require.NoError(t, stmt.Rollback(beforePod2))
			require.NoError(t, stmt.Rollback(beforePod3))
			require.NoError(t, ssn.PredicateFn(pod2, jobA, nodeA))
			require.NoError(t, stmt.Allocate(pod2, nodeA.Name))

			sharedDevice := allocatedClaimDevice(t, ssn, "shared-claim")
			require.Equal(t, "node-a", sharedAllocation().Devices.Results[0].Pool)
			assert.NotEqual(t, otherDevice, sharedDevice,
				"shared-claim has device %s and other-claim has device %s", sharedDevice, otherDevice)
		})
	}
}

func allocatedClaimDevice(t *testing.T, ssn *framework.Session, name string) string {
	t.Helper()
	claim, err := ssn.InternalK8sPlugins().SessionDRAManager.ResourceClaims().Get("test", name)
	require.NoError(t, err)
	require.NotNil(t, claim.Status.Allocation)
	require.Len(t, claim.Status.Allocation.Devices.Results, 1)
	return claim.Status.Allocation.Devices.Results[0].Device
}

func TestStatementRollback_SharedClaimReallocatedOnAnotherNode(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	sharer := func(name string) *tasks_fake.TestTaskBasic {
		return &tasks_fake.TestTaskBasic{
			Name:               name,
			State:              pod_status.Pending,
			ResourceClaimNames: []string{"shared-claim"},
		}
	}
	topology := test_utils.TestTopologyBasic{
		Queues: []test_utils.TestQueueBasic{{Name: "q-1"}},
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:      "job-test",
				Namespace: "test",
				QueueName: "q-1",
				Tasks:     []*tasks_fake.TestTaskBasic{sharer("pod-1"), sharer("pod-2"), sharer("pod-3")},
			},
		},
		Nodes: map[string]nodes_fake.TestNodeBasic{
			"node-a": {GPUs: 1},
			"node-b": {GPUs: 1},
		},
		TestDRAObjects: dra_fake.TestDRAObjects{
			DeviceClasses: []string{"nvidia.com/gpu"},
			ResourceSlices: []*dra_fake.TestResourceSlice{
				{Name: "node-a-gpu", DeviceClassName: "nvidia.com/gpu", NodeName: "node-a", Count: 1},
				{Name: "node-b-gpu", DeviceClassName: "nvidia.com/gpu", NodeName: "node-b", Count: 1},
			},
			ResourceClaims: []*dra_fake.TestResourceClaim{
				{
					Name:            "shared-claim",
					Namespace:       "test",
					DeviceClassName: "nvidia.com/gpu",
					Count:           1,
					Labels:          map[string]string{constants.DefaultQueueLabel: "q-1"},
				},
			},
		},
	}

	ssn := setupTestSession(t, topology, controller)
	job := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("test", "job-test")]
	tasks := job.GetAllPodsMap()
	sharers := make([]*pod_info.PodInfo, 0, len(tasks))
	for _, task := range tasks {
		sharers = append(sharers, task)
	}
	slices.SortFunc(sharers, func(a, b *pod_info.PodInfo) int { return strings.Compare(a.Name, b.Name) })

	allocateAll := func(stmt *framework.Statement, nodeName string) {
		node := ssn.ClusterInfo.Nodes[nodeName]
		for _, task := range sharers {
			assert.NoError(t, ssn.PredicateFn(task, job, node), "%s should fit on %s", task.Name, nodeName)
			assert.NoError(t, stmt.Allocate(task, nodeName))
		}
	}

	stmt := ssn.Statement()
	cp := stmt.Checkpoint()
	allocateAll(stmt, "node-a")
	assert.NoError(t, stmt.Rollback(cp))

	allocateAll(stmt, "node-b")

	claim, err := ssn.InternalK8sPlugins().SessionDRAManager.ResourceClaims().Get("test", "shared-claim")
	assert.NoError(t, err)
	assert.NotNil(t, claim.Status.Allocation)
	assert.Equal(t, "node-b", claim.Status.Allocation.Devices.Results[0].Pool)
	for _, task := range sharers {
		assert.Equal(t, "node-b", task.ResourceClaimInfo["shared-claim"].Allocation.Devices.Results[0].Pool,
			"%s should remember the node-b allocation", task.Name)
	}
}

type taskState struct {
	nodeName       string
	status         pod_status.PodStatus
	claimInfos     map[string]*schedulingv1alpha2.ResourceClaimAllocation
	claimInfoCount int
}

func setupTestSession(t *testing.T, topology test_utils.TestTopologyBasic, controller *Controller) *framework.Session {
	featuregates.SetDynamicResourcesEnabledForTest(true)
	t.Cleanup(func() {
		featuregates.SetDynamicResourcesEnabledForTest(false)
	})
	ssn := test_utils.BuildSession(topology, controller)
	time.Sleep(1 * time.Millisecond)
	return ssn
}

func getTaskByStatus(t *testing.T, ssn *framework.Session, jobName string, status pod_status.PodStatus) *pod_info.PodInfo {
	job := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("test", jobName)]
	assert.NotNil(t, job, "Job %s should exist", jobName)

	for _, task := range job.GetAllPodsMap() {
		if task.Status == status {
			return task
		}
	}

	assert.Fail(t, "Should find task with status %s in job %s", status, jobName)
	return nil
}

func captureTaskState(task *pod_info.PodInfo) taskState {
	state := taskState{
		nodeName:       task.NodeName,
		status:         task.Status,
		claimInfoCount: len(task.ResourceClaimInfo),
		claimInfos:     make(map[string]*schedulingv1alpha2.ResourceClaimAllocation),
	}

	for claimName, claimAlloc := range task.ResourceClaimInfo {
		if claimAlloc != nil {
			state.claimInfos[claimName] = claimAlloc.DeepCopy()
		}
	}

	return state
}

func assertTaskStateRestored(t *testing.T, task *pod_info.PodInfo, initial taskState, contextMsg string) {
	assert.Equal(t, initial.nodeName, task.NodeName, "Task node should be restored after %s", contextMsg)
	assert.Equal(t, initial.status, task.Status, "Task status should be restored after %s", contextMsg)
	assert.Equal(t, initial.claimInfoCount, len(task.ResourceClaimInfo), "ResourceClaimInfo count should match after %s", contextMsg)

	for claimName, currentAlloc := range task.ResourceClaimInfo {
		initialAlloc := initial.claimInfos[claimName]

		if initialAlloc == nil || initialAlloc.Allocation == nil {
			if currentAlloc.Allocation != nil {
				assert.Equal(t, 0, len(currentAlloc.Allocation.Devices.Results),
					"Claim %s should have no allocations after %s", claimName, contextMsg)
			}
		} else {
			assert.NotNil(t, currentAlloc.Allocation, "Claim %s should have allocation after %s", claimName, contextMsg)
			assert.Equal(t, len(initialAlloc.Allocation.Devices.Results), len(currentAlloc.Allocation.Devices.Results),
				"Claim %s device count should match after %s", claimName, contextMsg)

			for i, initialDevice := range initialAlloc.Allocation.Devices.Results {
				currentDevice := currentAlloc.Allocation.Devices.Results[i]
				assert.Equal(t, initialDevice.Device, currentDevice.Device,
					"Claim %s device %d name should match after %s", claimName, i, contextMsg)
				assert.Equal(t, initialDevice.Driver, currentDevice.Driver,
					"Claim %s device %d driver should match after %s", claimName, i, contextMsg)
				assert.Equal(t, initialDevice.Pool, currentDevice.Pool,
					"Claim %s device %d pool should match after %s", claimName, i, contextMsg)
				assert.Equal(t, initialDevice.Request, currentDevice.Request,
					"Claim %s device %d request should match after %s", claimName, i, contextMsg)
			}
		}
	}
}

func assertClaimAllocationsExist(t *testing.T, task *pod_info.PodInfo) {
	for claimName, claimAlloc := range task.ResourceClaimInfo {
		assert.NotNil(t, claimAlloc, "Claim %s should exist", claimName)
		assert.NotNil(t, claimAlloc.Allocation, "Claim %s should have allocation", claimName)
		assert.Greater(t, len(claimAlloc.Allocation.Devices.Results), 0, "Claim %s should have device results", claimName)

		for _, deviceResult := range claimAlloc.Allocation.Devices.Results {
			assert.NotEmpty(t, deviceResult.Device, "Claim %s device name should not be empty", claimName)
			assert.NotEmpty(t, deviceResult.Driver, "Claim %s driver should not be empty", claimName)
		}
	}
}

// The predicate reuses one allocator while claims are unchanged; every statement operation and
// rollback must leave it agreeing with an allocator built for the node from scratch.
func TestStatementOperations_PredicateMatchesPerNodeAllocator(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	draTestJob := func(name string, status pod_status.PodStatus, nodeName, claim string) *jobs_fake.TestJobBasic {
		return &jobs_fake.TestJobBasic{
			Name: name, Namespace: "test", QueueName: "q-1",
			Tasks: []*tasks_fake.TestTaskBasic{{State: status, NodeName: nodeName, ResourceClaimNames: []string{claim}}},
		}
	}
	topology := test_utils.TestTopologyBasic{
		Queues: []test_utils.TestQueueBasic{{Name: "q-1"}},
		Jobs: []*jobs_fake.TestJobBasic{
			draTestJob("job-running", pod_status.Running, "node0", "running-claim"),
			draTestJob("job-a", pod_status.Pending, "", "claim-a"),
			draTestJob("job-b", pod_status.Pending, "", "claim-b"),
		},
		Nodes: map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 1}, "node1": {GPUs: 1}},
		TestDRAObjects: dra_fake.TestDRAObjects{
			DeviceClasses: []string{"nvidia.com/gpu"},
			ResourceSlices: []*dra_fake.TestResourceSlice{
				{Name: "node0-gpu", DeviceClassName: "nvidia.com/gpu", NodeName: "node0", Count: 1},
				{Name: "node1-gpu", DeviceClassName: "nvidia.com/gpu", NodeName: "node1", Count: 1},
			},
			ResourceClaims: []*dra_fake.TestResourceClaim{
				dra_fake.NewTestResourceClaim("running-claim", "test", "q-1").WithAllocation("node0", "0", "job-running-0"),
				dra_fake.NewTestResourceClaim("claim-a", "test", "q-1"),
				dra_fake.NewTestResourceClaim("claim-b", "test", "q-1"),
			},
		},
	}
	ssn := setupTestSession(t, topology, controller)
	manager := ssn.InternalK8sPlugins().SessionDRAManager
	running := getTaskByStatus(t, ssn, "job-running", pod_status.Running)
	taskA := getTaskByStatus(t, ssn, "job-a", pod_status.Pending)
	taskB := getTaskByStatus(t, ssn, "job-b", pod_status.Pending)

	fitsFresh := func(task *pod_info.PodInfo, nodeName string) bool {
		claim, err := manager.ResourceClaims().Get("test", *task.Pod.Spec.ResourceClaims[0].ResourceClaimName)
		require.NoError(t, err)
		if claim.Status.Allocation != nil {
			return true
		}
		state, err := manager.ResourceClaims().GatherAllocatedState()
		require.NoError(t, err)
		slices, err := manager.ResourceSlices().ListWithDeviceTaintRules()
		require.NoError(t, err)
		allocator, err := structured.NewAllocator(context.Background(), structured.Features{}, *state,
			manager.DeviceClasses(), slices, cel.NewCache(10, cel.Features{}))
		require.NoError(t, err)
		results, err := allocator.Allocate(context.Background(), ssn.ClusterInfo.Nodes[nodeName].Node,
			[]*resourceapi.ResourceClaim{claim})
		require.NoError(t, err)
		return len(results) == 1
	}
	expectFits := func(step string, task *pod_info.PodInfo, expected map[string]bool) {
		t.Helper()
		job := ssn.ClusterInfo.PodGroupInfos[task.Job]
		for nodeName, fits := range expected {
			require.Equal(t, fits, fitsFresh(task, nodeName), "%s: fresh allocator on %s", step, nodeName)
			err := ssn.PredicateFn(task, job, ssn.ClusterInfo.Nodes[nodeName])
			require.Equal(t, fits, err == nil, "%s: predicate on %s: %v", step, nodeName, err)
		}
	}

	require.NoError(t, ssn.PrePredicateFn(taskA, ssn.ClusterInfo.PodGroupInfos[taskA.Job]))
	expectFits("initial", taskA, map[string]bool{"node0": false, "node1": true})
	expectFits("initial", taskB, map[string]bool{"node0": false, "node1": true})

	stmt := ssn.Statement()
	require.NoError(t, stmt.Allocate(taskA, "node1"))
	expectFits("allocate a", taskB, map[string]bool{"node0": false, "node1": false})

	cp := stmt.Checkpoint()
	require.NoError(t, stmt.Evict(running, "", eviction_info.EvictionMetadata{}))
	expectFits("evict running", taskB, map[string]bool{"node0": true, "node1": false})

	require.NoError(t, stmt.Rollback(cp))
	expectFits("roll back eviction", taskB, map[string]bool{"node0": false, "node1": false})

	stmt.Discard()
	expectFits("discard", taskB, map[string]bool{"node0": false, "node1": true})
}
