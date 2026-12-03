// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package k8s_utils

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apiserver/pkg/util/feature"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/dynamic-resource-allocation/structured"
	kubefeatures "k8s.io/kubernetes/pkg/features"
	"k8s.io/utils/ptr"
)

func TestSessionClaimTrackerConsumableCapacity(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		name := "global gate off"
		if enabled {
			name = "global gate on"
		}
		t.Run(name, func(t *testing.T) {
			originalMutable, originalGate := feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate
			gate := originalMutable.DeepCopy()
			feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate = gate, gate
			t.Cleanup(func() {
				feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate = originalMutable, originalGate
			})
			if enabled {
				require.NoError(t, gate.Set("DRAConsumableCapacity=true"))
			}
			require.Equal(t, enabled, gate.Enabled(kubefeatures.DRAConsumableCapacity))

			claim := func(name string, allocated bool) *resourceapi.ResourceClaim {
				c := &resourceapi.ResourceClaim{
					ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test", UID: types.UID(name), ResourceVersion: "1"},
				}
				if allocated {
					c.Status.Allocation = &resourceapi.AllocationResult{
						Devices: resourceapi.DeviceAllocationResult{Results: []resourceapi.DeviceRequestAllocationResult{{
							Driver: "driver", Pool: "node0", Device: "0", ShareID: ptr.To(types.UID(name)),
							ConsumedCapacity: map[resourceapi.QualifiedName]resource.Quantity{"memory": resource.MustParse("4Gi")},
						}}},
					}
				}
				return c
			}
			holder, pending, dedicated := claim("holder", true), claim("pending", false), claim("dedicated", false)
			manager := NewSessionDRAManager([]*resourceapi.ResourceClaim{holder, pending, dedicated}, nil,
				informers.NewSharedInformerFactory(fake.NewSimpleClientset(), 0))
			tracker := manager.ResourceClaims()
			device := structured.MakeDeviceID("driver", "node0", "0")
			check := func(memory string, shares int, exclusive bool) {
				t.Helper()
				state, err := tracker.GatherAllocatedState()
				require.NoError(t, err)
				require.Equal(t, exclusive, state.AllocatedDevices.Has(device))
				require.Len(t, state.AllocatedSharedDeviceIDs, shares)
				if shares == 0 {
					require.Empty(t, state.AggregatedCapacity)
					return
				}
				capacity := state.AggregatedCapacity[device]["memory"]
				require.NotNil(t, capacity)
				require.Zero(t, capacity.Cmp(resource.MustParse(memory)))
			}

			check("4Gi", 1, false)
			allocated := claim("pending", true)
			require.NoError(t, tracker.SignalClaimPendingAllocation(pending.UID, allocated))
			check("8Gi", 2, false)
			require.NoError(t, tracker.AssumeClaimAfterAPICall(allocated))
			check("8Gi", 2, false) // The same share in cache and in flight is counted once.
			require.True(t, tracker.RemoveClaimPendingAllocation(pending.UID))
			check("8Gi", 2, false)
			tracker.AssumedClaimRestore(pending.Namespace, pending.Name)
			check("4Gi", 1, false)

			require.NoError(t, tracker.SignalClaimPendingAllocation(pending.UID, allocated))
			require.True(t, tracker.RemoveClaimPendingAllocation(pending.UID))
			check("4Gi", 1, false)
			require.NoError(t, tracker.AssumeClaimAfterAPICall(claim("holder", false)))
			check("0", 0, false)
			tracker.AssumedClaimRestore(holder.Namespace, holder.Name)
			check("4Gi", 1, false)

			exclusive := claim("dedicated", true)
			exclusive.Status.Allocation.Devices.Results[0].ShareID = nil
			exclusive.Status.Allocation.Devices.Results[0].ConsumedCapacity = nil
			require.NoError(t, tracker.AssumeClaimAfterAPICall(exclusive))
			check("4Gi", 1, true)
			tracker.AssumedClaimRestore(dedicated.Namespace, dedicated.Name)
			check("4Gi", 1, false)

			admin := claim("admin", true)
			admin.Status.Allocation.Devices.Results[0].AdminAccess = ptr.To(true)
			require.NoError(t, tracker.SignalClaimPendingAllocation(admin.UID, admin))
			check("4Gi", 1, false)
			check("4Gi", 1, false)
			originalCapacity := holder.Status.Allocation.Devices.Results[0].ConsumedCapacity["memory"]
			require.Zero(t, originalCapacity.Cmp(resource.MustParse("4Gi")))
		})
	}
}

func TestSessionClaimTrackerKeepsSharedDevices(t *testing.T) {
	device := structured.MakeDeviceID("driver", "node0", "0")
	allocation := func(adminAccess bool) *resourceapi.AllocationResult {
		return &resourceapi.AllocationResult{
			Devices: resourceapi.DeviceAllocationResult{
				Results: []resourceapi.DeviceRequestAllocationResult{
					{Driver: "driver", Pool: "node0", Device: "0", AdminAccess: ptr.To(adminAccess)},
				},
			},
		}
	}
	claim := func(name string, allocation *resourceapi.AllocationResult) *resourceapi.ResourceClaim {
		return &resourceapi.ResourceClaim{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test", UID: types.UID(name), ResourceVersion: "1"},
			Status:     resourceapi.ResourceClaimStatus{Allocation: allocation},
		}
	}
	isAllocated := func(tracker *SessionClaimTracker) bool {
		state, err := tracker.GatherAllocatedState()
		require.NoError(t, err)
		devices, err := tracker.ListAllAllocatedDevices()
		require.NoError(t, err)
		require.Equal(t, state.AllocatedDevices.Has(device), devices.Has(device))
		return state.AllocatedDevices.Has(device)
	}

	releasing := claim("releasing", allocation(false))
	pending := claim("pending", nil)
	admin := claim("admin", allocation(true))
	manager := NewSessionDRAManager([]*resourceapi.ResourceClaim{releasing, pending, admin}, nil,
		informers.NewSharedInformerFactory(fake.NewSimpleClientset(), 0))
	tracker, ok := manager.ResourceClaims().(*SessionClaimTracker)
	require.True(t, ok)

	// A pipelined claim takes the device of a claim that is deallocated and then restored, as a
	// terminating pod's claim is around a check without the terminating pods.
	deallocated := releasing.DeepCopy()
	deallocated.Status.Allocation = nil
	require.NoError(t, tracker.AssumeClaimAfterAPICall(deallocated))
	assert.False(t, isAllocated(tracker))
	pipelined := pending.DeepCopy()
	pipelined.Status.Allocation = allocation(false)
	require.NoError(t, tracker.AssumeClaimAfterAPICall(pipelined))
	require.NoError(t, tracker.AssumeClaimAfterAPICall(releasing.DeepCopy()))

	tracker.AssumedClaimRestore("test", "pending")
	assert.True(t, isAllocated(tracker), "the remaining holder keeps the device allocated")

	require.NoError(t, tracker.AssumeClaimAfterAPICall(deallocated))
	assert.False(t, isAllocated(tracker), "no claim holds the device")
}
