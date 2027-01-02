// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
)

func TestNodeLocalCapacityMatchesTheEmitterRule(t *testing.T) {
	for _, tt := range []struct {
		name         string
		nodeSelector map[string]string
	}{
		{name: "pending task may run on every node"},
		// node-3, the only node the pool leaves out, would otherwise host the pending task.
		{name: "pending task may run only in its pool", nodeSelector: map[string]string{"pool": "a"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			requireNodeLocalCapacityMatchesTheEmitterRule(t, tt.nodeSelector)
		})
	}
}

func requireNodeLocalCapacityMatchesTheEmitterRule(t *testing.T, nodeSelector map[string]string) {
	// A gang spans node-1 and node-2, the recorded victim is on node-2, node-3 gains two victims
	// next to a pod that is no victim, and node-4 is idle, so the accumulated filter passes.
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 2, "node-2": 2, "node-3": 3, "node-4": 2})
	withGeneratorTestK8sPlugins(t, ssn)
	for _, nodeName := range []string{"node-1", "node-2", "node-4"} {
		ssn.ClusterInfo.Nodes[nodeName].Node.Labels = map[string]string{"pool": "a"}
	}
	gang, _ := addGeneratorTestJob(t, ssn, 2, 1, "team-gang", "node-1", "node-2")
	setGeneratorTestMinAvailable(gang, 2)
	recorded, _ := addGeneratorTestJob(t, ssn, 1, 5, "team-recorded", "node-2")
	first, _ := addGeneratorTestJob(t, ssn, 1, 6, "team-victim", "node-3")
	second, _ := addGeneratorTestJob(t, ssn, 1, 7, "team-victim", "node-3")
	addGeneratorTestJob(t, ssn, 1, 8, "team-other", "node-3")
	pendingJob, _ := createJobWithTasks(1, 10, "team-pending", v1.PodPending, []v1.ResourceRequirements{{
		Requests: v1.ResourceList{resource_info.GPUResourceName: resource.MustParse("2")},
	}})
	for _, task := range pendingJob.GetAllPodsMap() {
		task.Pod.Spec.NodeSelector = nodeSelector
	}
	addGeneratorTestQueue(ssn, "team-pending")
	ssn.ClusterInfo.PodGroupInfos[pendingJob.UID] = pendingJob

	builder := NewPodAccumulatedScenarioBuilder(ssn, pendingJob, []*podgroup_info.PodGroupInfo{recorded},
		generatorTestVictimsQueue(ssn, gang, first, second), ssn.ClusterInfo.Nodes)
	var capacity *NodeLocalCapacity
	outcomes := map[bool]int{}
	for base := builder.GetValidAccumulatedScenario(); base != nil; base = builder.GetNextAccumulatedScenario() {
		if capacity == nil {
			capacity = NewNodeLocalCapacity(ssn, base)
		}
		_, minPendingTask := pendingTaskGpuStats(base)
		batches, nodeBatches, _ := buildVictimBatches(base)
		emitterCapacity := nodeCapacities(ssn, batches, nodeBatches, recordedFreedByNode(base))
		placement := newPendingTaskPlacement(ssn, base)
		for nodeName := range nodeBatches {
			expected := canHostAPendingTask(placement, nodeName, emitterCapacity[nodeName], minPendingTask)
			require.Equal(t, expected, capacity.CanHostPendingTask(base, nodeName), "node %s", nodeName)
			outcomes[expected]++
		}
	}
	require.Positive(t, outcomes[true])
	require.Positive(t, outcomes[false])
}
