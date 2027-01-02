// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	k8splugins "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/plugins"
)

func TestSubScenariosSkipNodesNoPendingTaskMayRunOn(t *testing.T) {
	for _, tt := range []struct {
		name          string
		victimNodes   []string
		expectVictims bool
	}{
		// Only node-1 is in the pending task's pool: evicting node-2's victim cannot make room for it.
		{name: "victims in and outside the pool", victimNodes: []string{"node-2", "node-1"}, expectVictims: true},
		{name: "victims only outside the pool", victimNodes: []string{"node-2"}, expectVictims: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ssn, pendingJob, victims := newNodePlacementTestSetup(t, tt.victimNodes)
			builder := NewPodAccumulatedScenarioBuilder(ssn, pendingJob, nil,
				generatorTestVictimsQueue(ssn, victims...), ssn.ClusterInfo.Nodes)

			var victimNodes []string
			for sn := builder.GetValidScenario(); sn != nil; sn = builder.GetNextScenario() {
				victimNodes = append(victimNodes, nodesOfTasks(sn.PotentialVictimsTasks())...)
			}
			require.NotContains(t, victimNodes, "node-2")
			if tt.expectVictims {
				require.Contains(t, victimNodes, "node-1")
			} else {
				require.Empty(t, victimNodes)
			}
		})
	}
}

func TestNodeLocalCapacitySkipsNodesNoPendingTaskMayRunOn(t *testing.T) {
	ssn, pendingJob, victims := newNodePlacementTestSetup(t, []string{"node-2", "node-1"})
	builder := NewPodAccumulatedScenarioBuilder(ssn, pendingJob, nil,
		generatorTestVictimsQueue(ssn, victims...), ssn.ClusterInfo.Nodes)

	var capacity *NodeLocalCapacity
	hosts := map[string]bool{}
	for base := builder.GetValidAccumulatedScenario(); base != nil; base = builder.GetNextAccumulatedScenario() {
		if capacity == nil {
			capacity = NewNodeLocalCapacity(ssn, base)
		}
		for _, nodeName := range nodesOfTasks(base.PotentialVictimsTasks()) {
			hosts[nodeName] = capacity.CanHostPendingTask(base, nodeName)
		}
	}
	require.Equal(t, map[string]bool{"node-1": true, "node-2": false}, hosts)
}

func TestPendingTaskPlacementAllowsTheNodesOfAnyPendingTask(t *testing.T) {
	for _, tt := range []struct {
		name          string
		thirdSelector map[string]string
		expected      map[string]bool
	}{
		{
			name:          "every task has a pool",
			thirdSelector: map[string]string{"pool": "b"},
			expected:      map[string]bool{"node-1": true, "node-2": true, "node-3": false, "unknown-node": true},
		},
		{
			name:     "one task may run anywhere",
			expected: map[string]bool{"node-1": true, "node-2": true, "node-3": true, "unknown-node": true},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1, "node-3": 1})
			ssn.ClusterInfo.Nodes["node-1"].Node.Labels = map[string]string{"pool": "a"}
			ssn.ClusterInfo.Nodes["node-2"].Node.Labels = map[string]string{"pool": "b"}
			pendingJob, tasks := createJobWithTasks(3, 10, "team-pending", v1.PodPending,
				[]v1.ResourceRequirements{requireOneGPU()})
			// Two tasks of one template share a selector; the third has its own, or none.
			tasks[0].Pod.Spec.NodeSelector = map[string]string{"pool": "a"}
			tasks[1].Pod.Spec.NodeSelector = map[string]string{"pool": "a"}
			tasks[2].Pod.Spec.NodeSelector = tt.thirdSelector

			placement := newPendingTaskPlacement(ssn, scenario.NewByNodeScenario(ssn, pendingJob, tasks, nil, nil))

			allowed := map[string]bool{}
			for nodeName := range tt.expected {
				allowed[nodeName] = placement.allows(nodeName)
			}
			require.Equal(t, tt.expected, allowed)
		})
	}
}

// newNodePlacementTestSetup builds two full two-GPU nodes: one-GPU victims on victimNodes (one job each, in that
// order), and pods that are no victims in the rest. The pending one-GPU task may run only on node-1 (pool a), so it
// fits only where a victim on node-1 is evicted.
func newNodePlacementTestSetup(
	t *testing.T, victimNodes []string,
) (*framework.Session, *podgroup_info.PodGroupInfo, []*podgroup_info.PodGroupInfo) {
	t.Helper()

	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 2, "node-2": 2})
	withGeneratorTestK8sPlugins(t, ssn)
	ssn.ClusterInfo.Nodes["node-1"].Node.Labels = map[string]string{"pool": "a"}

	var victims []*podgroup_info.PodGroupInfo
	free := map[string]int{"node-1": 2, "node-2": 2}
	for index, nodeName := range victimNodes {
		victim, _ := addGeneratorTestJob(t, ssn, 1, index+1, "team-victim", nodeName)
		victims = append(victims, victim)
		free[nodeName]--
	}
	for index, nodeName := range []string{"node-1", "node-2"} {
		if free[nodeName] > 0 {
			addGeneratorTestJob(t, ssn, free[nodeName], 90+index, "team-other", nodeName)
		}
	}

	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
	for _, task := range pendingJob.GetAllPodsMap() {
		task.Pod.Spec.NodeSelector = map[string]string{"pool": "a"}
	}
	return ssn, pendingJob, victims
}

// withGeneratorTestK8sPlugins gives ssn the cache that the node affinity filter reads the k8s plugins from.
func withGeneratorTestK8sPlugins(t *testing.T, ssn *framework.Session) {
	t.Helper()

	cacheMock := cache.NewMockCache(gomock.NewController(t))
	client := fake.NewSimpleClientset()
	informerFactory := informers.NewSharedInformerFactory(client, 0)
	lister := cache.NewK8sClusterPodAffinityInfo()
	cacheMock.EXPECT().KubeClient().AnyTimes().Return(client)
	cacheMock.EXPECT().KubeInformerFactory().AnyTimes().Return(informerFactory)
	cacheMock.EXPECT().SnapshotSharedLister().AnyTimes().Return(lister)
	cacheMock.EXPECT().InternalK8sPlugins().AnyTimes().Return(
		k8splugins.InitializeInternalPlugins(client, informerFactory, lister))
	ssn.Cache = cacheMock
}

func nodesOfTasks(tasks []*pod_info.PodInfo) []string {
	var nodeNames []string
	seen := map[string]bool{}
	for _, task := range tasks {
		if !seen[task.NodeName] {
			seen[task.NodeName] = true
			nodeNames = append(nodeNames, task.NodeName)
		}
	}
	return nodeNames
}
