// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/nodeavailability"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/nodeplacement"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/topology"
)

func TestSolveReusesScoresAcrossRejectedVictimSets(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"a": 1, "b": 1, "c": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	nodeplacement.New(nil).OnSessionOpen(ssn)
	nodeavailability.New(nil).OnSessionOpen(ssn)
	topology.New(nil).OnSessionOpen(ssn)
	_, a := addGeneratorTestJob(t, ssn, 1, 21, "victims", "a")
	_, b := addGeneratorTestJob(t, ssn, 1, 22, "victims", "b")
	addGeneratorTestJob(t, ssn, 1, 23, "victims", "c")
	job := addGeneratorTestPendingJob(t, ssn, 1, 10, "pending")
	tasks := job.GetPendingTasks()
	nodes := []*node_info.NodeInfo{ssn.ClusterInfo.Nodes["a"], ssn.ClusterInfo.Nodes["b"], ssn.ClusterInfo.Nodes["c"]}

	// Keep the victims off the nodes until the pending job has been scored.
	ssn.AddPrePredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo) error {
		if task.Job != job.UID {
			return errors.New("victim cannot relocate")
		}
		return nil
	})
	calls := map[string]*atomic.Int32{"a": {}, "b": {}, "c": {}}
	ssn.AddCacheableNodeOrderFn(func(_ *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
		calls[node.Name].Add(1)
		return 0, nil
	}, nil)
	ssn.AddScenarioGenerator("vary-victims", portfolioTestFactory(&portfolioTestGenerator{
		name: "vary-victims",
		scenarios: []api.ScenarioInfo{
			scenario.NewByNodeScenario(ssn, job, tasks, a, nil),
			scenario.NewByNodeScenario(ssn, job, tasks, []*pod_info.PodInfo{a[0], b[0]}, nil),
			scenario.NewByNodeScenario(ssn, job, tasks, b, nil),
		},
	}))
	attempts := 0
	solver := NewJobsSolver(nodes, func(api.ScenarioInfo) bool {
		attempts++
		return attempts == 3
	}, generatorTestVictimsQueueFactory(ssn), framework.Reclaim, nil)
	solved, stmt, _ := solver.Solve(ssn, job)
	require.True(t, solved)
	require.Equal(t, "b", tasks[0].NodeName)
	stmt.Discard()

	// The binpack range stays [0,1]. Only b changes on the second attempt,
	// then only a on the third. c stays full throughout.
	require.EqualValues(t, 2, calls["a"].Load())
	require.EqualValues(t, 2, calls["b"].Load())
	require.EqualValues(t, 1, calls["c"].Load())
	ssn.OrderedNodesByTask(nodes, tasks[0])
	require.EqualValues(t, 2, calls["c"].Load(), "scores must expire on return from Solve")
}

func TestScoreCacheTracksPipelineAndBinpackRange(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"a": 1, "b": 2, "c": 4})
	require.NoError(t, ssn.InitNodeScoringPool())
	nodeplacement.New(nil).OnSessionOpen(ssn)
	_, victims := addGeneratorTestJob(t, ssn, 1, 20, "victims", "b")
	tasks := addGeneratorTestPendingJob(t, ssn, 2, 10, "pending").GetPendingTasks()
	a, b, c := ssn.ClusterInfo.Nodes["a"], ssn.ClusterInfo.Nodes["b"], ssn.ClusterInfo.Nodes["c"]
	nodes := []*node_info.NodeInfo{c, b, a}
	var calls atomic.Int32
	ssn.AddCacheableNodeOrderFn(func(_ *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
		calls.Add(1)
		if node == b {
			return 4, nil
		}
		return 0, nil
	}, nil)
	t.Cleanup(ssn.BeginNodeScoreCache())
	stmt := ssn.Statement()
	defer stmt.Discard()
	require.NoError(t, stmt.Evict(victims[0], "", eviction_info.EvictionMetadata{}))
	checkpoint := stmt.Checkpoint()
	// b has 2 GPUs free, so its binpack score is 6, plus the bonus of 4.
	require.Equal(t, []*node_info.NodeInfo{b, a, c}, ssn.OrderedNodesByTask(nodes, tasks[1]))
	require.NoError(t, stmt.Pipeline(tasks[0], "b", true))
	require.Equal(t, float64(1), b.NonAllocatedResource(resource_info.GPUResourceName))
	require.Equal(t, []*node_info.NodeInfo{b, a, c}, ssn.OrderedNodesByTask(nodes, tasks[1]))
	require.EqualValues(t, 4, calls.Load())
	require.NoError(t, stmt.Rollback(checkpoint))
	require.Equal(t, []*node_info.NodeInfo{b, a, c}, ssn.OrderedNodesByTask(nodes, tasks[1].Clone()))
	require.EqualValues(t, 5, calls.Load())
	// Dropping c changes the maximum from 4 to 2. b's raw score falls to 0.
	require.Equal(t, []*node_info.NodeInfo{a, b}, ssn.OrderedNodesByTask(nodes[1:], tasks[1]))
	require.EqualValues(t, 7, calls.Load())
	require.Equal(t, []*node_info.NodeInfo{b, a, c}, ssn.OrderedNodesByTask(nodes, tasks[1]))
	require.EqualValues(t, 10, calls.Load())
}
