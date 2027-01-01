// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package persistent_pipelines

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
)

func nodes(gpus map[string]int) map[string]nodes_fake.TestNodeBasic {
	result := map[string]nodes_fake.TestNodeBasic{}
	for name, count := range gpus {
		result[name] = nodes_fake.TestNodeBasic{GPUs: count}
	}
	return result
}

func oneQueue(gpus float64) []test_utils.TestQueueBasic {
	return []test_utils.TestQueueBasic{{Name: "a", DeservedGPUs: gpus, GPUOverQuotaWeight: 1}}
}

// The case of issue #2828: another queue, which allocate serves first, takes the room preemption made.
func TestPreemptionKeepsItsRoom(t *testing.T) {
	for _, persistent := range []bool{false, true} {
		t.Run(fmt.Sprintf("persistent=%v", persistent), func(t *testing.T) {
			first := 200
			c := newCluster(t, persistent, test_utils.TestTopologyBasic{
				Nodes: nodes(map[string]int{"node0": 8}),
				Queues: []test_utils.TestQueueBasic{
					{Name: "a", DeservedGPUs: 4, GPUOverQuotaWeight: 1},
					{Name: "b", DeservedGPUs: 4, GPUOverQuotaWeight: 1, Priority: &first},
				},
				Jobs: []*jobs_fake.TestJobBasic{
					job("victim-1", "a", low, 4, "node0"), job("victim-2", "a", low, 4, "node0"),
					job("requester", "a", high, 8, ""),
					job("other", "b", low, 8, ""),
				},
			})
			c.cycle()
			require.Equal(t, 2, c.evictions)

			for range 3 {
				c.cycle()
			}
			c.expect("while the victims terminate", states{
				"victim-1-0": "terminating@node0", "victim-2-0": "terminating@node0", "other-0": "pending",
			})
			c.finish("victim-1-0")
			c.cycle()
			c.expect("half of the room is free", states{"other-0": "pending"})

			c.finish("victim-2-0")
			c.cycle()
			if persistent {
				c.expect("all room is free", states{"requester-0": "running@node0", "other-0": "pending"})
				require.Equal(t, 1, c.saves, "waiting does not write to the API server")
				require.Equal(t, 1, c.pipelineEvents, "waiting does not repeat the event")
				require.Empty(t, c.requests)
			} else {
				c.expect("all room is free", states{"requester-0": "pending", "other-0": "running@node0"})
				require.Zero(t, c.saves)
			}
			require.Equal(t, 2, c.evictions)
		})
	}
}

// The reproduction in issue #2828: the victim's queue wins the tie in allocation order after the reclaim.
func TestReclaimKeepsItsRoom(t *testing.T) {
	for _, persistent := range []bool{false, true} {
		t.Run(fmt.Sprintf("persistent=%v", persistent), func(t *testing.T) {
			competitor := onlyOn(job("competitor", "b", low, 1, ""), "node0")
			competitor.JobAgeInMinutes = 10
			c := newCluster(t, persistent, test_utils.TestTopologyBasic{
				Nodes: nodes(map[string]int{"node0": 2, "node1": 1}),
				Queues: []test_utils.TestQueueBasic{
					{Name: "a", DeservedGPUs: 2, GPUOverQuotaWeight: 1},
					{Name: "b", DeservedGPUs: 1, GPUOverQuotaWeight: 1},
				},
				Jobs: []*jobs_fake.TestJobBasic{
					onlyOn(job("reclaimer", "a", low, 2, ""), "node0"), competitor, job("victim", "b", low, 2, "node0"),
				},
			})
			c.cycle()
			c.expect("the victim is reclaimed", states{"victim-0": "terminating@node0"})
			c.finish("victim-0")
			c.cycle()
			if persistent {
				c.expect("the room is free", states{"reclaimer-0": "running@node0", "competitor-0": "pending"})
			} else {
				c.expect("the room is free", states{"reclaimer-0": "pending", "competitor-0": "running@node0"})
			}
		})
	}
}

// Assumption (c): saved pods count toward the gang minimum.
func TestGangWaitsTogether(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 2, "node1": 2}),
		Queues: oneQueue(4),
		Jobs: []*jobs_fake.TestJobBasic{
			job("victim", "a", low, 2, "node0"),
			job("gang", "a", high, 2, "", ""),
			job("other", "a", low, 2, ""),
		},
	})
	// Stale gangs are evicted without a grace period.
	c.beforeActions = func(ssn *framework.Session) { ssn.OverrideGlobalDefaultStalenessGracePeriod(0) }
	// The other job must not take node1 before the gang preempts.
	other := c.topology.Jobs[2]
	c.topology.Jobs = c.topology.Jobs[:2]
	c.cycle()
	require.Equal(t, 1, c.evictions)
	require.Len(t, c.requests, 2, "the pod that fits without an eviction is saved too")

	c.topology.Jobs = append(c.topology.Jobs, other)
	for range 3 {
		ssn := c.cycle()
		require.Equal(t, pod_status.Pipelined, inSession(ssn, "gang", "gang-0").Status)
		require.Equal(t, pod_status.Pipelined, inSession(ssn, "gang", "gang-1").Status)
	}
	c.expect("the gang holds the idle node", states{"other-0": "pending"})

	c.finish("victim-0")
	c.cycle()
	require.Equal(t, pod_status.Running, c.task("gang-0").State)
	require.Equal(t, pod_status.Running, c.task("gang-1").State)
	require.Empty(t, c.requests)
}

func TestElasticGangStartsWithItsMinimum(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 1, "node1": 1, "node2": 1}),
		Queues: oneQueue(3),
		Jobs: []*jobs_fake.TestJobBasic{
			job("victim-a", "a", low, 1, "node0"), job("victim-b", "a", low, 1, "node1"),
			job("victim-c", "a", low, 1, "node2"),
			job("gang", "a", high, 1, "", "", ""),
		},
	})
	c.minAvailable["gang"] = 2
	c.cycle()
	c.cycle()
	require.Len(t, c.requests, 3)
	saved := map[string]int{}
	for _, request := range c.requests {
		saved[request.Spec.SelectedNode]++
	}
	require.Equal(t, map[string]int{"node0": 1, "node1": 1, "node2": 1}, saved, "every saved pod has its own room")

	c.finish("victim-a-0")
	c.cycle()
	require.Len(t, c.requests, 3, "one pod is below the minimum")

	c.finish("victim-b-0")
	c.cycle()
	require.Len(t, c.requests, 1, "two pods start and the third keeps waiting next to them")

	c.cycle()
	require.Len(t, c.requests, 1, "a mix of bound and saved pods is stable")
	c.finish("victim-c-0")
	c.cycle()
	require.Empty(t, c.requests)
	require.Equal(t, 3, c.evictions)
}

// Assumption (d): dropping the rest of a gang lets allocate place all of it in the same cycle.
func TestLostNodeReleasesTheWholeGang(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 2, "node1": 2}),
		Queues: oneQueue(8),
		Jobs: []*jobs_fake.TestJobBasic{
			job("victim-a", "a", low, 2, "node0"), job("victim-b", "a", low, 2, "node1"),
			job("gang", "a", high, 2, "", ""),
		},
	})
	c.cycle()
	require.Len(t, c.requests, 2)

	// node0 disappears with its victim, and two empty nodes join.
	c.finish("victim-a-0")
	delete(c.topology.Nodes, "node0")
	c.topology.Nodes["node2"] = nodes_fake.TestNodeBasic{GPUs: 2}
	c.topology.Nodes["node3"] = nodes_fake.TestNodeBasic{GPUs: 2}
	c.cycle()
	require.Empty(t, c.requests)
	require.Equal(t, pod_status.Running, c.task("gang-0").State)
	require.Equal(t, pod_status.Running, c.task("gang-1").State)
	require.ElementsMatch(t, []string{"node2", "node3"}, []string{c.task("gang-0").NodeName, c.task("gang-1").NodeName})
}

func TestPlacementThatStopsFittingIsDropped(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 2}),
		Queues: oneQueue(8),
		Jobs:   []*jobs_fake.TestJobBasic{job("victim", "a", low, 2, "node0"), job("requester", "a", high, 2, "")},
	})
	c.cycle()
	c.expect("saved", states{"requester-0": "saved@node0"})

	// A GPU breaks and an empty node joins.
	c.topology.Nodes["node0"] = nodes_fake.TestNodeBasic{GPUs: 1}
	c.topology.Nodes["node1"] = nodes_fake.TestNodeBasic{GPUs: 2}
	c.finish("victim-0")
	c.cycle()
	c.expect("allocate places it in the same cycle", states{"requester-0": "running@node1"})
	require.Empty(t, c.requests)
}

// Assumption (e): two saved placements cannot claim the same room, also when the room shrinks later.
func TestSavedPlacementsDoNotOverlap(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 4}),
		Queues: oneQueue(8),
		Jobs: []*jobs_fake.TestJobBasic{
			job("victim-a", "a", low, 2, "node0"), job("victim-b", "a", low, 2, "node0"),
			job("first", "a", high, 2, ""), job("second", "a", mid, 2, ""),
		},
	})
	c.cycle()
	c.cycle()
	c.expect("each has its own room", states{"first-0": "saved@node0", "second-0": "saved@node0"})
	require.Equal(t, 2, c.evictions)

	c.topology.Nodes["node0"] = nodes_fake.TestNodeBasic{GPUs: 2}
	c.finish("victim-a-0", "victim-b-0")
	c.cycle()
	c.expect("the higher priority wins the room that is left", states{"first-0": "running@node0", "second-0": "pending"})
}

func TestHigherPriorityEvictsSavedPipeline(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 2}),
		Queues: oneQueue(2),
		Jobs:   []*jobs_fake.TestJobBasic{job("victim", "a", low, 2, "node0"), job("requester", "a", mid, 2, "")},
	})
	c.cycle()
	c.expect("saved", states{"requester-0": "saved@node0"})

	c.topology.Jobs = append(c.topology.Jobs, job("urgent", "a", high, 2, ""))
	c.cycle()
	c.expect("the urgent pod takes over the placement",
		states{"urgent-0": "saved@node0", "requester-0": "pending", "victim-0": "terminating@node0"})
	require.Equal(t, 1, c.evictions, "no pod is deleted for it")

	c.finish("victim-0")
	c.cycle()
	c.expect("the room is free", states{"urgent-0": "running@node0", "requester-0": "pending"})
}

func TestNonPreemptibleSavedPipelineIsNotEvicted(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 2}),
		Queues: oneQueue(2),
		Jobs:   []*jobs_fake.TestJobBasic{job("victim", "a", low, 2, "node0"), job("requester", "a", 100, 2, "")},
	})
	c.cycle()
	c.topology.Jobs = append(c.topology.Jobs, job("urgent", "a", 125, 2, ""))
	c.cycle()
	c.expect("kept", states{"requester-0": "saved@node0", "urgent-0": "pending"})
}

func TestMovedPipelineIsSavedAgain(t *testing.T) {
	// waiting is saved on node0 while node1 is full. When node1 frees up, big only fits on node0.
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 4, "node1": 2}),
		Queues: oneQueue(8),
		Jobs: []*jobs_fake.TestJobBasic{
			onlyOn(job("victim", "a", low, 4, "node0"), "node0"), job("temp", "a", high, 2, "node1"),
			job("waiting", "a", mid, 2, ""),
		},
	})
	c.cycle()
	c.expect("saved", states{"waiting-0": "saved@node0"})

	c.finish("temp-0")
	c.topology.Jobs = append(c.topology.Jobs, onlyOn(job("big", "a", mid, 4, ""), "node0"))
	c.cycle()
	c.expect("consolidation moves the saved pipeline", states{"waiting-0": "saved@node1", "big-0": "saved@node0"})
	require.Equal(t, 1, c.evictions)

	c.cycle()
	c.expect("the new place is free", states{"waiting-0": "running@node1", "big-0": "saved@node0"})
	c.finish("victim-0")
	c.cycle()
	c.expect("done", states{"big-0": "running@node0"})
}

func TestMovedRunningVictimIsNotSaved(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 4, "node1": 2}),
		Queues: oneQueue(8),
		Jobs:   []*jobs_fake.TestJobBasic{job("small", "a", low, 2, "node0"), job("big", "a", low, 4, "")},
	})
	c.cycle()
	c.expect("consolidated", states{"small-0": "terminating@node0", "big-0": "saved@node0"})
	require.Len(t, c.requests, 1)
}

func TestFailureToSaveOrDelete(t *testing.T) {
	topology := func() test_utils.TestTopologyBasic {
		return test_utils.TestTopologyBasic{
			Nodes:  nodes(map[string]int{"node0": 2}),
			Queues: oneQueue(2),
			Jobs:   []*jobs_fake.TestJobBasic{job("victim", "a", low, 2, "node0"), job("requester", "a", mid, 2, "")},
		}
	}
	t.Run("a failed save does not stop the eviction", func(t *testing.T) {
		c := newCluster(t, true, topology())
		c.saveErr = errAPI
		c.cycle()
		c.expect("evicted", states{"victim-0": "terminating@node0", "requester-0": "pending"})
		c.finish("victim-0")
		c.cycle()
		c.expect("scheduled as today", states{"requester-0": "running@node0"})
	})
	t.Run("a pipeline whose request cannot be deleted is not evicted", func(t *testing.T) {
		c := newCluster(t, true, topology())
		c.cycle()
		c.deleteErr = errAPI
		c.topology.Jobs = append(c.topology.Jobs, job("urgent", "a", high, 2, ""))
		ssn := c.cycle()
		c.expect("kept", states{"requester-0": "saved@node0", "urgent-0": "pending"})
		require.Equal(t, pod_status.Pipelined, inSession(ssn, "requester", "requester-0").Status)
	})
}

func TestRequestOfPodThatIsNotPendingIsDeleted(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 2}),
		Queues: oneQueue(2),
		Jobs:   []*jobs_fake.TestJobBasic{job("victim", "a", low, 2, "node0"), job("requester", "a", mid, 2, "")},
	})
	c.cycle()
	c.finish("victim-0")
	// The scheduler bound the pod, but could not delete the request.
	c.deleteErr = errAPI
	c.cycle()
	c.deleteErr = nil
	require.Equal(t, pod_status.Running, c.task("requester-0").State)
	require.Len(t, c.requests, 1)
	c.cycle()
	require.Empty(t, c.requests)
	require.Equal(t, 1, c.evictions)
}
