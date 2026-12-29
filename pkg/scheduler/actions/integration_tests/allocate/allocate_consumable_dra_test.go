// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package allocate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apiserver/pkg/util/feature"
	"k8s.io/dynamic-resource-allocation/structured"
	kubefeatures "k8s.io/kubernetes/pkg/features"
	"k8s.io/utils/ptr"

	featuregates "github.com/kai-scheduler/KAI-scheduler/pkg/common/feature_gates"
	allocateaction "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/dra_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func TestAllocateDRAConsumableCapacityWithAllocatedClaim(t *testing.T) {
	for _, explicitGate := range []bool{true, false} {
		name := "automatically enabled from ResourceSlice"
		if explicitGate {
			name = "explicitly enabled feature gate"
		}
		t.Run(name, func(t *testing.T) {
			testAllocateDRAConsumableCapacity(t, explicitGate, false)
		})
	}
}

func TestAllocateDRAConsumableCapacityAfterRollback(t *testing.T) {
	testAllocateDRAConsumableCapacity(t, false, true)
}

func testAllocateDRAConsumableCapacity(t *testing.T, explicitGate, rollback bool) {
	t.Helper()
	test_utils.InitTestingInfrastructure()
	featuregates.SetDynamicResourcesEnabledForTest(true)
	t.Cleanup(func() { featuregates.SetDynamicResourcesEnabledForTest(false) })

	// Both global gate interfaces must refer to the same isolated gate: the
	// allocator checks ExplicitlySet while upstream claim tracking checks Enabled.
	originalMutable, originalGate := feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate
	gate := originalMutable.DeepCopy()
	feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate = gate, gate
	t.Cleanup(func() {
		feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate = originalMutable, originalGate
	})
	require.False(t, gate.ExplicitlySet(kubefeatures.DRAConsumableCapacity))
	require.False(t, gate.Enabled(kubefeatures.DRAConsumableCapacity))
	if explicitGate {
		require.NoError(t, gate.Set("DRAConsumableCapacity=true"))
	}

	const deviceClass = "capacity.example.com"
	claim := func(name string) *dra_fake.TestResourceClaim {
		c := dra_fake.NewTestResourceClaim(name, "test", "queue1")
		c.DeviceClassName = deviceClass
		c.Capacity = &resourceapi.CapacityRequirements{
			Requests: map[resourceapi.QualifiedName]resource.Quantity{"memory": resource.MustParse("4Gi")},
		}
		return c
	}
	holder := claim("holder-claim").WithAllocation("node0", "shared-0", "holder-0")
	holder.ClaimStatus.Allocation.Devices.Results[0] = resourceapi.DeviceRequestAllocationResult{
		Request: "request", Driver: deviceClass, Pool: "node0", Device: "shared-0",
		ShareID: ptr.To(types.UID("holder-share")),
		ConsumedCapacity: map[resourceapi.QualifiedName]resource.Quantity{
			"memory": resource.MustParse("4Gi"),
		},
	}
	job := func(name, claimName string, state pod_status.PodStatus) *jobs_fake.TestJobBasic {
		task := &tasks_fake.TestTaskBasic{State: state, ResourceClaimNames: []string{claimName}}
		if state == pod_status.Running {
			task.NodeName = "node0"
		}
		return &jobs_fake.TestJobBasic{
			Name: name, Namespace: "test", QueueName: "queue1", Priority: constants.PriorityTrainNumber,
			Tasks: []*tasks_fake.TestTaskBasic{task},
		}
	}
	metadata := test_utils.TestTopologyBasic{
		Jobs: []*jobs_fake.TestJobBasic{
			job("holder", "holder-claim", pod_status.Running),
			job("pending", "pending-claim", pod_status.Pending),
		},
		Nodes:  map[string]nodes_fake.TestNodeBasic{"node0": {}},
		Queues: []test_utils.TestQueueBasic{{Name: "queue1"}},
		Mocks:  &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{NumberOfCacheBinds: 1}},
		TestDRAObjects: dra_fake.TestDRAObjects{
			DeviceClasses: []string{deviceClass},
			ResourceSlices: []*dra_fake.TestResourceSlice{{
				Name: "shared-memory", NodeName: "node0", Driver: deviceClass,
				Devices: []resourceapi.Device{{
					Name: "shared-0", AllowMultipleAllocations: ptr.To(true),
					Capacity: map[resourceapi.QualifiedName]resourceapi.DeviceCapacity{
						"memory": {
							Value:         resource.MustParse("8Gi"),
							RequestPolicy: &resourceapi.CapacityRequestPolicy{Default: ptr.To(resource.MustParse("4Gi"))},
						},
					},
				}},
			}},
			ResourceClaims: []*dra_fake.TestResourceClaim{holder, claim("pending-claim")},
		},
	}

	holderShareID := holder.ClaimStatus.Allocation.Devices.Results[0].ShareID
	if rollback {
		holderTask := metadata.Jobs[0].Tasks[0]
		holderTask.State = pod_status.Binding
		holderTask.BindRequest = &schedulingv1alpha2.BindRequest{
			Spec: schedulingv1alpha2.BindRequestSpec{
				SelectedNode: "node0",
				ResourceClaimAllocations: []schedulingv1alpha2.ResourceClaimAllocation{{
					Name:       "holder-claim",
					Allocation: holder.ClaimStatus.Allocation.DeepCopy(),
				}},
			},
		}
		// The binder has not persisted the allocation yet. Session opening must
		// restore it from the BindRequest through the real plugin lifecycle.
		holder.ClaimStatus = nil
	}
	ssn := test_utils.BuildSession(metadata, gomock.NewController(t))
	if rollback {
		tracker := ssn.InternalK8sPlugins().SessionDRAManager.ResourceClaims()
		device := structured.MakeDeviceID(deviceClass, "node0", "shared-0")
		assertCapacity := func(stage string, allocated bool) {
			t.Helper()
			state, err := tracker.GatherAllocatedState()
			require.NoError(t, err)
			assert.Empty(t, state.AllocatedDevices, stage)
			if !allocated {
				assert.Empty(t, state.AllocatedSharedDeviceIDs, stage)
				assert.Empty(t, state.AggregatedCapacity[device], stage)
				return
			}
			assert.Len(t, state.AllocatedSharedDeviceIDs, 1, stage)
			consumed := state.AggregatedCapacity[device]["memory"]
			if assert.NotNil(t, consumed, stage) {
				assert.Equal(t, "4Gi", consumed.String(), stage)
			}
		}
		holderJob := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("test", "holder")]
		holderTask := holderJob.GetAllPodsMap()[common_info.PodID("holder-0")]
		require.NotNil(t, holderTask.BindRequest)
		require.Equal(t, pod_status.Binding, holderTask.Status)
		assertCapacity("pending BindRequest restored at session opening", true)

		stmt := ssn.Statement()
		checkpoint := stmt.Checkpoint()
		require.NoError(t, stmt.Evict(holderTask, "speculative reclaim", eviction_info.EvictionMetadata{}))
		assertCapacity("speculative eviction releases the allocation", false)
		require.NoError(t, stmt.Rollback(checkpoint))
		assertCapacity("rollback restores the allocation exactly once", true)
	}

	allocateaction.New().Execute(ssn)

	pending := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("test", "pending")]
	task := pending.GetAllPodsMap()[common_info.PodID("pending-0")]
	require.Equal(t, pod_status.Binding.String(), task.Status.String(),
		"a second 4Gi claim should fit alongside the allocated 4Gi claim on the 8Gi device; fit errors: %s",
		common_info.JobFitErrorsToDetailedMessage(pending.JobFitErrors))
	require.Equal(t, "node0", task.NodeName)

	allocated, err := ssn.InternalK8sPlugins().SessionDRAManager.ResourceClaims().Get("test", "pending-claim")
	require.NoError(t, err)
	require.NotNil(t, allocated.Status.Allocation)
	require.Len(t, allocated.Status.Allocation.Devices.Results, 1)
	result := allocated.Status.Allocation.Devices.Results[0]
	require.Equal(t, deviceClass, result.Driver)
	require.Equal(t, "node0", result.Pool)
	require.Equal(t, "shared-0", result.Device)
	require.NotNil(t, result.ShareID)
	require.NotEqual(t, holderShareID, result.ShareID)
	consumed := result.ConsumedCapacity["memory"]
	require.Zero(t, consumed.Cmp(resource.MustParse("4Gi")))
}
