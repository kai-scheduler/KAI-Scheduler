// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package dynamicresources_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	. "go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"
	resourceapi "k8s.io/api/resource/v1"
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

const (
	extendedClaimName = "test-job-0-extended-resources"
	extendedClaimPod  = "test-job-0"
)

type extendedClaimProbe struct {
	task            *pod_info.PodInfo
	ssn             *framework.Session
	initial         *resourceapi.AllocationResult
	deviceAllocated func() bool
	getClaim        func() *resourceapi.ResourceClaim
}

// newExtendedClaimProbe runs a pod on node0 that holds its GPU through an extended-resource claim, next to a free node1.
func newExtendedClaimProbe(t *testing.T, controller *Controller, claimExists bool) *extendedClaimProbe {
	var claims []*dra_fake.TestResourceClaim
	if claimExists {
		claims = append(claims, dra_fake.NewTestResourceClaim(extendedClaimName, "test", "q-1").
			WithAllocation("node0", "0", extendedClaimPod).
			ExtendedResourceFor(extendedClaimPod))
	}
	ssn := setupTestSession(t, test_utils.TestTopologyBasic{
		Queues: []test_utils.TestQueueBasic{{Name: "q-1"}},
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:      "test-job",
				Namespace: "test",
				QueueName: "q-1",
				Tasks: []*tasks_fake.TestTaskBasic{
					{
						Name:                      "test-task",
						State:                     pod_status.Running,
						NodeName:                  "node0",
						ExtendedResourceClaimName: extendedClaimName,
					},
				},
			},
		},
		Nodes: map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 1}, "node1": {GPUs: 1}},
		TestDRAObjects: dra_fake.TestDRAObjects{
			DeviceClasses: []string{"nvidia.com/gpu"},
			ResourceSlices: []*dra_fake.TestResourceSlice{
				{Name: "node0-gpu", DeviceClassName: "nvidia.com/gpu", NodeName: "node0", Count: 1},
				{Name: "node1-gpu", DeviceClassName: "nvidia.com/gpu", NodeName: "node1", Count: 1},
			},
			ResourceClaims: claims,
		},
	}, controller)

	manager := ssn.InternalK8sPlugins().SessionDRAManager.ResourceClaims()
	probe := &extendedClaimProbe{
		ssn:  ssn,
		task: getTaskByStatus(t, ssn, "test-job", pod_status.Running),
		deviceAllocated: func() bool {
			state, err := manager.GatherAllocatedState()
			assert.NoError(t, err)
			return state.AllocatedDevices.Has(structured.MakeDeviceID("nvidia.com/gpu", "node0", "0"))
		},
		getClaim: func() *resourceapi.ResourceClaim {
			claim, err := manager.Get("test", extendedClaimName)
			assert.NoError(t, err)
			return claim
		},
	}
	if claimExists {
		probe.initial = probe.getClaim().Status.Allocation.DeepCopy()
	}
	return probe
}

func evictForReclaim(t *testing.T, stmt *framework.Statement, task *pod_info.PodInfo) {
	assert.NoError(t, stmt.Evict(task, "test eviction", eviction_info.EvictionMetadata{EvictionGangSize: 1, Action: "reclaim"}))
	assert.Equal(t, pod_status.Releasing, task.Status)
}

// Evicting a pod frees the devices of its extended-resource claim (KEP-5004), and undoing the eviction restores them.
func TestStatementEvictUnevict_WithExtendedResourceClaim(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	probe := newExtendedClaimProbe(t, controller, true)
	assert.True(t, probe.deviceAllocated(), "The running pod holds the device")

	stmt := probe.ssn.Statement()
	cp := stmt.Checkpoint()

	evictForReclaim(t, stmt, probe.task)
	assert.False(t, probe.deviceAllocated(), "Evicting the pod frees the device of its extended resource claim")
	assert.Nil(t, probe.getClaim().Status.Allocation)
	assert.Empty(t, probe.getClaim().Status.ReservedFor)

	assert.NoError(t, stmt.Rollback(cp))
	assert.Equal(t, pod_status.Running, probe.task.Status)
	assert.True(t, probe.deviceAllocated(), "Undoing the eviction gives the device back")
	assert.Equal(t, probe.initial, probe.getClaim().Status.Allocation)
	assert.Len(t, probe.getClaim().Status.ReservedFor, 1)
}

// Rolling back an evicted pod that was pipelined elsewhere still restores the devices it held.
func TestStatementEvictPipelineRollback_WithExtendedResourceClaim(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	probe := newExtendedClaimProbe(t, controller, true)
	stmt := probe.ssn.Statement()
	cp := stmt.Checkpoint()

	evictForReclaim(t, stmt, probe.task)

	// The DRA plugin's pre-filter marks a pod that is placed anew with a pending extended-resource claim.
	probe.task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{}
	assert.NoError(t, stmt.Pipeline(probe.task, "node1", false))
	assert.Equal(t, "node1", probe.task.NodeName)
	assert.False(t, probe.deviceAllocated(), "A pod placed anew does not get its old devices back")

	assert.NoError(t, stmt.Rollback(cp))
	assert.Equal(t, pod_status.Running, probe.task.Status)
	assert.Equal(t, "node0", probe.task.NodeName)
	assert.True(t, probe.deviceAllocated(), "Rolling everything back gives the original device back")
	assert.Equal(t, probe.initial, probe.getClaim().Status.Allocation)
	assert.Len(t, probe.getClaim().Status.ReservedFor, 1)
}

// The solver re-places a victim through the pre-filter, which marks it as pending, before undoing its eviction on its own node.
// The victim must still get the allocation it held, not a new one.
func TestStatementEvictThenPipelineToSameNode_WithExtendedResourceClaim(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	probe := newExtendedClaimProbe(t, controller, true)
	stmt := probe.ssn.Statement()

	evictForReclaim(t, stmt, probe.task)
	assert.False(t, probe.deviceAllocated(), "Evicting the pod frees the device")

	probe.task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{}
	assert.NoError(t, stmt.Pipeline(probe.task, "node0", true))

	assert.Equal(t, pod_status.Running, probe.task.Status)
	assert.Equal(t, "node0", probe.task.NodeName)
	assert.True(t, probe.deviceAllocated(), "The victim that returns to its node holds its device again")
	assert.Equal(t, probe.initial, probe.getClaim().Status.Allocation)
	assert.Len(t, probe.getClaim().Status.ReservedFor, 1)
	assert.Nil(t, probe.task.ExtendedResourceClaim, "The victim keeps its allocation, so it has no pending claim")
}

// A victim kept in one scenario can be evicted and kept again in the next one.
func TestStatementEvictThenPipelineToSameNode_Repeated(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	probe := newExtendedClaimProbe(t, controller, true)
	stmt := probe.ssn.Statement()

	for range 3 {
		evictForReclaim(t, stmt, probe.task)
		assert.False(t, probe.deviceAllocated(), "Evicting the pod frees the device")

		probe.task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{}
		assert.NoError(t, stmt.Pipeline(probe.task, "node0", true))
		assert.True(t, probe.deviceAllocated(), "The victim that returns to its node holds its device again")
		assert.Equal(t, probe.initial, probe.getClaim().Status.Allocation)
	}
}

// A victim placed on another node is placed anew, even when the solver allows undoing its eviction.
func TestStatementEvictThenPipelineToOtherNode_DoesNotRestore(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	probe := newExtendedClaimProbe(t, controller, true)
	stmt := probe.ssn.Statement()

	evictForReclaim(t, stmt, probe.task)
	probe.task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{}
	assert.NoError(t, stmt.Pipeline(probe.task, "node1", true))

	assert.Equal(t, "node1", probe.task.NodeName)
	assert.False(t, probe.deviceAllocated(), "A pod placed on another node does not get its old device back")
	assert.Nil(t, probe.getClaim().Status.Allocation)
}

// A pending task can pipeline onto the GPU of a terminating pod: WithoutTerminatingPods sets the terminating pod aside
// and puts it back afterwards. If that pipeline is rolled back later (for example a later gang member does not fit),
// the terminating pod must still hold its GPU, and the device must not show as free.
func TestWithoutTerminatingPods_ExtendedResourceClaimHeldAfterPipelineRollback(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	ssn := setupTestSession(t, test_utils.TestTopologyBasic{
		Queues: []test_utils.TestQueueBasic{{Name: "q-1"}},
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:      "test-job",
				Namespace: "test",
				QueueName: "q-1",
				Tasks: []*tasks_fake.TestTaskBasic{
					{
						Name:                      "test-task",
						State:                     pod_status.Releasing,
						NodeName:                  "node0",
						ExtendedResourceClaimName: extendedClaimName,
					},
				},
			},
			{
				Name:      "pending-job",
				Namespace: "test",
				QueueName: "q-1",
				Tasks:     []*tasks_fake.TestTaskBasic{{Name: "pending-task", State: pod_status.Pending}},
			},
		},
		Nodes: map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 1}},
		TestDRAObjects: dra_fake.TestDRAObjects{
			DeviceClasses: []string{"nvidia.com/gpu"},
			ResourceSlices: []*dra_fake.TestResourceSlice{
				{Name: "node0-gpu", DeviceClassName: "nvidia.com/gpu", NodeName: "node0", Count: 1},
			},
			ResourceClaims: []*dra_fake.TestResourceClaim{
				dra_fake.NewTestResourceClaim(extendedClaimName, "test", "q-1").
					WithAllocation("node0", "0", extendedClaimPod).
					ExtendedResourceFor(extendedClaimPod),
			},
		},
	}, controller)

	manager := ssn.InternalK8sPlugins().SessionDRAManager.ResourceClaims()
	pending := getTaskByStatus(t, ssn, "pending-job", pod_status.Pending)
	node0 := ssn.ClusterInfo.Nodes["node0"]
	deviceAllocated := func() bool {
		state, err := manager.GatherAllocatedState()
		assert.NoError(t, err)
		return state.AllocatedDevices.Has(structured.MakeDeviceID("nvidia.com/gpu", "node0", "0"))
	}
	terminatingClaim, err := manager.Get("test", extendedClaimName)
	assert.NoError(t, err)
	initial := terminatingClaim.Status.Allocation.DeepCopy()
	assert.True(t, deviceAllocated(), "The terminating pod holds the device")

	pendingClaim := terminatingClaim.DeepCopy()
	pendingClaim.Name = "pending-claim"
	pendingClaim.UID = "pending-claim-uid"
	pendingClaim.Status.Allocation = initial.DeepCopy()

	ssn.WithoutTerminatingPods(pending, node0, func() {
		assert.False(t, deviceAllocated(), "The terminating pod is set aside, so its device is free")
		assert.NoError(t, manager.SignalClaimPendingAllocation(pendingClaim.UID, pendingClaim), "The pending task takes the device")
	})

	claim, err := manager.Get("test", extendedClaimName)
	assert.NoError(t, err)
	assert.Equal(t, initial, claim.Status.Allocation, "The terminating pod gets its allocation back even though the device is taken")
	assert.True(t, deviceAllocated())

	// The pending task's placement is rolled back.
	manager.RemoveClaimPendingAllocation(pendingClaim.UID)
	assert.True(t, deviceAllocated(), "The terminating pod still holds its device")
}

// A second eviction after an evicted-and-pipelined victim is rolled back must release the device again.
func TestStatementEvictPipelineRollbackThenEvictAgain_WithExtendedResourceClaim(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	probe := newExtendedClaimProbe(t, controller, true)
	stmt := probe.ssn.Statement()
	cp := stmt.Checkpoint()

	evictForReclaim(t, stmt, probe.task)
	probe.task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{}
	assert.NoError(t, stmt.Pipeline(probe.task, "node1", false))
	assert.NoError(t, stmt.Rollback(cp))
	assert.True(t, probe.deviceAllocated(), "Rolling back the pipeline restores the original device")

	evictForReclaim(t, stmt, probe.task)
	assert.False(t, probe.deviceAllocated(), "A second eviction releases the device")
}

// A shared claim keeps its allocation while another pod still reserves it.
func TestStatementEvictSharedExtendedResourceClaimKeepsAllocation(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	probe := newExtendedClaimProbe(t, controller, true)
	claim := probe.getClaim()
	claim.Status.ReservedFor = append(claim.Status.ReservedFor, resourceapi.ResourceClaimConsumerReference{
		Resource: "pods",
		Name:     "other-pod",
		UID:      "other-pod",
	})
	assert.NoError(t, probe.ssn.InternalK8sPlugins().SessionDRAManager.ResourceClaims().AssumeClaimAfterAPICall(claim))

	stmt := probe.ssn.Statement()
	evictForReclaim(t, stmt, probe.task)

	updated := probe.getClaim()
	assert.True(t, probe.deviceAllocated(), "The other consumer still holds the shared device")
	assert.NotNil(t, updated.Status.Allocation, "A shared claim keeps its allocation")
	assert.Len(t, updated.Status.ReservedFor, 1)
}

// A pod whose extended-resource claim no longer exists is evicted and restored without errors.
func TestStatementEvictUnevict_ExtendedResourceClaimMissing(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	defer gock.Off()

	probe := newExtendedClaimProbe(t, controller, false)
	stmt := probe.ssn.Statement()
	cp := stmt.Checkpoint()

	evictForReclaim(t, stmt, probe.task)
	assert.NoError(t, stmt.Rollback(cp))
	assert.Equal(t, pod_status.Running, probe.task.Status)
	assert.Equal(t, "node0", probe.task.NodeName)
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
