// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package dynamicresources

import (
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
	"k8s.io/dynamic-resource-allocation/deviceclass/extendedresourcecache"
	"k8s.io/dynamic-resource-allocation/structured"
	"k8s.io/klog/v2"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/k8s_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_affinity"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
	"github.com/kai-scheduler/api/utilities/resources"
)

func lifecycleAllocation(shared bool) *resourceapi.AllocationResult {
	result := resourceapi.DeviceRequestAllocationResult{Request: "req", Driver: "nic.example.com", Pool: "node0", Device: "nic-0"}
	if shared {
		result.ShareID = ptr.To(types.UID("share-0"))
		result.ConsumedCapacity = map[resourceapi.QualifiedName]resource.Quantity{"memory": resource.MustParse("4Gi")}
	}
	return &resourceapi.AllocationResult{Devices: resourceapi.DeviceAllocationResult{Results: []resourceapi.DeviceRequestAllocationResult{result}}}
}

func lifecyclePod(name string) *v1.Pod {
	return &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test", UID: types.UID(name)}, Spec: v1.PodSpec{Containers: []v1.Container{{Name: "main", Resources: v1.ResourceRequirements{Requests: v1.ResourceList{"example.com/nic": resource.MustParse("1")}}}}}}
}

func lifecycleSession(claims []*resourceapi.ResourceClaim, tasks ...*pod_info.PodInfo) (*draPlugin, *framework.Session) {
	factory := informers.NewSharedInformerFactory(fake.NewClientset(), 0)
	plugin := &draPlugin{manager: k8s_utils.NewSessionDRAManager(claims, nil, factory), deviceClassByResource: extendedresourcecache.NewExtendedResourceCache(klog.Background())}
	plugin.deviceClassByResource.OnAdd(&resourceapi.DeviceClass{ObjectMeta: metav1.ObjectMeta{Name: "nic"}, Spec: resourceapi.DeviceClassSpec{ExtendedResourceName: ptr.To("example.com/nic")}}, false)
	groupID := common_info.NewPodGroupID("test", "group")
	ssn := &framework.Session{ClusterInfo: &api.ClusterInfo{ResourceClaims: claims, PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{groupID: podgroup_info.NewPodGroupInfo(groupID, tasks...)}}}
	return plugin, ssn
}

func assertLifecycleState(t *testing.T, plugin *draPlugin, shared bool, occupied bool) {
	t.Helper()
	state, err := plugin.manager.ResourceClaims().GatherAllocatedState()
	require.NoError(t, err)
	device := structured.MakeDeviceID("nic.example.com", "node0", "nic-0")
	if !shared {
		require.Equal(t, occupied, state.AllocatedDevices.Has(device))
		return
	}
	if !occupied {
		require.Empty(t, state.AggregatedCapacity[device])
		return
	}

	consumed := state.AggregatedCapacity[device]["memory"]
	require.NotNil(t, consumed)
	require.Equal(t, "4Gi", consumed.String())
}

func TestPendingOrdinaryClaimLifecycle(t *testing.T) {
	for _, shared := range []bool{false, true} {
		for _, persisted := range []bool{false, true} {
			name := "exclusive"
			if shared {
				name = "consumable"
			}
			if persisted {
				name += "/persisted"
			} else {
				name += "/pending"
			}
			t.Run(name, func(t *testing.T) {
				oldMutable, oldGate := feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate
				gate := oldMutable.DeepCopy()
				feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate = gate, gate
				t.Cleanup(func() { feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate = oldMutable, oldGate })
				require.NoError(t, gate.Set("DRAConsumableCapacity=true"))
				claim := &resourceapi.ResourceClaim{ObjectMeta: metav1.ObjectMeta{Name: "shared", Namespace: "test", UID: "real-claim", ResourceVersion: "1"}}
				allocation := lifecycleAllocation(shared)
				if persisted {
					claim.Status.Allocation = allocation.DeepCopy()
				}
				tasks := make([]*pod_info.PodInfo, 0, 2)
				for _, name := range []string{"a", "b"} {
					pod := lifecyclePod(name)
					pod.Spec.ResourceClaims = []v1.PodResourceClaim{{Name: "ref", ResourceClaimName: ptr.To(claim.Name)}}
					request := &schedulingv1alpha2.BindRequest{Spec: schedulingv1alpha2.BindRequestSpec{ResourceClaimAllocations: []schedulingv1alpha2.ResourceClaimAllocation{{Name: "ref", Allocation: allocation.DeepCopy()}}}}
					task := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap(), pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claim}, BindRequest: bindrequest_info.NewBindRequestInfo(request)})
					tasks = append(tasks, task)
				}
				plugin, ssn := lifecycleSession([]*resourceapi.ResourceClaim{claim}, tasks...)
				plugin.assumePendingClaims(ssn)
				tracker := plugin.manager.ResourceClaims()
				assertLifecycleState(t, plugin, shared, true)
				saved := tasks[0].ResourceClaimInfo.Clone()
				plugin.deallocateHandlerFn(ssn)(&framework.Event{Task: tasks[0]})
				assertLifecycleState(t, plugin, shared, true)
				plugin.deallocateHandlerFn(ssn)(&framework.Event{Task: tasks[1]})
				assertLifecycleState(t, plugin, shared, false)
				tasks[0].ResourceClaimInfo = saved
				require.NoError(t, plugin.allocateResourceClaim(tasks[0], &tasks[0].Pod.Spec.ResourceClaims[0], &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node0"}}))
				assertLifecycleState(t, plugin, shared, true)
				require.False(t, tracker.ClaimHasPendingAllocation(claim.UID))
				plugin.deallocateHandlerFn(ssn)(&framework.Event{Task: tasks[0]})
				assertLifecycleState(t, plugin, shared, false)
				require.Empty(t, claim.Status.ReservedFor, "session changes must not mutate the input snapshot")
			})
		}
	}
}

func TestPendingExtendedClaimLifecycle(t *testing.T) {
	for _, phase := range []string{"missing", "created", "allocated", "running"} {
		for _, fallback := range []bool{false, true} {
			name := phase
			if fallback {
				name += "/device-plugin-fallback"
			}
			t.Run(name, func(t *testing.T) {
				pod := lifecyclePod("holder")
				allocation := lifecycleAllocation(false)
				request := &schedulingv1alpha2.BindRequest{Spec: schedulingv1alpha2.BindRequestSpec{ExtendedResourceClaimAllocation: &schedulingv1alpha2.ExtendedResourceClaimAllocation{Allocation: allocation, DeviceRequests: []resourceapi.DeviceRequest{{Name: "req"}}, ContainerMappings: []v1.ContainerExtendedResourceRequest{{ContainerName: "main", ResourceName: "example.com/nic", RequestName: "req"}}}}}
				var claims []*resourceapi.ResourceClaim
				if phase != "missing" {
					claim := buildSpecialClaim(pod)
					claim.Name = "holder-extended-real"
					claim.UID = "real-claim"
					claim.ResourceVersion = "1"
					claim.Spec.Devices.Requests = request.Spec.ExtendedResourceClaimAllocation.DeviceRequests
					if phase != "created" {
						claim.Status.Allocation = allocation.DeepCopy()
						resources.UpsertReservedFor(claim, pod)
					}
					claims = append(claims, claim)
				}
				options := pod_info.TaskInfoOptions{BindRequest: bindrequest_info.NewBindRequestInfo(request)}
				if phase == "running" {
					options.BindRequest = nil
					pod.Status.Phase = v1.PodRunning
					pod.Spec.NodeName = "node0"
					pod.Status.ExtendedResourceClaimStatus = &v1.PodExtendedResourceClaimStatus{ResourceClaimName: claims[0].Name, RequestMappings: request.Spec.ExtendedResourceClaimAllocation.ContainerMappings}
				}
				task := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap(), options)
				plugin, ssn := lifecycleSession(claims, task)
				plugin.assumePendingClaims(ssn)
				var uid types.UID
				if task.ExtendedResourceClaim != nil {
					uid = task.ExtendedResourceClaim.UID
				}
				assertLifecycleState(t, plugin, false, true)
				attachLifecycleStatement(t, plugin, ssn, task)
				for range 3 {
					stmt := ssn.Statement()
					checkpoint := stmt.Checkpoint()
					require.NoError(t, stmt.Evict(task, "speculative reclaim", eviction_info.EvictionMetadata{}))
					assertLifecycleState(t, plugin, false, false)
					if fallback {
						devicePluginNode := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "device-plugin-node"}, Status: v1.NodeStatus{Allocatable: v1.ResourceList{"example.com/nic": resource.MustParse("1")}}}
						require.NoError(t, plugin.allocateExtendedResourceClaim(task, devicePluginNode, &node_info.NodeInfo{Node: devicePluginNode}))
						require.Nil(t, task.ExtendedResourceClaim, "device-plugin placements must omit the extended claim allocation")
						require.True(t, hasExtendedClaimHistory(task), "rollback must recover from BindRequest or Pod status history")
					}
					require.NoError(t, stmt.Rollback(checkpoint))
					assertLifecycleState(t, plugin, false, true)
					require.NotNil(t, task.ExtendedResourceClaim)
					require.Equal(t, phase == "missing", plugin.manager.ResourceClaims().ClaimHasPendingAllocation(task.ExtendedResourceClaim.UID))
					if !fallback || phase != "missing" {
						require.Equal(t, uid, task.ExtendedResourceClaim.UID, "rollback preserves real claim identity")
					}
					require.Equal(t, allocation, task.ExtendedResourceClaim.Allocation.Allocation)
					require.Equal(t, request.Spec.ExtendedResourceClaimAllocation.ContainerMappings, task.ExtendedResourceClaim.Allocation.ContainerMappings)
				}
			})
		}
	}
}

func TestAllocatePodWithoutExtendedClaimHistory(t *testing.T) {
	for _, scenario := range []struct {
		name            string
		ordinaryClaim   bool
		withBindRequest bool
	}{
		{name: "CPU-only pod"},
		{name: "ordinary claim", ordinaryClaim: true},
		{name: "ordinary claim BindRequest", ordinaryClaim: true, withBindRequest: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			pod := lifecyclePod("ordinary")
			pod.Spec.Containers[0].Resources.Requests = v1.ResourceList{v1.ResourceCPU: resource.MustParse("1")}
			if scenario.ordinaryClaim {
				pod.Spec.ResourceClaims = []v1.PodResourceClaim{{Name: "ref", ResourceClaimName: ptr.To("ordinary-claim")}}
			}
			allocation := lifecycleAllocation(false)
			claim := &resourceapi.ResourceClaim{
				ObjectMeta: metav1.ObjectMeta{Name: "ordinary-claim", Namespace: "test", UID: "ordinary-claim", ResourceVersion: "1"},
				Status:     resourceapi.ResourceClaimStatus{Allocation: allocation},
			}
			options := pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claim}}
			if scenario.withBindRequest {
				request := &schedulingv1alpha2.BindRequest{Spec: schedulingv1alpha2.BindRequestSpec{
					ResourceClaimAllocations: []schedulingv1alpha2.ResourceClaimAllocation{{Name: "ref", Allocation: allocation.DeepCopy()}},
				}}
				options.BindRequest = bindrequest_info.NewBindRequestInfo(request)
			}
			task := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap(), options)
			plugin, ssn := lifecycleSession([]*resourceapi.ResourceClaim{claim}, task)
			plugin.assumePendingClaims(ssn)
			attachLifecycleStatement(t, plugin, ssn, task)

			require.False(t, hasExtendedClaimHistory(task))
			plugin.allocateHandlerFn(ssn)(&framework.Event{Task: task})
			require.Nil(t, task.ExtendedResourceClaim)
			require.Nil(t, task.ExtendedResourceClaimAllocation(), "ordinary pods must not gain an implicit claim allocation")
			cached, err := plugin.manager.ResourceClaims().Get("test", "ordinary-claim")
			require.NoError(t, err)
			require.Equal(t, allocation, cached.Status.Allocation)
			consumers := 0
			if scenario.ordinaryClaim {
				consumers = 1
			}
			require.Len(t, cached.Status.ReservedFor, consumers, "only ordinary claim users should gain a reservation")
		})
	}
}

func TestPendingSyntheticClaimsDoNotCollide(t *testing.T) {
	tasks := make([]*pod_info.PodInfo, 0, 2)
	for i, name := range []string{"a", "b"} {
		allocation := lifecycleAllocation(false)
		if i == 1 {
			allocation.Devices.Results[0].Device = "nic-1"
		}
		request := &schedulingv1alpha2.BindRequest{Spec: schedulingv1alpha2.BindRequestSpec{ExtendedResourceClaimAllocation: &schedulingv1alpha2.ExtendedResourceClaimAllocation{Allocation: allocation}}}
		tasks = append(tasks, pod_info.NewTaskInfo(lifecyclePod(name), resource_info.NewResourceVectorMap(), pod_info.TaskInfoOptions{BindRequest: bindrequest_info.NewBindRequestInfo(request)}))
	}
	plugin, ssn := lifecycleSession(nil, tasks...)
	plugin.assumePendingClaims(ssn)
	state, err := plugin.manager.ResourceClaims().GatherAllocatedState()
	require.NoError(t, err)
	require.Len(t, state.AllocatedDevices, 2)
	plugin.deallocateHandlerFn(ssn)(&framework.Event{Task: tasks[0]})
	state, err = plugin.manager.ResourceClaims().GatherAllocatedState()
	require.NoError(t, err)
	require.Len(t, state.AllocatedDevices, 1)
	require.NotNil(t, tasks[1].ExtendedResourceClaim)
	require.True(t, state.AllocatedDevices.Has(structured.MakeDeviceID("nic.example.com", "node0", "nic-1")))
}

func attachLifecycleStatement(t *testing.T, plugin *draPlugin, ssn *framework.Session, task *pod_info.PodInfo) {
	t.Helper()
	affinity := pod_affinity.NewMockNodePodAffinityInfo(gomock.NewController(t))
	affinity.EXPECT().AddPod(gomock.Any()).AnyTimes()
	affinity.EXPECT().RemovePod(gomock.Any()).Return(nil).AnyTimes()
	node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node0"}}
	info := node_info.NewNodeInfo(node, affinity, task.VectorMap)
	ssn.ClusterInfo.Nodes = map[string]*node_info.NodeInfo{"node0": info}
	task.NodeName = "node0"
	task.Job = common_info.NewPodGroupID("test", "group")
	group := ssn.ClusterInfo.PodGroupInfos[task.Job]
	require.NoError(t, group.UpdateTaskStatus(task, pod_status.Binding))
	require.NoError(t, info.AddTask(task))
	ssn.AddEventHandler(&framework.EventHandler{AllocateFunc: plugin.allocateHandlerFn(ssn), DeallocateFunc: plugin.deallocateHandlerFn(ssn)})
}

func TestPendingExtendedClaimReallocatedOnAnotherNode(t *testing.T) {
	for _, real := range []bool{false, true} {
		name := "synthetic"
		if real {
			name = "real"
		}
		t.Run(name, func(t *testing.T) {
			pod := lifecyclePod("holder")
			allocation := lifecycleAllocation(false)
			allocation.NodeSelector = &v1.NodeSelector{NodeSelectorTerms: []v1.NodeSelectorTerm{{MatchExpressions: []v1.NodeSelectorRequirement{{Key: v1.LabelHostname, Operator: v1.NodeSelectorOpIn, Values: []string{"node0"}}}}}}
			request := &schedulingv1alpha2.BindRequest{Spec: schedulingv1alpha2.BindRequestSpec{ExtendedResourceClaimAllocation: &schedulingv1alpha2.ExtendedResourceClaimAllocation{Allocation: allocation}}}
			var claims []*resourceapi.ResourceClaim
			if real {
				claim := buildSpecialClaim(pod)
				claim.Name = "real-claim"
				claim.ResourceVersion = "1"
				claim.Status.Allocation = allocation
				resources.UpsertReservedFor(claim, pod)
				claims = []*resourceapi.ResourceClaim{claim}
			}
			task := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap(), pod_info.TaskInfoOptions{BindRequest: bindrequest_info.NewBindRequestInfo(request)})
			plugin, ssn := lifecycleSession(claims, task)
			class := &resourceapi.DeviceClass{ObjectMeta: metav1.ObjectMeta{Name: "nic"}, Spec: resourceapi.DeviceClassSpec{ExtendedResourceName: ptr.To("example.com/nic")}}
			slice := &resourceapi.ResourceSlice{ObjectMeta: metav1.ObjectMeta{Name: "node1"}, Spec: resourceapi.ResourceSliceSpec{Driver: "nic.example.com", NodeName: ptr.To("node1"), Pool: resourceapi.ResourcePool{Name: "node1", Generation: 1, ResourceSliceCount: 1}, Devices: []resourceapi.Device{{Name: "nic-1"}}}}
			client := fake.NewClientset(class, slice)
			factory := informers.NewSharedInformerFactory(client, 0)
			tracker, err := k8s_utils.StartResourceSliceTracker(factory, client)
			require.NoError(t, err)
			t.Cleanup(tracker.Stop)
			stop := make(chan struct{})
			t.Cleanup(func() { close(stop) })
			plugin.manager = k8s_utils.NewSessionDRAManager(claims, tracker, factory)
			factory.Start(stop)
			factory.WaitForCacheSync(stop)
			require.Eventually(t, tracker.HasSynced, time.Second, time.Millisecond)
			plugin.assumePendingClaims(ssn)
			plugin.deallocateHandlerFn(ssn)(&framework.Event{Task: task})
			node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node1", Labels: map[string]string{v1.LabelHostname: "node1"}}}
			require.NoError(t, plugin.allocateExtendedResourceClaim(task, node, &node_info.NodeInfo{Node: node}))
			require.Equal(t, "node1", task.ExtendedResourceClaim.Allocation.Allocation.Devices.Results[0].Pool)
			require.Equal(t, "nic-1", task.ExtendedResourceClaim.Allocation.Allocation.Devices.Results[0].Device)
			state, err := plugin.manager.ResourceClaims().GatherAllocatedState()
			require.NoError(t, err)
			require.False(t, state.AllocatedDevices.Has(structured.MakeDeviceID("nic.example.com", "node0", "nic-0")))
			require.True(t, state.AllocatedDevices.Has(structured.MakeDeviceID("nic.example.com", "node1", "nic-1")))
		})
	}
}

func TestPendingClaimConsumableCapacityAfterRollback(t *testing.T) {
	oldMutable, oldGate := feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate
	gate := oldMutable.DeepCopy()
	feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate = gate, gate
	t.Cleanup(func() { feature.DefaultMutableFeatureGate, feature.DefaultFeatureGate = oldMutable, oldGate })
	require.NoError(t, gate.Set("DRAConsumableCapacity=true"))
	claim := &resourceapi.ResourceClaim{ObjectMeta: metav1.ObjectMeta{Name: "holder", Namespace: "test", UID: "holder", ResourceVersion: "1"}}
	pod := lifecyclePod("holder")
	pod.Spec.ResourceClaims = []v1.PodResourceClaim{{Name: "ref", ResourceClaimName: ptr.To(claim.Name)}}
	request := &schedulingv1alpha2.BindRequest{Spec: schedulingv1alpha2.BindRequestSpec{ResourceClaimAllocations: []schedulingv1alpha2.ResourceClaimAllocation{{Name: "ref", Allocation: lifecycleAllocation(true)}}}}
	task := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap(), pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claim}, BindRequest: bindrequest_info.NewBindRequestInfo(request)})
	plugin, ssn := lifecycleSession([]*resourceapi.ResourceClaim{claim}, task)
	class := &resourceapi.DeviceClass{ObjectMeta: metav1.ObjectMeta{Name: "nic"}}
	slice := &resourceapi.ResourceSlice{ObjectMeta: metav1.ObjectMeta{Name: "node0"}, Spec: resourceapi.ResourceSliceSpec{Driver: "nic.example.com", NodeName: ptr.To("node0"), Pool: resourceapi.ResourcePool{Name: "node0", Generation: 1, ResourceSliceCount: 1}, Devices: []resourceapi.Device{{Name: "nic-0", AllowMultipleAllocations: ptr.To(true), Capacity: map[resourceapi.QualifiedName]resourceapi.DeviceCapacity{"memory": {Value: resource.MustParse("8Gi"), RequestPolicy: &resourceapi.CapacityRequestPolicy{Default: ptr.To(resource.MustParse("4Gi"))}}}}}}}
	client := fake.NewClientset(class, slice)
	factory := informers.NewSharedInformerFactory(client, 0)
	tracker, err := k8s_utils.StartResourceSliceTracker(factory, client)
	require.NoError(t, err)
	t.Cleanup(tracker.Stop)
	plugin.manager = k8s_utils.NewSessionDRAManager([]*resourceapi.ResourceClaim{claim}, tracker, factory)
	plugin.allocatorFeatures.ConsumableCapacity = true
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	factory.Start(stop)
	factory.WaitForCacheSync(stop)
	require.Eventually(t, tracker.HasSynced, time.Second, time.Millisecond)
	plugin.assumePendingClaims(ssn)
	attachLifecycleStatement(t, plugin, ssn, task)
	candidate := func(memory string) *resourceapi.ResourceClaim {
		return &resourceapi.ResourceClaim{ObjectMeta: metav1.ObjectMeta{Name: "candidate", Namespace: "test", UID: "candidate"}, Spec: resourceapi.ResourceClaimSpec{Devices: resourceapi.DeviceClaim{Requests: []resourceapi.DeviceRequest{{Name: "req", Exactly: &resourceapi.ExactDeviceRequest{DeviceClassName: "nic", AllocationMode: resourceapi.DeviceAllocationModeExactCount, Count: 1, Capacity: &resourceapi.CapacityRequirements{Requests: map[resourceapi.QualifiedName]resource.Quantity{"memory": resource.MustParse(memory)}}}}}}}}
	}
	node := ssn.ClusterInfo.Nodes["node0"].Node
	stmt := ssn.Statement()
	checkpoint := stmt.Checkpoint()
	require.NoError(t, stmt.Evict(task, "speculative reclaim", eviction_info.EvictionMetadata{}))
	results, err := plugin.allocate(task, node, []*resourceapi.ResourceClaim{candidate("8Gi")})
	require.NoError(t, err)
	require.Len(t, results, 1, "the reclaimer must be able to use all 8Gi after evicting the holder")
	require.NoError(t, stmt.Rollback(checkpoint))
	assertLifecycleState(t, plugin, true, true)
	results, err = plugin.allocate(task, node, []*resourceapi.ResourceClaim{candidate("4Gi")})
	require.NoError(t, err)
	require.Len(t, results, 1, "another 4Gi must fit after restoring the holder")
	consumed := results[0].Devices.Results[0].ConsumedCapacity["memory"]
	require.Equal(t, "4Gi", consumed.String())
	results, err = plugin.allocate(task, node, []*resourceapi.ResourceClaim{candidate("8Gi")})
	require.NoError(t, err)
	require.Empty(t, results, "restoring the holder must prevent another full-device allocation")
}

func TestSyntheticExtendedClaimIdentity(t *testing.T) {
	pod := lifecyclePod("holder")
	for _, tc := range []struct {
		name      string
		change    func(*resourceapi.ResourceClaim)
		synthetic bool
	}{
		{name: "placeholder owned by this pod", synthetic: true},
		{name: "real generated name", change: func(c *resourceapi.ResourceClaim) { c.Name = "holder-extended-real" }},
		{name: "different pod UID", change: func(c *resourceapi.ResourceClaim) { c.OwnerReferences[0].UID = "other" }},
		{name: "different namespace", change: func(c *resourceapi.ResourceClaim) { c.Namespace = "other" }},
		{name: "non-Pod controller", change: func(c *resourceapi.ResourceClaim) { c.OwnerReferences[0].Kind = "Deployment" }},
		{name: "no controller", change: func(c *resourceapi.ResourceClaim) { c.OwnerReferences = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claim := buildSpecialClaim(pod)
			if tc.change != nil {
				tc.change(claim)
			}
			require.Equal(t, tc.synthetic, isSyntheticExtendedClaim(claim, pod))
		})
	}
}
