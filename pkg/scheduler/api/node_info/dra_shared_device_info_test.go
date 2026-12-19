// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package node_info

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/dynamic-resource-allocation/deviceclass/extendedresourcecache"
	"k8s.io/klog/v2"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_affinity"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	commonconstants "github.com/kai-scheduler/api/constants"
)

const gpuDeviceClass = "gpu.nvidia.com"

// sharedGPUClaim builds a ResourceClaim that requests one GPU device and is
// allocated to the given physical device. The same claim object is referenced
// by every pod that shares the device (status.reservedFor with multiple
// entries), matching a DRA time-slicing / MPS setup.
func sharedGPUClaim(name, namespace, driver, pool, device string) *resourceapi.ResourceClaim {
	return &resourceapi.ResourceClaim{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: resourceapi.ResourceClaimSpec{
			Devices: resourceapi.DeviceClaim{
				Requests: []resourceapi.DeviceRequest{
					{
						Name: "gpu",
						Exactly: &resourceapi.ExactDeviceRequest{
							DeviceClassName: gpuDeviceClass,
							AllocationMode:  resourceapi.DeviceAllocationModeExactCount,
							Count:           1,
						},
					},
				},
			},
		},
		Status: resourceapi.ResourceClaimStatus{
			Allocation: &resourceapi.AllocationResult{
				Devices: resourceapi.DeviceAllocationResult{
					Results: []resourceapi.DeviceRequestAllocationResult{
						{Request: "gpu", Driver: driver, Pool: pool, Device: device},
					},
				},
			},
		},
	}
}

// draConsumerPod builds a running pod that consumes the given claim by name.
func draConsumerPod(name, namespace, nodeName, claimName string) *v1.Pod {
	pod := common_info.BuildPod(namespace, name, nodeName, v1.PodRunning,
		common_info.BuildResourceList("1000m", "1G"), []metav1.OwnerReference{},
		map[string]string{}, map[string]string{
			pod_info.ReceivedResourceTypeAnnotationName: string(pod_info.ReceivedTypeRegular),
			commonconstants.PodGroupAnnotationForPod:    common_info.FakePogGroupId,
		})
	pod.Spec.ResourceClaims = []v1.PodResourceClaim{
		{Name: claimName, ResourceClaimName: ptr.To(claimName)},
	}
	return pod
}

// newGPUNodeInfo builds a NodeInfo for a node with the given whole-GPU count,
// wired with a mock pod-affinity that expects addPods AddPod and rmPods
// RemovePod calls, and a vectorMap that knows the DRA GPU device class.
func newGPUNodeInfo(t *testing.T, name, gpuCount string, addPods, rmPods int) (*NodeInfo, *resource_info.ResourceVectorMap) {
	node := common_info.BuildNode(name, common_info.BuildResourceListWithGPUAndPods("8000m", "16G", gpuCount, "110"))

	ctrl := gomock.NewController(t)
	affinity := pod_affinity.NewMockNodePodAffinityInfo(ctrl)
	affinity.EXPECT().AddPod(gomock.Any()).Times(addPods)
	affinity.EXPECT().RemovePod(gomock.Any()).Times(rmPods)

	vectorMap := resource_info.NewResourceVectorMap()
	for resourceName := range node.Status.Allocatable {
		vectorMap.AddResource(resourceName)
	}
	// DRA GPU counts are tracked under the device-class resource name.
	vectorMap.AddResource(v1.ResourceName(gpuDeviceClass))

	return NewNodeInfo(node, affinity, vectorMap), vectorMap
}

// TestAddTask_SharedDRAClaimCountedOnce is the regression test for the
// shared-ResourceClaim double count. Two pods share one physical GPU through a
// single claim (reservedFor has both). Naive per-task accounting adds the GPU
// once per pod, driving the node's used GPU count to 2 on a 1-GPU node and
// IdleVector negative, which makes the node unschedulable for every task. The
// fix must keep the used count at exactly 1.
//
// This exercises the real accounting path (AddTask -> addTaskResources ->
// UsedVector), not the dedup helper in isolation, so it fails if the dedup is
// not wired into AddTask.
func TestAddTask_SharedDRAClaimCountedOnce(t *testing.T) {
	ni, vectorMap := newGPUNodeInfo(t, "atlas", "1", 2, 0)

	claim := sharedGPUClaim("voice-atlas-shared", "voice-pipeline", gpuDeviceClass, "atlas", "gpu-0")
	pod1 := draConsumerPod("voice-tts", "voice-pipeline", "atlas", "voice-atlas-shared")
	pod2 := draConsumerPod("voice-worker", "voice-pipeline", "atlas", "voice-atlas-shared")

	task1 := pod_info.NewTaskInfo(pod1, vectorMap, pod_info.TaskInfoOptions{
		DraPodClaims: []*resourceapi.ResourceClaim{claim},
	})
	task2 := pod_info.NewTaskInfo(pod2, vectorMap, pod_info.TaskInfoOptions{
		DraPodClaims: []*resourceapi.ResourceClaim{claim},
	})

	assert.NoError(t, ni.AddTask(task1))
	assert.Equal(t, 1.0, ni.UsedVector.Get(resource_info.GPUIndex),
		"first consumer of the shared device must be counted")

	assert.NoError(t, ni.AddTask(task2))
	assert.Equal(t, 1.0, ni.UsedVector.Get(resource_info.GPUIndex),
		"second consumer of the same shared device must not be double-counted")

	idleGPUs, _ := ni.GetSumOfIdleGPUs()
	assert.Equal(t, 0.0, idleGPUs, "idle GPUs must be 0, never negative, on a fully-shared 1-GPU node")
}

func TestSharedDRAGPUConsumerFitsWithDRABackedExtendedResource(t *testing.T) {
	ni, vectorMap := newGPUNodeInfo(t, "node", "1", 1, 0)
	ni.AllocatableVector.Set(resource_info.PodsIndex, 10)
	ni.IdleVector.Set(resource_info.PodsIndex, 10)
	const nicResource v1.ResourceName = "example.com/nic"
	vectorMap.AddResource(nicResource)
	ni.DeviceClassByResource = extendedresourcecache.NewExtendedResourceCache(klog.Background())
	ni.DeviceClassByResource.OnAdd(&resourceapi.DeviceClass{
		ObjectMeta: metav1.ObjectMeta{Name: "nic"},
		Spec:       resourceapi.DeviceClassSpec{ExtendedResourceName: ptr.To(string(nicResource))},
	}, false)
	claim := sharedGPUClaim("shared", "test", gpuDeviceClass, "node", "gpu-0")
	options := pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claim}}
	consumer := pod_info.NewTaskInfo(draConsumerPod("running", "test", "node", "shared"), vectorMap, options)
	assert.NoError(t, ni.AddTask(consumer))
	assert.Zero(t, ni.IdleVector.Get(resource_info.GPUIndex))

	pod := draConsumerPod("pending", "test", "", "shared")
	pod.Status.Phase = v1.PodPending
	pod.Spec.Containers[0].Resources.Requests[nicResource] = resource.MustParse("1")
	task := pod_info.NewTaskInfo(pod, vectorMap, options)
	assert.Equal(t, 1.0, task.ResReqVector.Get(resource_info.GPUIndex))
	assert.True(t, ni.IsTaskAllocatable(task))
	assert.True(t, ni.IsTaskAllocatableOnReleasingOrIdle(task))
	assert.Nil(t, ni.FittingError(task, false))
}

func TestExclusiveDRAPipelineKeepsReleasingGPUReserved(t *testing.T) {
	const node, namespace, device = "node0", "test", "gpu-0"
	ni, vectorMap := newGPUNodeInfo(t, node, "1", 3, 1)
	holderClaim := sharedGPUClaim("holder-claim", namespace, gpuDeviceClass, node, device)
	successorClaim := sharedGPUClaim("successor-claim", namespace, gpuDeviceClass, node, device)

	holder := pod_info.NewTaskInfo(draConsumerPod("holder", namespace, node, holderClaim.Name),
		vectorMap, pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{holderClaim}})
	holder.Status = pod_status.Releasing
	require.NoError(t, ni.AddTask(holder))
	releasing, _ := ni.GetSumOfReleasingGPUs()
	require.Equal(t, 1.0, releasing)

	unallocatedClaim := successorClaim.DeepCopy()
	unallocatedClaim.Status.Allocation = nil
	successorPod := draConsumerPod("successor", namespace, node, successorClaim.Name)
	successor := pod_info.NewTaskInfo(successorPod, vectorMap,
		pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{unallocatedClaim}})
	successor.Status = pod_status.Pipelined
	require.NoError(t, ni.AddTask(successor))
	releasing, _ = ni.GetSumOfReleasingGPUs()
	require.Zero(t, releasing, "the pipeline must reserve the only releasing GPU")

	// Pipeline indexes the pod before the DRA allocation handler fills in its claim.
	// A later node update indexes the reservation with its allocated device ID.
	allocatedSuccessor := pod_info.NewTaskInfo(successorPod, vectorMap,
		pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{successorClaim}})
	successor.ResourceClaimInfo = allocatedSuccessor.ResourceClaimInfo
	require.NoError(t, ni.UpdateTask(successor))
	releasing, _ = ni.GetSumOfReleasingGPUs()
	assert.Zero(t, releasing, "re-indexing the successor must preserve its exclusive GPU reservation")
}

func TestSharedDRAClaimReleasingBeforeRunningKeepsGPUUsed(t *testing.T) {
	const node, namespace, device = "node0", "test", "gpu-0"
	ni, vectorMap := newGPUNodeInfo(t, node, "1", 2, 0)
	claim := sharedGPUClaim("shared-claim", namespace, gpuDeviceClass, node, device)

	releasing := pod_info.NewTaskInfo(draConsumerPod("releasing", namespace, node, claim.Name),
		vectorMap, pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claim}})
	releasing.Status = pod_status.Releasing
	running := pod_info.NewTaskInfo(draConsumerPod("running", namespace, node, claim.Name),
		vectorMap, pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claim}})

	// The Releasing consumer is indexed first, then the Running one on the same claim.
	require.NoError(t, ni.AddTask(releasing))
	require.NoError(t, ni.AddTask(running))

	releasingGPUs, _ := ni.GetSumOfReleasingGPUs()
	assert.Zero(t, releasingGPUs,
		"the shared GPU stays in use by the running consumer and must not be reported as releasing")
	assert.Equal(t, 1.0, ni.UsedVector.Get(resource_info.GPUIndex))
}

// TestSharedDRAClaimPipelinedConsumerTakesReleasingGPU covers a pipelined pod
// that joins a shared claim whose only other consumer is releasing. The
// pipelined pod takes the releasing device without touching idle, and removing
// the consumers in turn restores the node exactly.
func TestSharedDRAClaimPipelinedConsumerTakesReleasingGPU(t *testing.T) {
	const node, namespace, device = "node0", "test", "gpu-0"
	ni, vectorMap := newGPUNodeInfo(t, node, "2", 2, 2)
	claim := sharedGPUClaim("shared-claim", namespace, gpuDeviceClass, node, device)

	pipelined := pod_info.NewTaskInfo(draConsumerPod("pipelined", namespace, node, claim.Name),
		vectorMap, pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claim}})
	pipelined.Status = pod_status.Pipelined
	releasing := pod_info.NewTaskInfo(draConsumerPod("releasing", namespace, node, claim.Name),
		vectorMap, pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claim}})
	releasing.Status = pod_status.Releasing

	assertGPUs := func(used, idle, releasing float64, msg string) {
		t.Helper()
		assert.Equal(t, []float64{used, idle, releasing}, []float64{
			ni.UsedVector.Get(resource_info.GPUIndex),
			ni.IdleVector.Get(resource_info.GPUIndex),
			ni.ReleasingVector.Get(resource_info.GPUIndex),
		}, msg)
	}

	require.NoError(t, ni.AddTask(releasing))
	assertGPUs(1, 1, 1, "a releasing-only device is releasing")
	require.NoError(t, ni.AddTask(pipelined))
	assertGPUs(1, 1, 0, "the pipelined consumer takes the releasing device without touching idle")

	require.NoError(t, ni.RemoveTask(releasing))
	assertGPUs(1, 2, -1, "a pipelined-only device takes releasing capacity, not idle")
	require.NoError(t, ni.RemoveTask(pipelined))
	assertGPUs(0, 2, 0, "removing every consumer restores the node")
	assert.Empty(t, ni.DRASharedDeviceRefCount)
}

// TestAddRemoveTask_SharedDRAClaimSymmetry verifies the used count follows the
// number of distinct physical devices as consumers are added and removed: it
// stays at 1 while any consumer of the shared device remains, and returns to 0
// only when the last one leaves.
func TestAddRemoveTask_SharedDRAClaimSymmetry(t *testing.T) {
	ni, vectorMap := newGPUNodeInfo(t, "atlas", "1", 2, 2)

	claim := sharedGPUClaim("voice-atlas-shared", "voice-pipeline", gpuDeviceClass, "atlas", "gpu-0")
	pod1 := draConsumerPod("voice-tts", "voice-pipeline", "atlas", "voice-atlas-shared")
	pod2 := draConsumerPod("voice-worker", "voice-pipeline", "atlas", "voice-atlas-shared")
	task1 := pod_info.NewTaskInfo(pod1, vectorMap, pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claim}})
	task2 := pod_info.NewTaskInfo(pod2, vectorMap, pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claim}})

	assert.NoError(t, ni.AddTask(task1))
	assert.NoError(t, ni.AddTask(task2))
	assert.Equal(t, 1.0, ni.UsedVector.Get(resource_info.GPUIndex))

	assert.NoError(t, ni.RemoveTask(task2))
	assert.Equal(t, 1.0, ni.UsedVector.Get(resource_info.GPUIndex),
		"removing one of two consumers must keep the shared device counted")

	assert.NoError(t, ni.RemoveTask(task1))
	assert.Equal(t, 0.0, ni.UsedVector.Get(resource_info.GPUIndex),
		"removing the last consumer must release the shared device")
}

// draReservationPod builds a resource-reservation pod that references the given
// claim. addTaskResources zeroes such a pod's GPU index, so it must not affect
// the shared-device GPU accounting at all.
func draReservationPod(name, namespace, nodeName, claimName string) *v1.Pod {
	pod := common_info.BuildPod(namespace, name, nodeName, v1.PodRunning,
		common_info.BuildResourceList("1000m", "1G"), []metav1.OwnerReference{},
		map[string]string{
			commonconstants.AppLabelName: "kai-resource-reservation",
		}, map[string]string{
			pod_info.ReceivedResourceTypeAnnotationName: string(pod_info.ReceivedTypeRegular),
			commonconstants.PodGroupAnnotationForPod:    common_info.FakePogGroupId,
		})
	pod.Spec.ResourceClaims = []v1.PodResourceClaim{
		{Name: claimName, ResourceClaimName: ptr.To(claimName)},
	}
	return pod
}

// TestAddTask_DistinctDRADevicesEachCounted guards against over-dedup: two pods
// on two different physical GPUs (own claim each) must both be counted.
func TestAddTask_DistinctDRADevicesEachCounted(t *testing.T) {
	ni, vectorMap := newGPUNodeInfo(t, "nyx", "2", 2, 0)

	claimA := sharedGPUClaim("coder-claim", "vllm", gpuDeviceClass, "nyx", "gpu-4")
	claimB := sharedGPUClaim("gemma-claim", "vllm", gpuDeviceClass, "nyx", "gpu-6")
	podA := draConsumerPod("coder", "vllm", "nyx", "coder-claim")
	podB := draConsumerPod("gemma", "vllm", "nyx", "gemma-claim")
	taskA := pod_info.NewTaskInfo(podA, vectorMap, pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claimA}})
	taskB := pod_info.NewTaskInfo(podB, vectorMap, pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claimB}})

	assert.NoError(t, ni.AddTask(taskA))
	assert.NoError(t, ni.AddTask(taskB))
	assert.Equal(t, 2.0, ni.UsedVector.Get(resource_info.GPUIndex),
		"two distinct physical devices must both be counted")
}

// TestAddRemoveTask_ReservationPodDoesNotCorruptSharedDRAAccounting guards the
// dedup against resource-reservation tasks. addTaskResources zeroes a
// reservation pod's GPU index, so it contributes 0 GPUs; if the dedup still
// tracked that pod's shared device it would subtract a device from a 0 vector
// (driving UsedVector negative and corrupting node capacity) and inflate the
// reference count, masking the real consumers. A reservation pod referencing
// the same shared claim as a real consumer must leave the GPU used count at 1
// on add and on remove, in any order.
func TestAddRemoveTask_ReservationPodDoesNotCorruptSharedDRAAccounting(t *testing.T) {
	ni, vectorMap := newGPUNodeInfo(t, "atlas", "1", 2, 2)

	claim := sharedGPUClaim("voice-atlas-shared", "voice-pipeline", gpuDeviceClass, "atlas", "gpu-0")
	consumer := draConsumerPod("voice-tts", "voice-pipeline", "atlas", "voice-atlas-shared")
	reservation := draReservationPod("kai-resource-reservation-abc", "voice-pipeline", "atlas", "voice-atlas-shared")
	consumerTask := pod_info.NewTaskInfo(consumer, vectorMap, pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claim}})
	reservationTask := pod_info.NewTaskInfo(reservation, vectorMap, pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claim}})

	assert.NoError(t, ni.AddTask(consumerTask))
	assert.Equal(t, 1.0, ni.UsedVector.Get(resource_info.GPUIndex),
		"real consumer of the shared device must be counted once")

	assert.NoError(t, ni.AddTask(reservationTask))
	assert.Equal(t, 1.0, ni.UsedVector.Get(resource_info.GPUIndex),
		"reservation pod contributes no GPU and must not change the used count")

	idleGPUs, _ := ni.GetSumOfIdleGPUs()
	assert.Equal(t, 0.0, idleGPUs, "idle GPUs must stay 0, never negative")

	assert.NoError(t, ni.RemoveTask(reservationTask))
	assert.Equal(t, 1.0, ni.UsedVector.Get(resource_info.GPUIndex),
		"removing the reservation pod must leave the real consumer's device counted")

	assert.NoError(t, ni.RemoveTask(consumerTask))
	assert.Equal(t, 0.0, ni.UsedVector.Get(resource_info.GPUIndex),
		"removing the last real consumer must release the shared device")
}

// adminGPUClaim builds an allocated admin access GPU claim, the shape GPU
// monitoring DaemonSets (DCGM exporter, DRA validator) keep on every node.
func adminGPUClaim(name, namespace string, mode resourceapi.DeviceAllocationMode, pool, device string) *resourceapi.ResourceClaim {
	claim := sharedGPUClaim(name, namespace, gpuDeviceClass, pool, device)
	request := claim.Spec.Devices.Requests[0].Exactly
	request.AllocationMode = mode
	if mode == resourceapi.DeviceAllocationModeAll {
		request.Count = 0
	}
	request.AdminAccess = ptr.To(true)
	claim.Status.Allocation.Devices.Results[0].AdminAccess = ptr.To(true)
	return claim
}

// TestAddTask_DRAAdminAccessClaimsDoNotConsumeGPUs covers a 1-GPU node that
// carries the admin access claims of a DRA validator and two DCGM exporters.
// Admin access does not consume the device, so the GPU must stay idle and a
// pod requesting it must fit.
func TestAddTask_DRAAdminAccessClaimsDoNotConsumeGPUs(t *testing.T) {
	ni, vectorMap := newGPUNodeInfo(t, "gpu-node-1", "1", 4, 0)

	adminClaims := []*resourceapi.ResourceClaim{
		adminGPUClaim("validator", "gpu-operator", resourceapi.DeviceAllocationModeExactCount, "gpu-node-1", "gpu-0"),
		adminGPUClaim("dcgm-exporter", "gpu-operator", resourceapi.DeviceAllocationModeAll, "gpu-node-1", "gpu-0"),
		adminGPUClaim("dcgm-exporter-2", "monitoring", resourceapi.DeviceAllocationModeAll, "gpu-node-1", "gpu-0"),
	}
	for _, claim := range adminClaims {
		pod := draConsumerPod(claim.Name, claim.Namespace, "gpu-node-1", claim.Name)
		task := pod_info.NewTaskInfo(pod, vectorMap, pod_info.TaskInfoOptions{
			DraPodClaims: []*resourceapi.ResourceClaim{claim},
		})
		assert.Equal(t, 0.0, task.ResReqVector.Get(resource_info.GPUIndex),
			"admin access claim %s must not request a GPU", claim.Name)
		assert.NoError(t, ni.AddTask(task))
	}
	assert.Equal(t, 0.0, ni.UsedVector.Get(resource_info.GPUIndex))
	idleGPUs, _ := ni.GetSumOfIdleGPUs()
	assert.Equal(t, 1.0, idleGPUs)

	pendingClaim := sharedGPUClaim("train-gpu", "ml-team", gpuDeviceClass, "", "")
	pendingClaim.Status.Allocation = nil
	pendingPod := draConsumerPod("train", "ml-team", "", "train-gpu")
	pendingPod.Status.Phase = v1.PodPending
	pendingTask := pod_info.NewTaskInfo(pendingPod, vectorMap, pod_info.TaskInfoOptions{
		DraPodClaims: []*resourceapi.ResourceClaim{pendingClaim},
	})
	assert.Equal(t, 1.0, pendingTask.ResReqVector.Get(resource_info.GPUIndex))
	assert.True(t, ni.IsTaskAllocatable(pendingTask), "a 1-GPU pod must fit next to admin access claims")

	consumer := draConsumerPod("train-running", "ml-team", "gpu-node-1", "train-running-gpu")
	consumerTask := pod_info.NewTaskInfo(consumer, vectorMap, pod_info.TaskInfoOptions{
		DraPodClaims: []*resourceapi.ResourceClaim{
			sharedGPUClaim("train-running-gpu", "ml-team", gpuDeviceClass, "gpu-node-1", "gpu-0"),
		},
	})
	assert.NoError(t, ni.AddTask(consumerTask))
	assert.Equal(t, 1.0, ni.UsedVector.Get(resource_info.GPUIndex),
		"a regular consumer of a device held by admin access claims must still be counted")
}

// TestAddTask_DRAAdminAccessResultNotTreatedAsSharedDevice guards the shared
// device dedup: a device a pod holds only through admin access must not make
// a regular consumer of that device look already counted.
func TestAddTask_DRAAdminAccessResultNotTreatedAsSharedDevice(t *testing.T) {
	ni, vectorMap := newGPUNodeInfo(t, "gpu-node-1", "2", 2, 0)

	monitorPod := draConsumerPod("monitor", "ml-team", "gpu-node-1", "monitor-admin")
	monitorPod.Spec.ResourceClaims = append(monitorPod.Spec.ResourceClaims,
		v1.PodResourceClaim{Name: "monitor-gpu", ResourceClaimName: ptr.To("monitor-gpu")})
	monitorTask := pod_info.NewTaskInfo(monitorPod, vectorMap, pod_info.TaskInfoOptions{
		DraPodClaims: []*resourceapi.ResourceClaim{
			adminGPUClaim("monitor-admin", "ml-team", resourceapi.DeviceAllocationModeExactCount, "gpu-node-1", "gpu-0"),
			sharedGPUClaim("monitor-gpu", "ml-team", gpuDeviceClass, "gpu-node-1", "gpu-1"),
		},
	})
	trainPod := draConsumerPod("train", "ml-team", "gpu-node-1", "train-gpu")
	trainTask := pod_info.NewTaskInfo(trainPod, vectorMap, pod_info.TaskInfoOptions{
		DraPodClaims: []*resourceapi.ResourceClaim{
			sharedGPUClaim("train-gpu", "ml-team", gpuDeviceClass, "gpu-node-1", "gpu-0"),
		},
	})

	assert.NoError(t, ni.AddTask(monitorTask))
	assert.Equal(t, 1.0, ni.UsedVector.Get(resource_info.GPUIndex))
	assert.NoError(t, ni.AddTask(trainTask))
	assert.Equal(t, 2.0, ni.UsedVector.Get(resource_info.GPUIndex),
		"gpu-0 is used by train only and must be counted")
}

// gpuShareClaim builds a ResourceClaim for 8Gi of one GPU's memory. A non-empty
// device allocates it a share of that device.
func gpuShareClaim(name, namespace, device string) *resourceapi.ResourceClaim {
	claim := sharedGPUClaim(name, namespace, gpuDeviceClass, "node0", device)
	claim.Spec.Devices.Requests[0].Exactly.Capacity = &resourceapi.CapacityRequirements{
		Requests: map[resourceapi.QualifiedName]resource.Quantity{"memory": resource.MustParse("8Gi")},
	}
	if device == "" {
		claim.Status.Allocation = nil
		return claim
	}
	claim.Status.Allocation.Devices.Results[0].ShareID = ptr.To(types.UID(name))
	return claim
}

// unallocatedGPUClaim builds a ResourceClaim for a whole GPU, not yet allocated.
func unallocatedGPUClaim(name, namespace string) *resourceapi.ResourceClaim {
	claim := sharedGPUClaim(name, namespace, gpuDeviceClass, "node0", "")
	claim.Status.Allocation = nil
	return claim
}

func TestAddTask_DRAGPUSharesOfOneDeviceCountedOnce(t *testing.T) {
	ni, vectorMap := newGPUNodeInfo(t, "node0", "1", 2, 0)

	claimA := gpuShareClaim("share-a", "test", "gpu-0")
	claimB := gpuShareClaim("share-b", "test", "gpu-0")
	taskA := pod_info.NewTaskInfo(draConsumerPod("a", "test", "node0", claimA.Name), vectorMap,
		pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claimA}})
	taskB := pod_info.NewTaskInfo(draConsumerPod("b", "test", "node0", claimB.Name), vectorMap,
		pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claimB}})

	require.NoError(t, ni.AddTask(taskA))
	require.NoError(t, ni.AddTask(taskB))
	assert.Equal(t, 1.0, ni.UsedVector.Get(resource_info.GPUIndex),
		"two shares of one device must count as one used GPU")
	idleGPUs, _ := ni.GetSumOfIdleGPUs()
	assert.Equal(t, 0.0, idleGPUs)
}

func TestIsTaskAllocatable_PendingDRAGPUShare(t *testing.T) {
	tests := []struct {
		name    string
		reason  string
		gpus    string
		holders []*resourceapi.ResourceClaim
		pending *resourceapi.ResourceClaim
		want    bool
	}{
		{
			name:    "share fits on a shared device",
			reason:  "Only the DRA allocator can tell whether the device has capacity left for the share.",
			gpus:    "1",
			holders: []*resourceapi.ResourceClaim{gpuShareClaim("holder", "test", "gpu-0")},
			pending: gpuShareClaim("pending", "test", ""),
			want:    true,
		},
		{
			name:   "share fits beside a share whose allocation is not recorded yet",
			reason: "A share placed earlier in the same cycle is booked as a whole GPU until its allocation is recorded.",
			gpus:   "1",
			holders: []*resourceapi.ResourceClaim{
				gpuShareClaim("holder", "test", "gpu-0"),
				gpuShareClaim("placed", "test", ""),
			},
			pending: gpuShareClaim("pending", "test", ""),
			want:    true,
		},
		{
			name:    "share defers to the allocator on an exclusive device",
			reason:  "The DRA allocator, not the GPU count, rejects a share of a device a whole-GPU claim holds.",
			gpus:    "1",
			holders: []*resourceapi.ResourceClaim{sharedGPUClaim("holder", "test", gpuDeviceClass, "node0", "gpu-0")},
			pending: gpuShareClaim("pending", "test", ""),
			want:    true,
		},
		{
			name:    "share does not fit on a node without GPUs",
			reason:  "A share needs a GPU on the node, even if not an idle one.",
			gpus:    "0",
			pending: gpuShareClaim("pending", "test", ""),
			want:    false,
		},
		{
			name:    "whole GPU does not fit on a shared device",
			reason:  "A request for a whole GPU still needs an idle one.",
			gpus:    "1",
			holders: []*resourceapi.ResourceClaim{gpuShareClaim("holder", "test", "gpu-0")},
			pending: unallocatedGPUClaim("pending", "test"),
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ni, vectorMap := newGPUNodeInfo(t, "node0", tt.gpus, len(tt.holders), 0)
			for _, claim := range tt.holders {
				holder := pod_info.NewTaskInfo(draConsumerPod(claim.Name, "test", "node0", claim.Name), vectorMap,
					pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claim}})
				require.NoError(t, ni.AddTask(holder))
			}

			pod := draConsumerPod("pending", "test", "", tt.pending.Name)
			pod.Status.Phase = v1.PodPending
			task := pod_info.NewTaskInfo(pod, vectorMap,
				pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{tt.pending}})

			assert.Equal(t, tt.want, ni.IsTaskAllocatable(task), tt.reason)
		})
	}
}
