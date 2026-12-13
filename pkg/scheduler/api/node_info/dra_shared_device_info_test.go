// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package node_info

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

// TestUpdateTask_SharedDRAClaimReleasesWithItsLastConsumer verifies that a
// device shared through one claim is counted as releasing only when every pod
// that references it is Releasing: it stays in use while one of them runs, and
// leaves the releasing vector again when an eviction is rolled back.
func TestUpdateTask_SharedDRAClaimReleasesWithItsLastConsumer(t *testing.T) {
	ni, vectorMap := newGPUNodeInfo(t, "atlas", "1", 5, 3)

	claim := sharedGPUClaim("voice-atlas-shared", "voice-pipeline", gpuDeviceClass, "atlas", "gpu-0")
	options := pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{claim}}
	task1 := pod_info.NewTaskInfo(draConsumerPod("voice-tts", "voice-pipeline", "atlas", "voice-atlas-shared"), vectorMap, options)
	task2 := pod_info.NewTaskInfo(draConsumerPod("voice-worker", "voice-pipeline", "atlas", "voice-atlas-shared"), vectorMap, options)
	assert.NoError(t, ni.AddTask(task1))
	assert.NoError(t, ni.AddTask(task2))

	setStatus := func(task *pod_info.PodInfo, status pod_status.PodStatus) {
		task.Status = status
		assert.NoError(t, ni.UpdateTask(task))
	}

	setStatus(task1, pod_status.Releasing)
	assert.Equal(t, 0.0, ni.ReleasingVector.Get(resource_info.GPUIndex),
		"the running consumer still holds the shared device")

	setStatus(task2, pod_status.Releasing)
	assert.Equal(t, 1.0, ni.ReleasingVector.Get(resource_info.GPUIndex),
		"the shared device is releasing once both consumers are")

	setStatus(task2, pod_status.Running)
	assert.Equal(t, 0.0, ni.ReleasingVector.Get(resource_info.GPUIndex),
		"rolling back one eviction must take the shared device out of the releasing vector")
	assert.Equal(t, 1.0, ni.UsedVector.Get(resource_info.GPUIndex))
	assert.Equal(t, 0.0, ni.IdleVector.Get(resource_info.GPUIndex))
}

// TestAddRemoveTask_SharedDRAClaimWithOneReleasingConsumer verifies that the
// releasing GPU count does not depend on the order in which the consumers of a
// shared claim are added, and that it follows them as they are removed.
func TestAddRemoveTask_SharedDRAClaimWithOneReleasingConsumer(t *testing.T) {
	releasingFirst := []pod_status.PodStatus{pod_status.Releasing, pod_status.Running}
	runningFirst := []pod_status.PodStatus{pod_status.Running, pod_status.Releasing}
	tests := []struct {
		name     string
		nodeGPUs float64
		// devices is the number of GPUs the shared claim holds.
		devices int
		// allMode makes it an allocationMode: All claim, which counts as one GPU.
		allMode bool
		// ownGPU gives the running consumer a second claim on a GPU of its own.
		ownGPU   bool
		statuses []pod_status.PodStatus
		// The releasing GPU count with both consumers, and with only the releasing one.
		wantWithRunning, wantAlone float64
	}{
		{name: "releasing consumer added first", nodeGPUs: 1, devices: 1, statuses: releasingFirst, wantAlone: 1},
		{name: "releasing consumer added last", nodeGPUs: 1, devices: 1, statuses: runningFirst, wantAlone: 1},
		{name: "claim on two GPUs, releasing consumer added first", nodeGPUs: 2, devices: 2, statuses: releasingFirst, wantAlone: 2},
		{name: "claim on two GPUs, releasing consumer added last", nodeGPUs: 2, devices: 2, statuses: runningFirst, wantAlone: 2},
		// The node tracks no GPUs in its vectors, so the shared device must not appear in them either.
		{name: "node without allocatable GPUs", nodeGPUs: 0, devices: 1, statuses: releasingFirst},
		// A claim counted as one GPU for two devices is not tracked per device: its GPU stays
		// where the first consumer put it.
		{name: "claim counted as fewer GPUs than its devices", nodeGPUs: 2, devices: 2, allMode: true,
			statuses: releasingFirst, wantWithRunning: 1, wantAlone: 1},
		{name: "claim counted as fewer GPUs than its devices, consumer with a GPU of its own", nodeGPUs: 3, devices: 2,
			allMode: true, ownGPU: true, statuses: releasingFirst, wantWithRunning: 1, wantAlone: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ni, vectorMap := newGPUNodeInfo(t, "atlas", fmt.Sprint(tt.nodeGPUs), 2, 2)
			claim := sharedGPUClaim("voice-atlas-shared", "voice-pipeline", gpuDeviceClass, "atlas", "gpu-0")
			request := claim.Spec.Devices.Requests[0].Exactly
			request.Count = int64(tt.devices)
			if tt.allMode {
				request.AllocationMode, request.Count = resourceapi.DeviceAllocationModeAll, 0
			}
			for i := 1; i < tt.devices; i++ {
				result := claim.Status.Allocation.Devices.Results[0]
				result.Device = fmt.Sprintf("gpu-%d", i)
				claim.Status.Allocation.Devices.Results = append(claim.Status.Allocation.Devices.Results, result)
			}
			ownClaim := sharedGPUClaim("own", "voice-pipeline", gpuDeviceClass, "atlas", "gpu-own")

			var running, releasing *pod_info.PodInfo
			for i, status := range tt.statuses {
				pod := draConsumerPod(fmt.Sprintf("consumer-%d", i), "voice-pipeline", "atlas", "voice-atlas-shared")
				claims := []*resourceapi.ResourceClaim{claim}
				if tt.ownGPU && status == pod_status.Running {
					pod.Spec.ResourceClaims = append(pod.Spec.ResourceClaims,
						v1.PodResourceClaim{Name: "own", ResourceClaimName: ptr.To("own")})
					claims = append(claims, ownClaim)
				}
				task := pod_info.NewTaskInfo(pod, vectorMap, pod_info.TaskInfoOptions{DraPodClaims: claims})
				task.Status = status
				assert.NoError(t, ni.AddTask(task))
				if status == pod_status.Releasing {
					releasing = task
				} else {
					running = task
				}
			}
			assert.Equal(t, tt.wantWithRunning, ni.ReleasingVector.Get(resource_info.GPUIndex),
				"releasing GPUs while a running consumer holds the claim")

			assert.NoError(t, ni.RemoveTask(running))
			assert.Equal(t, tt.wantAlone, ni.ReleasingVector.Get(resource_info.GPUIndex),
				"releasing GPUs with only the releasing consumer left")

			assert.NoError(t, ni.RemoveTask(releasing))
			assert.Equal(t, 0.0, ni.ReleasingVector.Get(resource_info.GPUIndex))
			assert.Equal(t, 0.0, ni.UsedVector.Get(resource_info.GPUIndex))
			assert.Equal(t, tt.nodeGPUs, ni.IdleVector.Get(resource_info.GPUIndex))
		})
	}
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
