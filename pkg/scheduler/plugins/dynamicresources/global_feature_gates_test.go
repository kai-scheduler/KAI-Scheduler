// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package dynamicresources

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apiserver/pkg/util/feature"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/component-base/featuregate"
	"k8s.io/dynamic-resource-allocation/structured"
	kubefeatures "k8s.io/kubernetes/pkg/features"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/k8s_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	k8splugins "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/plugins"
)

func isolateDRAFeatureGates(t *testing.T) featuregate.MutableVersionedFeatureGate {
	t.Helper()
	oldMutable, oldGate := feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate
	gate := oldMutable.DeepCopy()
	feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate = gate, gate
	t.Cleanup(func() { feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate = oldMutable, oldGate })
	return gate
}

func TestEnableSliceFeatureGatesRespectsExplicitValues(t *testing.T) {
	for _, setting := range []string{"", "DRAConsumableCapacity=false", "DRAPartitionableDevices=false", "DRAConsumableCapacity=true"} {
		t.Run("setting="+setting, func(t *testing.T) {
			gate := isolateDRAFeatureGates(t)
			if setting != "" {
				require.NoError(t, gate.Set(setting))
			}
			slices := append(counterBackedGPUSlices("node0"), sliceWithDevices(resourceapi.Device{
				Name: "shared", AllowMultipleAllocations: ptr.To(true),
			}))
			require.NoError(t, enableSliceFeatureGates(gate, slices))
			require.Equal(t, setting != "DRAConsumableCapacity=false", gate.Enabled(kubefeatures.DRAConsumableCapacity))
			require.Equal(t, setting != "DRAPartitionableDevices=false", gate.Enabled(kubefeatures.DRAPartitionableDevices))
			// A later empty slice list must not disable gates or reinterpret claims.
			require.NoError(t, enableSliceFeatureGates(gate, nil))
			require.Equal(t, setting != "DRAConsumableCapacity=false", gate.Enabled(kubefeatures.DRAConsumableCapacity))
		})
	}
}

// Exercise the live informer and actual session opening, rather than changing
// only allocator features: the tracker must capture the detected gate too.
func TestCapacitySliceArrivingAfterStartup(t *testing.T) {
	for _, explicitFalse := range []bool{false, true} {
		name := "automatic"
		if explicitFalse {
			name = "explicit false"
		}
		t.Run(name, func(t *testing.T) {
			gate := isolateDRAFeatureGates(t)
			require.False(t, gate.Enabled(kubefeatures.DRAConsumableCapacity))
			if explicitFalse {
				require.NoError(t, gate.Set("DRAConsumableCapacity=false"))
			}
			ctx := context.Background()
			client := fake.NewClientset(&resourceapi.DeviceClass{ObjectMeta: metav1.ObjectMeta{Name: "nic"}})
			factory := informers.NewSharedInformerFactory(client, 0)
			factory.Resource().V1().DeviceClasses().Informer()
			tracker, err := k8s_utils.StartResourceSliceTracker(factory, client)
			require.NoError(t, err)
			t.Cleanup(tracker.Stop)
			stop := make(chan struct{})
			t.Cleanup(func() { close(stop) })
			factory.Start(stop)
			factory.WaitForCacheSync(stop)
			require.Eventually(t, tracker.HasSynced, time.Second, time.Millisecond)
			plugins := &k8splugins.K8sPlugins{ResourceSliceTracker: tracker, InformerFactory: factory}
			cacheMock := cache.NewMockCache(gomock.NewController(t))
			cacheMock.EXPECT().InternalK8sPlugins().AnyTimes().Return(plugins)
			open := func(claims ...*resourceapi.ResourceClaim) *draPlugin {
				ssn := &framework.Session{Cache: cacheMock, ClusterInfo: &api.ClusterInfo{ResourceClaims: claims}}
				plugin := &draPlugin{maxCelCacheEntries: 10}
				plugin.OnSessionOpen(ssn)
				t.Cleanup(func() { plugin.OnSessionClose(ssn) })
				return plugin
			}
			first := open()
			require.False(t, first.allocatorFeatures.ConsumableCapacity)
			require.False(t, gate.Enabled(kubefeatures.DRAConsumableCapacity))
			first.OnSessionClose(nil)

			slice := sliceWithDevices(resourceapi.Device{Name: "nic-0", AllowMultipleAllocations: ptr.To(true),
				Capacity: map[resourceapi.QualifiedName]resourceapi.DeviceCapacity{"memory": {
					Value: resource.MustParse("8Gi"), RequestPolicy: &resourceapi.CapacityRequestPolicy{Default: ptr.To(resource.MustParse("4Gi"))},
				}},
			})
			slice.Spec.Driver = "nic.example.com"
			_, err = client.ResourceV1().ResourceSlices().Create(ctx, slice, metav1.CreateOptions{})
			require.NoError(t, err)
			require.Eventually(t, func() bool {
				slices, err := tracker.ListPatchedResourceSlices()
				return err == nil && len(slices) == 1
			}, time.Second, time.Millisecond)
			holder := &resourceapi.ResourceClaim{ObjectMeta: metav1.ObjectMeta{Name: "holder", Namespace: "test", UID: "holder", ResourceVersion: "1"},
				Status: resourceapi.ResourceClaimStatus{Allocation: lifecycleAllocation(true)},
			}
			plugin := open(holder)
			require.Equal(t, !explicitFalse, gate.Enabled(kubefeatures.DRAConsumableCapacity))
			require.Equal(t, !explicitFalse, plugin.allocatorFeatures.ConsumableCapacity)
			device := structured.MakeDeviceID("nic.example.com", "node0", "nic-0")
			state, err := plugin.manager.ResourceClaims().GatherAllocatedState()
			require.NoError(t, err)
			if explicitFalse {
				require.True(t, state.AllocatedDevices.Has(device))
				require.Empty(t, state.AggregatedCapacity)
				return
			}
			require.False(t, state.AllocatedDevices.Has(device))
			consumed := state.AggregatedCapacity[device]["memory"]
			require.NotNil(t, consumed)
			require.Equal(t, "4Gi", consumed.String(), "the new tracker must index cached claims with capacity enabled")
			candidate := func(memory string) *resourceapi.ResourceClaim {
				return &resourceapi.ResourceClaim{ObjectMeta: metav1.ObjectMeta{Name: "candidate", Namespace: "test", UID: "candidate"},
					Spec: resourceapi.ResourceClaimSpec{Devices: resourceapi.DeviceClaim{Requests: []resourceapi.DeviceRequest{{
						Name: "req", Exactly: &resourceapi.ExactDeviceRequest{DeviceClassName: "nic", AllocationMode: resourceapi.DeviceAllocationModeExactCount, Count: 1,
							Capacity: &resourceapi.CapacityRequirements{Requests: map[resourceapi.QualifiedName]resource.Quantity{"memory": resource.MustParse(memory)}},
						},
					}}}},
				}
			}
			assertFits := func(memory string, want bool) {
				t.Helper()
				allocator, err := plugin.newAllocator()
				require.NoError(t, err)
				results, err := allocator.Allocate(ctx, &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node0"}}, []*resourceapi.ResourceClaim{candidate(memory)})
				require.NoError(t, err)
				if want {
					require.Len(t, results, 1, "%s must fit alongside the current reservations", memory)
				} else {
					require.Empty(t, results, "%s must not fit alongside the current reservations", memory)
				}
			}
			assertFits("4Gi", true)
			assertFits("8Gi", false)
			// Synthetic claims have no cache entry: upstream must account for them
			// alongside cached claims, then release them without a mirrored map.
			pending := holder.DeepCopy()
			pending.Name, pending.UID = "synthetic", types.UID("synthetic")
			pending.Status.Allocation.Devices.Results[0].ShareID = ptr.To(types.UID("synthetic-share"))
			require.NoError(t, plugin.manager.ResourceClaims().SignalClaimPendingAllocation(pending.UID, pending))
			state, err = plugin.manager.ResourceClaims().GatherAllocatedState()
			require.NoError(t, err)
			consumed = state.AggregatedCapacity[device]["memory"]
			require.NotNil(t, consumed)
			require.Equal(t, "8Gi", consumed.String())
			assertFits("4Gi", false)
			require.True(t, plugin.manager.ResourceClaims().RemoveClaimPendingAllocation(pending.UID))
			assertFits("4Gi", true)
			assertFits("8Gi", false)
			// Gate activation survives a later session with no ResourceSlices.
			require.NoError(t, client.ResourceV1().ResourceSlices().Delete(ctx, slice.Name, metav1.DeleteOptions{}))
			require.Eventually(t, func() bool {
				slices, err := tracker.ListPatchedResourceSlices()
				return err == nil && len(slices) == 0
			}, time.Second, time.Millisecond)
			require.True(t, open(holder).allocatorFeatures.ConsumableCapacity)
		})
	}
}
