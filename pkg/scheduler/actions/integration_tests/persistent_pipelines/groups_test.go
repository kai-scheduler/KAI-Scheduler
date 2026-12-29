// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package persistent_pipelines

import (
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/topology_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	kaiv1alpha1 "github.com/kai-scheduler/api/kai/v1alpha1"
)

const rackLabel = "rack"

func rackNodes(racks map[string]string) map[string]nodes_fake.TestNodeBasic {
	result := map[string]nodes_fake.TestNodeBasic{}
	for name, rack := range racks {
		result[name] = nodes_fake.TestNodeBasic{GPUs: 2, Labels: map[string]string{rackLabel: rack}}
	}
	return result
}

func TestGangKeepsItsRequiredTopology(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  rackNodes(map[string]string{"node0": "r1", "node1": "r1"}),
		Queues: oneQueue(8),
		Topologies: []*kaiv1alpha1.Topology{{
			ObjectMeta: metav1.ObjectMeta{Name: "racks"},
			Spec:       kaiv1alpha1.TopologySpec{Levels: []kaiv1alpha1.TopologyLevel{{NodeLabel: rackLabel}}},
		}},
		Jobs: []*jobs_fake.TestJobBasic{
			job("victim-a", "a", low, 2, "node0"), job("victim-b", "a", low, 2, "node1"), job("gang", "a", high, 2, "", ""),
		},
	})
	c.beforeSession = func() {
		for _, j := range c.topology.Jobs {
			if j.Name != "gang" {
				continue
			}
			j.RootSubGroupSet = subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
				&topology_info.TopologyConstraintInfo{Topology: "racks", RequiredLevel: rackLabel})
			j.RootSubGroupSet.AddPodSet(subgroup_info.NewPodSet("default", 2, nil))
		}
	}
	c.cycle()
	c.cycle()
	require.Len(t, c.requests, 2)

	// node1 moves to another rack while the gang waits.
	c.topology.Nodes = rackNodes(map[string]string{"node0": "r1", "node1": "r2"})
	c.cycle()
	require.Empty(t, c.requests)
	require.Equal(t, 2, c.evictions)
}

// A pod of a waiting gang is recreated. The new pod has no saved placement, so the whole gang loses its room.
func TestRecreatedPodReleasesTheWholeGang(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 2, "node1": 2}),
		Queues: oneQueue(4),
		Jobs: []*jobs_fake.TestJobBasic{
			job("victim-a", "a", low, 2, "node0"), job("victim-b", "a", low, 2, "node1"), job("gang", "a", high, 2, "", ""),
		},
	})
	c.cycle()
	require.Len(t, c.requests, 2)
	delete(c.requests, "gang-1")

	ssn := c.cycle()
	require.Empty(t, c.requests, "allocate places the gang on the terminating pods, but does not save it")
	require.Equal(t, pod_status.Pipelined, inSession(ssn, "gang", "gang-0").Status)
	require.Equal(t, pod_status.Pipelined, inSession(ssn, "gang", "gang-1").Status)
	require.Equal(t, 2, c.evictions)
}

func TestElasticPodBeyondTheMinimumIsDroppedAlone(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 1, "node1": 1, "node2": 1}),
		Queues: oneQueue(3),
		Jobs: []*jobs_fake.TestJobBasic{
			job("victim-a", "a", low, 1, "node0"), job("victim-b", "a", low, 1, "node1"), job("victim-c", "a", low, 1, "node2"),
			job("gang", "a", high, 1, "", "", ""),
		},
	})
	c.minAvailable["gang"] = 2
	c.cycle()
	c.cycle()
	require.Len(t, c.requests, 3)
	delete(c.topology.Nodes, "node2")
	c.finish("victim-c-0")
	c.cycle()
	require.Len(t, c.requests, 2)
}

func TestLoweredQueueLimitDropsThePlacement(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 4}),
		Queues: oneQueue(4),
		Jobs: []*jobs_fake.TestJobBasic{
			job("victim", "a", low, 2, "node0"), job("neighbor", "a", high, 2, "node0"), job("requester", "a", high, 2, ""),
		},
	})
	c.cycle()
	c.expect("saved", states{"requester-0": "saved@node0"})
	c.topology.Queues[0].MaxAllowedGPUs = 2
	c.finish("victim-0")
	c.cycle()
	c.expect("over the limit", states{"requester-0": "pending"})
	require.Empty(t, c.requests)
}

// A short outage of the node is enough to lose the placement.
func TestCordonedNodeDropsThePlacement(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 2}),
		Queues: oneQueue(2),
		Jobs:   []*jobs_fake.TestJobBasic{job("victim", "a", low, 2, "node0"), job("requester", "a", high, 2, "")},
	})
	c.cycle()
	c.topology.Nodes["node0"] = nodes_fake.TestNodeBasic{GPUs: 2, Unschedulable: true}
	c.cycle()
	c.topology.Nodes["node0"] = nodes_fake.TestNodeBasic{GPUs: 2}
	c.cycle()
	c.expect("not saved anymore", states{"requester-0": "pending"})
	require.Equal(t, 1, c.evictions)
}

// The informer can still show a victim as running in the next cycle.
func TestLateEvictionUpdate(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 2}),
		Queues: oneQueue(2),
		Jobs:   []*jobs_fake.TestJobBasic{job("victim", "a", low, 2, "node0"), job("requester", "a", high, 2, "")},
	})
	c.cycle()
	c.task("victim-0").State = pod_status.Running
	c.cycle()
	c.expect("evicted and saved again", states{"victim-0": "terminating@node0", "requester-0": "saved@node0"})
	require.Equal(t, 2, c.evictions)
}

// Assumption (c), with the stale gang action alone and one bound pod.
func TestStaleGangEvictionCountsSavedPods(t *testing.T) {
	gang := &jobs_fake.TestJobBasic{Name: "gang", QueueName: "a", Priority: high, RequiredGPUsPerTask: 1,
		Tasks: []*tasks_fake.TestTaskBasic{
			{State: pod_status.Running, NodeName: "node0"}, {State: pod_status.Pending},
		}}
	for _, persistent := range []bool{false, true} {
		c := newCluster(t, persistent, test_utils.TestTopologyBasic{
			Nodes:  nodes(map[string]int{"node0": 1, "node1": 1}),
			Queues: oneQueue(2),
			Jobs:   []*jobs_fake.TestJobBasic{gang, job("victim", "a", low, 1, "node1")},
		})
		c.beforeActions = func(ssn *framework.Session) { ssn.OverrideGlobalDefaultStalenessGracePeriod(0) }
		c.cycle()
		c.cycle()
		require.Equal(t, pod_status.Running, gang.Tasks[0].State, "the gang waits for one pod and is not stale")
		require.Equal(t, 1, c.evictions)
	}
}
