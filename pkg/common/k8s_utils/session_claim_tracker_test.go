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
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/dynamic-resource-allocation/structured"
	"k8s.io/utils/ptr"
)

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

func TestSessionClaimTrackerGenerationChangesOnEveryMutation(t *testing.T) {
	claim := &resourceapi.ResourceClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "claim", Namespace: "test", UID: "claim", ResourceVersion: "1"},
	}
	manager := NewSessionDRAManager([]*resourceapi.ResourceClaim{claim}, nil,
		informers.NewSharedInformerFactory(fake.NewSimpleClientset(), 0))
	tracker, ok := manager.ResourceClaims().(*SessionClaimTracker)
	require.True(t, ok)

	for name, mutate := range map[string]func(){
		"assume":         func() { require.NoError(t, tracker.AssumeClaimAfterAPICall(claim.DeepCopy())) },
		"restore":        func() { tracker.AssumedClaimRestore("test", "claim") },
		"signal pending": func() { require.NoError(t, tracker.SignalClaimPendingAllocation(claim.UID, claim)) },
		"remove pending": func() { tracker.RemoveClaimPendingAllocation(claim.UID) },
		"failed assume":  func() { require.Error(t, tracker.AssumeClaimAfterAPICall(&resourceapi.ResourceClaim{})) },
	} {
		before := tracker.Generation()
		mutate()
		assert.NotEqual(t, before, tracker.Generation(), name)
	}

	before := tracker.Generation()
	_, err := tracker.GatherAllocatedState()
	require.NoError(t, err)
	_, err = tracker.Get("test", "claim")
	require.NoError(t, err)
	assert.Equal(t, before, tracker.Generation(), "reads keep the generation")
}

func TestSessionClaimTrackerConsumableCapacityWithoutGate(t *testing.T) {
	shared := structured.MakeDeviceID("driver", "node0", "shared")
	dedicated := structured.MakeDeviceID("driver", "node0", "dedicated")
	claim := func(name string, results ...resourceapi.DeviceRequestAllocationResult) *resourceapi.ResourceClaim {
		return &resourceapi.ResourceClaim{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test", UID: types.UID(name), ResourceVersion: "1"},
			Status: resourceapi.ResourceClaimStatus{Allocation: &resourceapi.AllocationResult{
				Devices: resourceapi.DeviceAllocationResult{Results: results},
			}},
		}
	}
	share := func(id string) resourceapi.DeviceRequestAllocationResult {
		return resourceapi.DeviceRequestAllocationResult{
			Driver: "driver", Pool: "node0", Device: "shared", ShareID: ptr.To(types.UID(id)),
			ConsumedCapacity: map[resourceapi.QualifiedName]resource.Quantity{"memory": resource.MustParse("4Gi")},
		}
	}
	holder := claim("holder", share("a"),
		resourceapi.DeviceRequestAllocationResult{Driver: "driver", Pool: "node0", Device: "dedicated"})
	manager := NewSessionDRAManager([]*resourceapi.ResourceClaim{holder}, nil,
		informers.NewSharedInformerFactory(fake.NewSimpleClientset(), 0))
	tracker, ok := manager.ResourceClaims().(*SessionClaimTracker)
	require.True(t, ok)

	// Without the allocator feature the upstream tracker (gate off) takes the shared device whole.
	state, err := tracker.GatherAllocatedState()
	require.NoError(t, err)
	assert.True(t, state.AllocatedDevices.Has(shared))

	SetConsumableCapacity(manager, true)
	state, err = tracker.GatherAllocatedState()
	require.NoError(t, err)
	assert.False(t, state.AllocatedDevices.Has(shared), "a share does not take the device")
	assert.True(t, state.AllocatedDevices.Has(dedicated))
	assert.True(t, state.AllocatedSharedDeviceIDs.Has(structured.MakeSharedDeviceID(shared, ptr.To(types.UID("a")))))
	memory := state.AggregatedCapacity[shared]["memory"]
	assert.Zero(t, memory.Cmp(resource.MustParse("4Gi")))

	// In-flight shares count until they are removed.
	inFlight := claim("in-flight", share("b"))
	require.NoError(t, tracker.SignalClaimPendingAllocation(inFlight.UID, inFlight))
	state, err = tracker.GatherAllocatedState()
	require.NoError(t, err)
	assert.True(t, state.AllocatedSharedDeviceIDs.Has(structured.MakeSharedDeviceID(shared, ptr.To(types.UID("b")))))
	memory = state.AggregatedCapacity[shared]["memory"]
	assert.Zero(t, memory.Cmp(resource.MustParse("8Gi")))

	assert.True(t, tracker.RemoveClaimPendingAllocation(inFlight.UID))
	state, err = tracker.GatherAllocatedState()
	require.NoError(t, err)
	assert.Equal(t, 1, state.AllocatedSharedDeviceIDs.Len())
	memory = state.AggregatedCapacity[shared]["memory"]
	assert.Zero(t, memory.Cmp(resource.MustParse("4Gi")))

	// A claim in flight while its cached copy carries the same allocation (an
	// evicted and rolled back binding) counts its share once.
	require.NoError(t, tracker.SignalClaimPendingAllocation(holder.UID, holder.DeepCopy()))
	state, err = tracker.GatherAllocatedState()
	require.NoError(t, err)
	assert.Equal(t, 1, state.AllocatedSharedDeviceIDs.Len())
	assert.True(t, state.AllocatedDevices.Has(dedicated))
	memory = state.AggregatedCapacity[shared]["memory"]
	assert.Zero(t, memory.Cmp(resource.MustParse("4Gi")), "the cached and in-flight copies are one share")
}
