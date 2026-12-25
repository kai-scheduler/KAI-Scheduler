// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"net/http"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/cluster_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	commonconstants "github.com/kai-scheduler/api/constants"
)

const (
	ledgerNodePool = "pool-a"
	ledgerUUID     = "GPU-1111-aaaa"
	ledgerMemory   = "20480"
	ledgerCapacity = 21474836480
	ledgerHalf     = 10737418240
)

var ledgerNodeLabels = map[string]string{"node": "node-a", "nodepool": ledgerNodePool}

func newLedgerNode(t *testing.T, name string, gpus int64, memoryMiB string) *node_info.NodeInfo {
	t.Helper()
	allocatable := v1.ResourceList{
		v1.ResourceCPU:                resource.MustParse("8"),
		v1.ResourceMemory:             resource.MustParse("16Gi"),
		resource_info.GPUResourceName: *resource.NewQuantity(gpus, resource.DecimalSI),
		v1.ResourcePods:               resource.MustParse("10"),
	}
	capacity := allocatable.DeepCopy()
	node := nodes_fake.BuildNode(name, &capacity, &allocatable)
	node.Labels = map[string]string{}
	if memoryMiB != "" {
		node.Labels[node_info.GpuMemoryLabel] = memoryMiB
	}
	vectorMap := resource_info.NewResourceVectorMap()
	vectorMap.AddResourceList(allocatable)
	affinity := cluster_info.NewK8sNodePodAffinityInfo(node, cache.NewK8sClusterPodAffinityInfo())
	return node_info.NewNodeInfo(node, affinity, vectorMap)
}

func newLedgerPod(nodeName, name string, labels, annotations map[string]string, requests v1.ResourceList) *v1.Pod {
	return &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   "ns",
			UID:         types.UID(name),
			Labels:      labels,
			Annotations: annotations,
		},
		Spec: v1.PodSpec{
			NodeName: nodeName,
			Containers: []v1.Container{{
				Name:      "main",
				Resources: v1.ResourceRequirements{Requests: requests},
			}},
		},
		Status: v1.PodStatus{Phase: v1.PodRunning},
	}
}

func fractionalLedgerPod(nodeName, name, group string) *v1.Pod {
	return newLedgerPod(nodeName, name,
		map[string]string{commonconstants.GPUGroup: group},
		map[string]string{
			commonconstants.GpuFraction:                 "0.5",
			pod_info.ReceivedResourceTypeAnnotationName: string(pod_info.ReceivedTypeFraction),
		}, nil)
}

func reservationLedgerPod(nodeName, name, group, uuid string) *v1.Pod {
	annotations := map[string]string{}
	if uuid != "" {
		annotations["run.ai/reserve_for_gpu_index"] = uuid
	}
	return newLedgerPod(nodeName, name,
		map[string]string{
			commonconstants.AppLabelName: conf.GetConfig().ResourceReservationAppLabelValue,
			commonconstants.GPUGroup:     group,
		}, annotations, v1.ResourceList{resource_info.GPUResourceName: resource.MustParse("1")})
}

func wholeLedgerPod(nodeName, name string) *v1.Pod {
	return newLedgerPod(nodeName, name, nil, nil,
		v1.ResourceList{resource_info.GPUResourceName: resource.MustParse("1")})
}

func addLedgerPod(t *testing.T, node *node_info.NodeInfo, pod *v1.Pod) *pod_info.PodInfo {
	t.Helper()
	pi := pod_info.NewTaskInfo(pod, node.VectorMap)
	require.NoError(t, node.AddTask(pi))
	return pi
}

func newLedgerSession(nodes ...*node_info.NodeInfo) *Session {
	nodeMap := make(map[string]*node_info.NodeInfo, len(nodes))
	for _, node := range nodes {
		nodeMap[node.Name] = node
	}
	return &Session{
		ClusterInfo: &api.ClusterInfo{Nodes: nodeMap},
		SchedulerParams: conf.SchedulerParams{
			PartitionParams: &conf.SchedulingNodePoolParams{NodePoolLabelValue: ledgerNodePool},
		},
	}
}

func ledgerGauge(t *testing.T, name string, labels map[string]string) (float64, bool) {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			if !ledgerMetricHasLabels(metric, labels) {
				continue
			}
			return metric.GetGauge().GetValue(), true
		}
	}
	return 0, false
}

func ledgerMetricHasLabels(metric *dto.Metric, labels map[string]string) bool {
	if len(metric.GetLabel()) != len(labels) {
		return false
	}
	for _, label := range metric.GetLabel() {
		if labels[label.GetName()] != label.GetValue() {
			return false
		}
	}
	return true
}

func ledgerSeriesCount(t *testing.T, name string) int {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() == name {
			return len(family.GetMetric())
		}
	}
	return 0
}

func requireLedgerGauge(t *testing.T, name string, labels map[string]string, want float64) {
	t.Helper()
	got, found := ledgerGauge(t, name, labels)
	require.Truef(t, found, "metric %s with labels %v not found", name, labels)
	require.Equal(t, want, got, "metric %s with labels %v", name, labels)
}

func requireNoLedgerGauge(t *testing.T, name string, labels map[string]string) {
	t.Helper()
	_, found := ledgerGauge(t, name, labels)
	require.Falsef(t, found, "metric %s with labels %v should be absent", name, labels)
}

func TestPublishGPULedger(t *testing.T) {
	cases := []struct {
		name            string
		gpus            int64
		memoryMiB       string
		pods            func(nodeName string) []*v1.Pod
		wantAllocatable float64
		wantWhole       float64
		wantFractional  float64
		wantFree        float64
		wantNodeMemory  *float64
		wantGPUSeries   *float64
	}{
		{
			name:      "shared group with UUID",
			gpus:      4,
			memoryMiB: ledgerMemory,
			pods: func(nodeName string) []*v1.Pod {
				return []*v1.Pod{
					fractionalLedgerPod(nodeName, "frac", "group-1"),
					reservationLedgerPod(nodeName, "reservation", "group-1", ledgerUUID),
				}
			},
			wantAllocatable: 4,
			wantWhole:       0,
			wantFractional:  1,
			wantFree:        3,
			wantNodeMemory:  ptrFloat(ledgerCapacity),
			wantGPUSeries:   ptrFloat(ledgerCapacity),
		},
		{
			name:      "shared group without UUID",
			gpus:      4,
			memoryMiB: ledgerMemory,
			pods: func(nodeName string) []*v1.Pod {
				return []*v1.Pod{
					fractionalLedgerPod(nodeName, "frac", "group-1"),
					reservationLedgerPod(nodeName, "reservation", "group-1", ""),
				}
			},
			wantAllocatable: 4,
			wantWhole:       0,
			wantFractional:  1,
			wantFree:        3,
			wantNodeMemory:  ptrFloat(ledgerCapacity),
		},
		{
			name:      "whole GPU allocation",
			gpus:      4,
			memoryMiB: ledgerMemory,
			pods: func(nodeName string) []*v1.Pod {
				return []*v1.Pod{wholeLedgerPod(nodeName, "whole")}
			},
			wantAllocatable: 4,
			wantWhole:       1,
			wantFractional:  0,
			wantFree:        3,
			wantNodeMemory:  ptrFloat(ledgerCapacity),
		},
		{
			name:            "node without GPU memory label",
			gpus:            2,
			memoryMiB:       "",
			pods:            func(string) []*v1.Pod { return nil },
			wantAllocatable: 2,
			wantWhole:       0,
			wantFractional:  0,
			wantFree:        2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node := newLedgerNode(t, "node-a", tc.gpus, tc.memoryMiB)
			for _, pod := range tc.pods(node.Name) {
				addLedgerPod(t, node, pod)
			}

			publishGPULedger(newLedgerSession(node))

			requireLedgerGauge(t, "node_gpus_allocatable", ledgerNodeLabels, tc.wantAllocatable)
			requireLedgerGauge(t, "node_gpus_allocated", withMode(ledgerNodeLabels, "whole"), tc.wantWhole)
			requireLedgerGauge(t, "node_gpus_allocated", withMode(ledgerNodeLabels, "fractional"), tc.wantFractional)
			requireLedgerGauge(t, "node_gpus_free", ledgerNodeLabels, tc.wantFree)

			if tc.wantNodeMemory != nil {
				requireLedgerGauge(t, "node_gpu_memory_capacity_bytes", ledgerNodeLabels, *tc.wantNodeMemory)
			} else {
				requireNoLedgerGauge(t, "node_gpu_memory_capacity_bytes", ledgerNodeLabels)
			}

			if tc.wantGPUSeries != nil {
				labels := withUUID(ledgerNodeLabels, ledgerUUID)
				requireLedgerGauge(t, "gpu_memory_capacity_bytes", labels, *tc.wantGPUSeries)
				requireLedgerGauge(t, "gpu_memory_allocated_bytes", labels, ledgerHalf)
				requireLedgerGauge(t, "gpu_memory_free_bytes", labels, ledgerHalf)
			} else {
				require.Zero(t, ledgerSeriesCount(t, "gpu_memory_capacity_bytes"))
				require.Zero(t, ledgerSeriesCount(t, "gpu_memory_allocated_bytes"))
				require.Zero(t, ledgerSeriesCount(t, "gpu_memory_free_bytes"))
			}
		})
	}

	t.Run("group removed between publishes", func(t *testing.T) {
		node := newLedgerNode(t, "node-a", 4, ledgerMemory)
		fractional := addLedgerPod(t, node, fractionalLedgerPod(node.Name, "frac", "group-1"))
		reservation := addLedgerPod(t, node, reservationLedgerPod(node.Name, "reservation", "group-1", ledgerUUID))
		ssn := newLedgerSession(node)

		publishGPULedger(ssn)
		require.Equal(t, 1, ledgerSeriesCount(t, "gpu_memory_capacity_bytes"))
		requireLedgerGauge(t, "gpu_memory_allocated_bytes", withUUID(ledgerNodeLabels, ledgerUUID), ledgerHalf)

		require.NoError(t, node.RemoveTask(fractional))
		require.NoError(t, node.RemoveTask(reservation))
		publishGPULedger(ssn)

		require.Zero(t, ledgerSeriesCount(t, "gpu_memory_capacity_bytes"))
		requireLedgerGauge(t, "node_gpus_allocated", withMode(ledgerNodeLabels, "fractional"), 0)
		requireLedgerGauge(t, "node_gpus_free", ledgerNodeLabels, 4)
	})
}

func TestOpenSessionPublishesGPULedger(t *testing.T) {
	node := newLedgerNode(t, "node-a", 3, "")
	clusterInfo := api.NewClusterInfo()
	clusterInfo.Nodes[node.Name] = node
	clusterInfo.ResourceVectorMap = node.VectorMap

	cacheMock := cache.NewMockCache(gomock.NewController(t))
	cacheMock.EXPECT().Snapshot().Return(clusterInfo, nil)

	ssn, err := OpenSession(
		cacheMock,
		&conf.SchedulerConfiguration{Tiers: []conf.Tier{}},
		&conf.SchedulerParams{PartitionParams: &conf.SchedulingNodePoolParams{NodePoolLabelValue: ledgerNodePool}},
		"ledger",
		http.NewServeMux(),
	)
	require.NoError(t, err)
	require.NotNil(t, ssn)

	requireLedgerGauge(t, "node_gpus_allocatable", ledgerNodeLabels, 3)
}

func ptrFloat(value float64) *float64 {
	return &value
}

func withMode(labels map[string]string, mode string) map[string]string {
	result := map[string]string{"mode": mode}
	for key, value := range labels {
		result[key] = value
	}
	return result
}

func withUUID(labels map[string]string, uuid string) map[string]string {
	result := map[string]string{"gpu_uuid": uuid}
	for key, value := range labels {
		result[key] = value
	}
	return result
}
