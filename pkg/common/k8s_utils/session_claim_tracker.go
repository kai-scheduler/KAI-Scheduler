// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package k8s_utils

import (
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apiserver/pkg/util/feature"
	"k8s.io/dynamic-resource-allocation/structured"
	ksf "k8s.io/kube-scheduler/framework"
	kubefeatures "k8s.io/kubernetes/pkg/features"
	"k8s.io/utils/ptr"
)

type holderKey struct {
	id       string
	inFlight bool
}

func cacheClaimKey(claim *resourceapi.ResourceClaim) holderKey {
	return holderKey{id: claim.Namespace + "/" + claim.Name}
}

func inFlightKey(claimUID types.UID) holderKey {
	return holderKey{id: string(claimUID), inFlight: true}
}

// SessionClaimTracker indexes, per dedicated device, the claims allocated to it. The upstream
// allocated set is not reference counted: un-assuming one of two claims allocated to a device
// drops the device although the other claim still holds it. It is used by a single session, so
// it needs no locking.
type SessionClaimTracker struct {
	ksf.ResourceClaimTracker

	holders      map[structured.DeviceID]map[holderKey]*resourceapi.ResourceClaim
	claimDevices map[holderKey][]structured.DeviceID
	// shared are the devices that had more than one holder: the only ones the upstream set can drop.
	shared sets.Set[structured.DeviceID]
	// generation is bumped by every mutating call, even a failed one, so callers can reuse what
	// they derived from an unchanged state.
	generation uint64
	// inFlight are the claims signalled as pending allocation, by claim UID.
	inFlight map[types.UID]*resourceapi.ResourceClaim
	// consumableCapacity is set when the session allocator has ConsumableCapacity on. The
	// upstream tracker only splits out consumable capacity shares when the
	// DRAConsumableCapacity gate is enabled, so without the gate it counts a shared device
	// as taken by its first share.
	consumableCapacity bool
}

type sessionDRAManager struct {
	ksf.SharedDRAManager
	claims *SessionClaimTracker
}

func (m *sessionDRAManager) ResourceClaims() ksf.ResourceClaimTracker {
	return m.claims
}

func newSessionDRAManager(manager ksf.SharedDRAManager) ksf.SharedDRAManager {
	tracker := &SessionClaimTracker{
		ResourceClaimTracker: manager.ResourceClaims(),
		holders:              map[structured.DeviceID]map[holderKey]*resourceapi.ResourceClaim{},
		claimDevices:         map[holderKey][]structured.DeviceID{},
		shared:               sets.New[structured.DeviceID](),
		inFlight:             map[types.UID]*resourceapi.ResourceClaim{},
	}
	if claims, err := tracker.List(); err == nil {
		for _, claim := range claims {
			tracker.indexClaim(cacheClaimKey(claim), claim)
		}
	}
	return &sessionDRAManager{SharedDRAManager: manager, claims: tracker}
}

// Generation identifies the tracker's allocated state: equal values mean the state is unchanged.
func (t *SessionClaimTracker) Generation() uint64 {
	return t.generation
}

// SetConsumableCapacity tells the manager's claim tracker whether the session allocator has
// ConsumableCapacity on, so the allocated state it gathers matches what the allocator expects.
func SetConsumableCapacity(manager ksf.SharedDRAManager, enabled bool) {
	if m, ok := manager.(*sessionDRAManager); ok {
		if m.claims.consumableCapacity != enabled {
			m.claims.consumableCapacity = enabled
			m.claims.generation++
		}
	}
}

func (t *SessionClaimTracker) GatherAllocatedState() (*structured.AllocatedState, error) {
	if t.consumableCapacity && !feature.DefaultFeatureGate.Enabled(kubefeatures.DRAConsumableCapacity) {
		return t.gatherConsumableCapacityState()
	}
	state, err := t.ResourceClaimTracker.GatherAllocatedState()
	if err != nil {
		return nil, err
	}
	t.insertHeldSharedDevices(state.AllocatedDevices)
	return state, nil
}

func (t *SessionClaimTracker) ListAllAllocatedDevices() (sets.Set[structured.DeviceID], error) {
	devices, err := t.ResourceClaimTracker.ListAllAllocatedDevices()
	if err != nil {
		return nil, err
	}
	t.insertHeldSharedDevices(devices)
	return devices, nil
}

// gatherConsumableCapacityState builds the allocated state from the session claims and the
// in-flight claims the way the upstream tracker does with DRAConsumableCapacity enabled:
// results with a share ID count as a share and its consumed capacity, the others as a
// dedicated device. A claim that is in flight is counted once, from its in-flight copy. The
// session cache gets no informer updates, so it needs no revision check.
func (t *SessionClaimTracker) gatherConsumableCapacityState() (*structured.AllocatedState, error) {
	claims, err := t.List()
	if err != nil {
		return nil, err
	}
	state := &structured.AllocatedState{
		AllocatedDevices:         sets.New[structured.DeviceID](),
		AllocatedSharedDeviceIDs: sets.New[structured.SharedDeviceID](),
		AggregatedCapacity:       structured.NewConsumedCapacityCollection(),
	}
	add := func(claim *resourceapi.ResourceClaim) {
		if claim.Status.Allocation == nil {
			return
		}
		for _, result := range claim.Status.Allocation.Devices.Results {
			if ptr.Deref(result.AdminAccess, false) {
				continue
			}
			device := structured.MakeDeviceID(result.Driver, result.Pool, result.Device)
			if result.ShareID == nil {
				state.AllocatedDevices.Insert(device)
				continue
			}
			state.AllocatedSharedDeviceIDs.Insert(structured.MakeSharedDeviceID(device, result.ShareID))
			if result.ConsumedCapacity != nil {
				state.AggregatedCapacity.Insert(structured.NewDeviceConsumedCapacity(device, result.ConsumedCapacity))
			}
		}
	}
	for _, claim := range claims {
		// An in-flight claim supersedes its cached copy: after an evict and
		// rollback of a pending binding both can carry the same allocation, and
		// counting both would consume the share's capacity twice.
		if _, ok := t.inFlight[claim.UID]; ok {
			continue
		}
		add(claim)
	}
	for _, claim := range t.inFlight {
		add(claim)
	}
	return state, nil
}

func (t *SessionClaimTracker) insertHeldSharedDevices(devices sets.Set[structured.DeviceID]) {
	for device := range t.shared {
		if len(t.holders[device]) > 0 {
			devices.Insert(device)
		}
	}
}

func (t *SessionClaimTracker) AssumeClaimAfterAPICall(claim *resourceapi.ResourceClaim) error {
	t.generation++
	if err := t.ResourceClaimTracker.AssumeClaimAfterAPICall(claim); err != nil {
		return err
	}
	t.indexClaim(cacheClaimKey(claim), claim)
	return nil
}

func (t *SessionClaimTracker) AssumedClaimRestore(namespace, claimName string) {
	t.generation++
	t.ResourceClaimTracker.AssumedClaimRestore(namespace, claimName)
	claim, err := t.Get(namespace, claimName)
	if err != nil {
		return
	}
	t.indexClaim(cacheClaimKey(claim), claim)
}

func (t *SessionClaimTracker) SignalClaimPendingAllocation(
	claimUID types.UID, allocatedClaim *resourceapi.ResourceClaim,
) error {
	t.generation++
	if err := t.ResourceClaimTracker.SignalClaimPendingAllocation(claimUID, allocatedClaim); err != nil {
		return err
	}
	t.inFlight[claimUID] = allocatedClaim
	t.indexClaim(inFlightKey(claimUID), allocatedClaim)
	return nil
}

func (t *SessionClaimTracker) RemoveClaimPendingAllocation(claimUID types.UID) bool {
	t.generation++
	deleted := t.ResourceClaimTracker.RemoveClaimPendingAllocation(claimUID)
	delete(t.inFlight, claimUID)
	t.indexClaim(inFlightKey(claimUID), nil)
	return deleted
}

func (t *SessionClaimTracker) indexClaim(key holderKey, claim *resourceapi.ResourceClaim) {
	for _, device := range t.claimDevices[key] {
		delete(t.holders[device], key)
		if len(t.holders[device]) == 0 {
			delete(t.holders, device)
		}
	}
	delete(t.claimDevices, key)

	devices := DedicatedDevices(claim)
	if len(devices) == 0 {
		return
	}
	t.claimDevices[key] = devices
	for _, device := range devices {
		if t.holders[device] == nil {
			t.holders[device] = map[holderKey]*resourceapi.ResourceClaim{}
		}
		t.holders[device][key] = claim
		if len(t.holders[device]) > 1 {
			t.shared.Insert(device)
		}
	}
}

// DedicatedDevices returns the devices the claim's allocation takes exclusively. Admin access
// does not take a device, and consumable capacity shares are tracked by the allocator separately.
func DedicatedDevices(claim *resourceapi.ResourceClaim) []structured.DeviceID {
	if claim == nil || claim.Status.Allocation == nil {
		return nil
	}
	var devices []structured.DeviceID
	for _, result := range claim.Status.Allocation.Devices.Results {
		if ptr.Deref(result.AdminAccess, false) || result.ShareID != nil {
			continue
		}
		devices = append(devices, structured.MakeDeviceID(result.Driver, result.Pool, result.Device))
	}
	return devices
}
