// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	commonconstants "github.com/kai-scheduler/api/constants"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

type gpuComputeSeries struct{ node, gpuGroup, mode string }

func gpuComputeSeriesInRegistry(t *testing.T) map[gpuComputeSeries]float64 {
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	series := map[gpuComputeSeries]float64{}
	for _, family := range families {
		if family.GetName() != "gpu_compute_allocated_portion" {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := map[string]string{}
			for _, label := range metric.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			series[gpuComputeSeries{labels["node"], labels["gpu_group"], labels["mode"]}] = metric.GetGauge().GetValue()
		}
	}
	return series
}

func TestPublishGpuComputeMetricsEqualsLedger(t *testing.T) {
	sm, ts := schedulingv1alpha2.GPUComputeSharingModeSMSharing, schedulingv1alpha2.GPUComputeSharingModeTimeSlicing
	task := func(name, node, group string, mode schedulingv1alpha2.GPUComputeSharingMode, request, limit string) *jobs_fake.TestJobBasic {
		return &jobs_fake.TestJobBasic{
			Name: name, RequiredGpuMemory: 10, QueueName: "queue0", Priority: constants.PriorityTrainNumber,
			Tasks: []*tasks_fake.TestTaskBasic{{
				State: pod_status.Running, NodeName: node, GPUGroups: []string{group},
				Annotations: tasks_fake.ComputeAnnotations(mode, request, limit),
			}},
		}
	}
	jobs := []*jobs_fake.TestJobBasic{
		task("fixed", "node0", "g0", sm, "3", "3"),
		task("burst", "node0", "g0", sm, "2", "6"),
		task("unbounded", "node0", "g0", sm, "3", ""),
		task("memory-only", "node0", "g0", sm, "", ""),
		task("sm-other-gpu", "node0", "g1", sm, "1", "8"),
		task("a", "node1", "g2", ts, "0.29", ""),
		task("b", "node1", "g2", ts, "0.4", ""),
		task("ts-memory-only", "node1", "g3", ts, "", ""),
	}
	vectorMap := resource_info.NewResourceVectorMap()
	jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(jobs, vectorMap)
	nodesInfoMap := nodes_fake.BuildNodesInfoMap(map[string]nodes_fake.TestNodeBasic{
		"node0": {GPUs: 2, Labels: map[string]string{commonconstants.NvidiaGpuComputeChunks: "8"}},
		"node1": {GPUs: 2},
	}, tasksToNodeMap, nil, vectorMap)
	ssn := &Session{ClusterInfo: &api.ClusterInfo{PodGroupInfos: jobsInfoMap, Nodes: nodesInfoMap}}

	ssn.publishGpuComputeMetrics()

	require.Equal(t, map[gpuComputeSeries]float64{
		{"node0", "g0", "sm-sharing"}:   8,
		{"node0", "g1", "sm-sharing"}:   1,
		{"node1", "g2", "time-slicing"}: 69,
	}, gpuComputeSeriesInRegistry(t), "memory-only GPUs have no series")
	for name, node := range nodesInfoMap {
		for group, allocated := range node.AllocatedSharedGPUsCompute {
			mode, _ := node.GpuGroupComputeSharingMode(group)
			require.Equal(t, float64(allocated), gpuComputeSeriesInRegistry(t)[gpuComputeSeries{name, group, string(mode)}])
		}
	}

	// A removed GPU leaves no series behind.
	for _, pod := range nodesInfoMap["node1"].PodInfos {
		require.NoError(t, nodesInfoMap["node1"].RemoveTask(pod))
	}
	ssn.publishGpuComputeMetrics()
	require.Equal(t, map[gpuComputeSeries]float64{
		{"node0", "g0", "sm-sharing"}: 8,
		{"node0", "g1", "sm-sharing"}: 1,
	}, gpuComputeSeriesInRegistry(t))
}
