// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package dynamicresources

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/dynamic-resource-allocation/cel"
	"k8s.io/dynamic-resource-allocation/structured"
	ksf "k8s.io/kube-scheduler/framework"
	"k8s.io/utils/ptr"

	featuregates "github.com/kai-scheduler/KAI-scheduler/pkg/common/feature_gates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/k8s_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

const (
	testDeviceClass = "device.example.com"
	testDriver      = "driver.example.com"
	testNamespace   = "test"
)

type cacheTestCluster struct {
	plugin *draPlugin
	ssn    *framework.Session
	nodes  []*node_info.NodeInfo
	tasks  []*pod_info.PodInfo
	job    *podgroup_info.PodGroupInfo
}

// newCacheTestCluster builds nodes with devicesPerNode devices each, the first heldPerNode of them
// allocated to running claims, and one pending task per entry of deviceCounts, each with an
// unallocated claim for that many devices.
func newCacheTestCluster(
	tb testing.TB, nodeCount, devicesPerNode, heldPerNode int, deviceCounts []int64,
) *cacheTestCluster {
	tb.Helper()
	featuregates.SetDynamicResourcesEnabledForTest(true)
	tb.Cleanup(func() { featuregates.SetDynamicResourcesEnabledForTest(false) })

	objects := []runtime.Object{&resourceapi.DeviceClass{ObjectMeta: metav1.ObjectMeta{Name: testDeviceClass}}}
	cluster := &cacheTestCluster{ssn: &framework.Session{ClusterInfo: &api.ClusterInfo{
		Nodes: map[string]*node_info.NodeInfo{},
	}}}
	for i := range nodeCount {
		name := fmt.Sprintf("node-%d", i)
		node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
		nodeInfo := &node_info.NodeInfo{Name: name, Node: node}
		cluster.nodes = append(cluster.nodes, nodeInfo)
		cluster.ssn.ClusterInfo.Nodes[name] = nodeInfo

		slice := &resourceapi.ResourceSlice{
			ObjectMeta: metav1.ObjectMeta{Name: name + "-devices"},
			Spec: resourceapi.ResourceSliceSpec{
				Driver:   testDriver,
				NodeName: ptr.To(name),
				Pool:     resourceapi.ResourcePool{Name: name, ResourceSliceCount: 1},
			},
		}
		for d := range devicesPerNode {
			slice.Spec.Devices = append(slice.Spec.Devices, resourceapi.Device{Name: fmt.Sprintf("dev-%d", d)})
		}
		objects = append(objects, slice)
	}

	var claims []*resourceapi.ResourceClaim
	for _, node := range cluster.nodes {
		for d := range heldPerNode {
			name := fmt.Sprintf("held-%s-%d", node.Name, d)
			claims = append(claims, &resourceapi.ResourceClaim{
				ObjectMeta: metav1.ObjectMeta{
					Name: name, Namespace: testNamespace, UID: types.UID(name), ResourceVersion: "1",
				},
				Status: resourceapi.ResourceClaimStatus{Allocation: &resourceapi.AllocationResult{
					Devices: resourceapi.DeviceAllocationResult{Results: []resourceapi.DeviceRequestAllocationResult{
						{Request: "devices", Driver: testDriver, Pool: node.Name, Device: fmt.Sprintf("dev-%d", d)},
					}},
				}},
			})
		}
	}
	for i, count := range deviceCounts {
		claimName := fmt.Sprintf("claim-%d", i)
		claims = append(claims, &resourceapi.ResourceClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name: claimName, Namespace: testNamespace, UID: types.UID(claimName + "-uid"), ResourceVersion: "1",
			},
			Spec: resourceapi.ResourceClaimSpec{Devices: resourceapi.DeviceClaim{
				Requests: []resourceapi.DeviceRequest{{
					Name: "devices",
					Exactly: &resourceapi.ExactDeviceRequest{
						DeviceClassName: testDeviceClass,
						AllocationMode:  resourceapi.DeviceAllocationModeExactCount,
						Count:           count,
					},
				}},
			}},
		})
		pod := &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name: fmt.Sprintf("pod-%d", i), Namespace: testNamespace, UID: types.UID(fmt.Sprintf("pod-%d-uid", i)),
			},
			Spec: v1.PodSpec{ResourceClaims: []v1.PodResourceClaim{{Name: "devices", ResourceClaimName: ptr.To(claimName)}}},
		}
		cluster.tasks = append(cluster.tasks, pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap()))
	}
	cluster.job = &podgroup_info.PodGroupInfo{}

	client := fake.NewSimpleClientset(objects...)
	factory := informers.NewSharedInformerFactory(client, 0)
	factory.Resource().V1().ResourceSlices().Informer()
	factory.Resource().V1().DeviceClasses().Informer()
	ctx, cancel := context.WithCancel(context.Background())
	tb.Cleanup(cancel)
	factory.Start(ctx.Done())
	factory.WaitForCacheSync(ctx.Done())
	sliceTracker, err := k8s_utils.StartResourceSliceTracker(factory, client)
	require.NoError(tb, err)
	tb.Cleanup(sliceTracker.Stop)

	manager := k8s_utils.NewSessionDRAManager(claims, sliceTracker, factory)
	require.Eventually(tb, func() bool {
		slices, err := manager.ResourceSlices().ListWithDeviceTaintRules()
		return err == nil && len(slices) == nodeCount
	}, 5*time.Second, time.Millisecond)

	cluster.plugin = &draPlugin{
		manager:  manager,
		celCache: cel.NewCache(defaultMaxCelCacheEntries, cel.Features{}),
	}
	return cluster
}

func (c *cacheTestCluster) allocate(tb testing.TB, task *pod_info.PodInfo, node *node_info.NodeInfo) {
	tb.Helper()
	task.NodeName = node.Name
	c.plugin.allocateHandlerFn(c.ssn)(&framework.Event{Task: task})
	require.Empty(tb, c.unallocatedClaims(tb, task), "task %s should be allocated on %s", task.Name, node.Name)
}

func (c *cacheTestCluster) deallocate(tb testing.TB, task *pod_info.PodInfo) {
	tb.Helper()
	c.plugin.deallocateHandlerFn(c.ssn)(&framework.Event{Task: task})
	task.NodeName = ""
	require.NotEmpty(tb, c.unallocatedClaims(tb, task), "task %s should be deallocated", task.Name)
}

func (c *cacheTestCluster) unallocatedClaims(tb testing.TB, task *pod_info.PodInfo) []*resourceapi.ResourceClaim {
	tb.Helper()
	var claims []*resourceapi.ResourceClaim
	for _, podClaim := range task.Pod.Spec.ResourceClaims {
		claim, err := c.plugin.manager.ResourceClaims().Get(task.Namespace, *podClaim.ResourceClaimName)
		require.NoError(tb, err)
		if claim.Status.Allocation == nil {
			claims = append(claims, claim)
		}
	}
	return claims
}

// freshAllocate allocates on one node with an allocator built for that call alone.
func freshAllocate(
	tb testing.TB, manager ksf.SharedDRAManager, node *v1.Node, claims []*resourceapi.ResourceClaim,
) []resourceapi.AllocationResult {
	tb.Helper()
	state, err := manager.ResourceClaims().GatherAllocatedState()
	require.NoError(tb, err)
	slices, err := manager.ResourceSlices().ListWithDeviceTaintRules()
	require.NoError(tb, err)
	allocator, err := structured.NewAllocator(context.Background(), structured.Features{}, *state,
		manager.DeviceClasses(), slices, cel.NewCache(defaultMaxCelCacheEntries, cel.Features{}))
	require.NoError(tb, err)
	results, err := allocator.Allocate(context.Background(), node, claims)
	require.NoError(tb, err)
	return results
}

// requireMatchesFresh checks filter and allocate against a per-node allocator for every pending
// task and node. preFilter is skipped on purpose: the cache must stay correct without it.
func (c *cacheTestCluster) requireMatchesFresh(t *testing.T, step string) {
	t.Helper()
	for _, task := range c.tasks {
		if task.NodeName != "" {
			continue
		}
		claims := c.unallocatedClaims(t, task)
		for _, node := range c.nodes {
			expected := freshAllocate(t, c.plugin.manager, node.Node, claims)
			expectFit := len(expected) == len(claims)

			filterErr := c.plugin.filter(task, c.job, node)
			require.Equal(t, expectFit, filterErr == nil,
				"%s: task %s on node %s: filter error %v", step, task.Name, node.Name, filterErr)

			got, err := c.plugin.allocate(task, node.Node, claims)
			require.NoError(t, err)
			require.Equal(t, expected, got, "%s: task %s on node %s", step, task.Name, node.Name)
		}
	}
}

func TestFilterMatchesPerNodeAllocator(t *testing.T) {
	c := newCacheTestCluster(t, 4, 3, 1, []int64{1, 1, 1, 2, 2})
	t0, t1, t2, t3, t4 := c.tasks[0], c.tasks[1], c.tasks[2], c.tasks[3], c.tasks[4]
	n0, n1 := c.nodes[0], c.nodes[1]

	require.NoError(t, c.plugin.preFilter(t0, c.job))
	c.requireMatchesFresh(t, "initial")

	c.allocate(t, t0, n0)
	c.requireMatchesFresh(t, "allocate t0 on n0")

	c.allocate(t, t1, n0)
	c.requireMatchesFresh(t, "allocate t1 on n0, n0 full")

	c.allocate(t, t3, n1)
	c.requireMatchesFresh(t, "allocate t3 on n1, n1 full")

	// Statement rollbacks undo operations newest first through the same deallocate events.
	c.deallocate(t, t3)
	c.requireMatchesFresh(t, "roll back t3")

	c.deallocate(t, t0)
	c.requireMatchesFresh(t, "deallocate t0")

	require.NoError(t, c.plugin.preFilter(t4, c.job))
	c.allocate(t, t4, n1)
	c.allocate(t, t2, n0)
	c.requireMatchesFresh(t, "allocate t4 on n1 and t2 on n0")

	c.deallocate(t, t2)
	c.deallocate(t, t4)
	c.deallocate(t, t1)
	c.requireMatchesFresh(t, "everything rolled back")
}

func TestFilterReusesAllocatorUntilClaimsChange(t *testing.T) {
	c := newCacheTestCluster(t, 2, 1, 0, []int64{1, 1})
	taskA, taskB := c.tasks[0], c.tasks[1]
	node := c.nodes[0]

	require.NoError(t, c.plugin.preFilter(taskA, c.job))
	require.NoError(t, c.plugin.filter(taskA, c.job, node))
	built := c.plugin.allocator
	require.NotNil(t, built)
	require.NoError(t, c.plugin.filter(taskA, c.job, c.nodes[1]))
	require.True(t, built == c.plugin.allocator, "allocator should be reused while no claim changes")
	require.NoError(t, c.plugin.filter(taskB, c.job, node))
	require.False(t, built == c.plugin.allocator, "another task should get its own allocator")
	builtB := c.plugin.allocator

	c.allocate(t, taskA, node)
	require.Error(t, c.plugin.filter(taskB, c.job, node), "the only device on the node is taken")
	require.False(t, builtB == c.plugin.allocator, "allocator should be rebuilt after an allocation")

	c.deallocate(t, taskA)
	require.NoError(t, c.plugin.filter(taskB, c.job, node), "the device is free again")
}

func TestFilterSeesPendingAllocations(t *testing.T) {
	c := newCacheTestCluster(t, 1, 1, 0, []int64{1})
	task, node := c.tasks[0], c.nodes[0]
	require.NoError(t, c.plugin.preFilter(task, c.job))
	require.NoError(t, c.plugin.filter(task, c.job, node))

	inFlight := &resourceapi.ResourceClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "in-flight", Namespace: testNamespace, UID: "in-flight-uid"},
		Status: resourceapi.ResourceClaimStatus{Allocation: &resourceapi.AllocationResult{
			Devices: resourceapi.DeviceAllocationResult{Results: []resourceapi.DeviceRequestAllocationResult{
				{Request: "devices", Driver: testDriver, Pool: node.Name, Device: "dev-0"},
			}},
		}},
	}
	tracker := c.plugin.manager.ResourceClaims()
	require.NoError(t, tracker.SignalClaimPendingAllocation(inFlight.UID, inFlight))
	require.Error(t, c.plugin.filter(task, c.job, node))

	tracker.RemoveClaimPendingAllocation(inFlight.UID)
	require.NoError(t, c.plugin.filter(task, c.job, node))
}

// Allocators keep no per-pod state between calls, so allocate must succeed on an allocator rebuilt
// after the task's preFilter and filter.
func TestAllocateAfterAllocatorRebuilt(t *testing.T) {
	c := newCacheTestCluster(t, 1, 2, 0, []int64{1, 1})
	taskA, taskB := c.tasks[0], c.tasks[1]
	node := c.nodes[0]

	require.NoError(t, c.plugin.preFilter(taskA, c.job))
	require.NoError(t, c.plugin.filter(taskA, c.job, node))
	filtered := c.plugin.allocator

	// Another task's preFilter drops the allocator; its allocation then changes the claim state.
	require.NoError(t, c.plugin.preFilter(taskB, c.job))
	c.allocate(t, taskB, node)
	c.allocate(t, taskA, node)
	require.False(t, filtered == c.plugin.allocator, "allocate should have used a rebuilt allocator")

	device := func(task *pod_info.PodInfo) string {
		claim, err := c.plugin.manager.ResourceClaims().Get(task.Namespace, *task.Pod.Spec.ResourceClaims[0].ResourceClaimName)
		require.NoError(t, err)
		return claim.Status.Allocation.Devices.Results[0].Device
	}
	require.NotEqual(t, device(taskB), device(taskA), "the tasks must get different devices")
}

// BenchmarkFilterAllNodes runs the predicate path of one pending task across every node of a
// cluster whose nodes are half allocated.
func BenchmarkFilterAllNodes(b *testing.B) {
	for _, nodeCount := range []int{100, 500} {
		b.Run(fmt.Sprintf("nodes=%d", nodeCount), func(b *testing.B) {
			c := newCacheTestCluster(b, nodeCount, 8, 4, []int64{4})
			task := c.tasks[0]
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if err := c.plugin.preFilter(task, c.job); err != nil {
					b.Fatal(err)
				}
				for _, node := range c.nodes {
					if err := c.plugin.filter(task, c.job, node); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}

type unversionedDRAManager struct{ ksf.SharedDRAManager }

type unversionedClaimTracker struct{ ksf.ResourceClaimTracker }

func (m unversionedDRAManager) ResourceClaims() ksf.ResourceClaimTracker {
	return unversionedClaimTracker{m.SharedDRAManager.ResourceClaims()}
}

func TestFilterRequiresGenerationTracker(t *testing.T) {
	c := newCacheTestCluster(t, 1, 1, 0, []int64{1})
	c.plugin.manager = unversionedDRAManager{c.plugin.manager}
	task := c.tasks[0]

	require.NoError(t, c.plugin.preFilter(task, c.job))
	require.ErrorContains(t, c.plugin.filter(task, c.job, c.nodes[0]), "does not report a generation")
}
