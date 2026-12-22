// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package dynamicresources

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	resourceapi "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ksf "k8s.io/kube-scheduler/framework"
)

type countingClaimTracker struct {
	ksf.ResourceClaimTracker
	lists int
}

func (c *countingClaimTracker) List() ([]*resourceapi.ResourceClaim, error) {
	c.lists++
	return c.ResourceClaimTracker.List()
}

type lookupDRAManager struct {
	ksf.SharedDRAManager
	tracker ksf.ResourceClaimTracker
}

func (m lookupDRAManager) ResourceClaims() ksf.ResourceClaimTracker { return m.tracker }

func TestExtendedClaimLookupUsesCurrentSessionState(t *testing.T) {
	for _, indexed := range []bool{true, false} {
		name := "fallback"
		if indexed {
			name = "session-index"
		}
		t.Run(name, func(t *testing.T) {
			pod := lifecyclePod("holder")
			claim := buildSpecialClaim(pod)
			claim.Name = "real-claim"
			claim.UID = "real-claim-uid"
			claim.ResourceVersion = "1"
			claim.Status.Allocation = lifecycleAllocation(false)
			plugin, ssn := lifecycleSession([]*resourceapi.ResourceClaim{claim})
			plugin.assumePendingClaims(ssn)
			if !indexed {
				plugin.existingExtendedClaimsByPod = nil
			}
			tracker := &countingClaimTracker{ResourceClaimTracker: plugin.manager.ResourceClaims()}
			plugin.manager = lookupDRAManager{SharedDRAManager: plugin.manager, tracker: tracker}

			found, err := plugin.getPodExtendedResourcesClaim(pod)
			require.NoError(t, err)
			require.Equal(t, claim.UID, found.UID)
			found.Status.Allocation = nil
			require.NoError(t, tracker.AssumeClaimAfterAPICall(found))

			found, err = plugin.getPodExtendedResourcesClaim(pod)
			require.NoError(t, err)
			require.Nil(t, found.Status.Allocation, "lookup must see assumptions rather than the initial snapshot")
			found.Status.Allocation = lifecycleAllocation(false)
			require.NoError(t, tracker.AssumeClaimAfterAPICall(found))
			found, err = plugin.getPodExtendedResourcesClaim(pod)
			require.NoError(t, err)
			require.NotNil(t, found.Status.Allocation)
			expectedLists := 0
			if !indexed {
				expectedLists = 1
			}
			require.Equal(t, expectedLists, tracker.lists)

			// Returned claims must be safe for speculative mutation before assumption.
			found.Status.Allocation = nil
			current, err := tracker.Get(claim.Namespace, claim.Name)
			require.NoError(t, err)
			require.NotNil(t, current.Status.Allocation)
			plugin.assumePendingClaims(ssn)
			require.Len(t, plugin.existingExtendedClaimsByPod, 1)
			plugin.OnSessionClose(ssn)
			require.Nil(t, plugin.existingExtendedClaimsByPod)
		})
	}
}

func BenchmarkExtendedClaimLookup(b *testing.B) {
	pod := lifecyclePod("holder")
	claim := buildSpecialClaim(pod)
	claim.Name = "real-claim"
	claim.UID = "real-claim-uid"
	claims := make([]*resourceapi.ResourceClaim, 10001)
	for i := range claims[:10000] {
		claims[i] = &resourceapi.ResourceClaim{ObjectMeta: metav1.ObjectMeta{Namespace: pod.Namespace, Name: fmt.Sprintf("ordinary-%d", i)}}
	}
	claims[10000] = claim
	plugin, ssn := lifecycleSession(claims)
	plugin.assumePendingClaims(ssn)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		found, err := plugin.getPodExtendedResourcesClaim(pod)
		if err != nil || found == nil {
			b.Fatalf("claim lookup failed: %v", err)
		}
	}
}
