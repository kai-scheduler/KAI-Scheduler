// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package nodeassignment

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func TestReportMetrics(t *testing.T) {
	ownedFull := gpuNode("owned-full", "team-a", 8,
		runningPod("native", "job-a", pod_status.Running),
		runningPod("borrower", "job-b-preemptible", pod_status.Running),
		runningPod("leftover", "job-b-non-preemptible", pod_status.Running),
		runningPod("finished", "job-b-preemptible", pod_status.Succeeded),
	)
	ownedEmpty := gpuNode("owned-empty", "team-a", 4)
	invalid := gpuNode("invalid", "missing", 8, runningPod("on-invalid", "job-b-preemptible", pod_status.Running))
	unassignedNode := gpuNode("unassigned", "", 8, runningPod("elsewhere", "job-b-non-preemptible", pod_status.Running))

	ssn := newSession([]*node_info.NodeInfo{ownedFull, ownedEmpty, invalid, unassignedNode},
		&podgroup_info.PodGroupInfo{UID: "job-a", Queue: "team-a", Preemptibility: v2alpha2.NonPreemptible},
		&podgroup_info.PodGroupInfo{UID: "job-b-preemptible", Queue: "team-b", Preemptibility: v2alpha2.Preemptible},
		&podgroup_info.PodGroupInfo{UID: "job-b-non-preemptible", Queue: "team-b", Preemptibility: v2alpha2.NonPreemptible},
	)
	New(nil).OnSessionOpen(ssn)

	require.Equal(t, map[string]float64{"team-a": 2}, gaugeValues(t, "queue_assigned_nodes", nil))
	require.Equal(t, map[string]float64{"team-a": 12}, gaugeValues(t, "queue_assigned_gpus", nil))
	require.Equal(t, map[string]float64{"team-a": 1},
		gaugeValues(t, "queue_squatter_pods", map[string]string{"preemptible": "true"}))
	require.Equal(t, map[string]float64{"team-a": 1},
		gaugeValues(t, "queue_squatter_pods", map[string]string{"preemptible": "false"}))

	New(nil).OnSessionOpen(newSession([]*node_info.NodeInfo{unassignedNode}))
	require.Empty(t, gaugeValues(t, "queue_assigned_nodes", nil), "series of a queue that no longer owns nodes are reset")
}

func gpuNode(name, owner string, gpus float64, pods ...*pod_info.PodInfo) *node_info.NodeInfo {
	labels := map[string]string{}
	if owner != "" {
		labels[DefaultLabelKey] = owner
	}
	node := newNode(name, labels)
	node.AllocatableVector = resource_info.NewResourceVectorWithValues(0, 0, gpus, resource_info.NewResourceVectorMap())
	node.PodInfos = map[common_info.PodID]*pod_info.PodInfo{}
	for _, pod := range pods {
		pod.NodeName = name
		node.PodInfos[pod.UID] = pod
	}
	return node
}

func runningPod(name string, job common_info.PodGroupID, status pod_status.PodStatus) *pod_info.PodInfo {
	return &pod_info.PodInfo{UID: common_info.PodID(name), Name: name, Job: job, Status: status}
}

// gaugeValues returns the metric's values by queue_metadata_name, for series that match the given labels.
func gaugeValues(t *testing.T, name string, match map[string]string) map[string]float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)

	values := map[string]float64{}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := labelMap(metric)
			if matches(labels, match) {
				values[labels["queue_metadata_name"]] = metric.GetGauge().GetValue()
			}
		}
	}
	return values
}

func labelMap(metric *dto.Metric) map[string]string {
	labels := map[string]string{}
	for _, pair := range metric.GetLabel() {
		labels[pair.GetName()] = pair.GetValue()
	}
	return labels
}

func matches(labels, match map[string]string) bool {
	for key, value := range match {
		if labels[key] != value {
			return false
		}
	}
	return true
}
