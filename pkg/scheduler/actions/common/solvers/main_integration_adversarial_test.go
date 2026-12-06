// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

func TestMainIntegrationCompletionPreservesOtherAtomicPartitions(t *testing.T) {
	ssn, coreOnly, job := newMultiNodeGangCoreOnlySubScenario(t)
	var recordedTask, coreA, coreB *pod_info.PodInfo
	for _, task := range job.GetAllPodsMap() {
		switch task.Name {
		case "pod-60":
			coreA = task
		case "pod-61":
			coreB = task
		default:
			recordedTask = task
		}
	}
	// A recorded surplus plus one selected core task leaves one live task below
	// the original minimum. Completion must merge the two potential tasks only.
	recorded := job.CloneWithTasks([]*pod_info.PodInfo{recordedTask})
	sn := scenario.NewByNodeScenario(ssn, coreOnly.GetPreemptor(), coreOnly.PendingTasks(), nil,
		[]*podgroup_info.PodGroupInfo{recorded})
	sn.AddPotentialVictimsTasks([]*pod_info.PodInfo{coreA})
	recordedRepresentative := sn.GetVictimJobRepresentativeById(recordedTask)
	other, tasks := addGeneratorTestJob(t, ssn, 2, 30, "other", "node-1", "node-2")
	sn.AddPotentialVictimsTasks(tasks[:1])
	sn.AddPotentialVictimsTasks(tasks[1:])
	firstOther := sn.GetVictimJobRepresentativeById(tasks[0])
	secondOther := sn.GetVictimJobRepresentativeById(tasks[1])
	require.NotSame(t, firstOther, secondOther)

	addVictimsLeftStale(ssn, sn)

	require.Len(t, sn.RecordedVictimsTasks(), 1)
	require.Same(t, recordedRepresentative, sn.GetVictimJobRepresentativeById(recordedTask))
	require.Same(t, sn.GetVictimJobRepresentativeById(coreA), sn.GetVictimJobRepresentativeById(coreB))
	require.NotSame(t, recordedRepresentative, sn.GetVictimJobRepresentativeById(coreA))
	require.Same(t, firstOther, sn.GetVictimJobRepresentativeById(tasks[0]))
	require.Same(t, secondOther, sn.GetVictimJobRepresentativeById(tasks[1]))
	require.Equal(t, other.UID, firstOther.UID)
	require.Len(t, sn.PotentialVictimsTasks(), 4)
	fingerprint := fingerprintSearchScenario(sn, nil)
	addVictimsLeftStale(ssn, sn)
	require.Equal(t, fingerprint, fingerprintSearchScenario(sn, nil), "completion must be idempotent")
}

func TestMainIntegrationRefinementCompletesStaleVictims(t *testing.T) {
	ssn, coreOnly, job := newMultiNodeGangCoreOnlySubScenario(t)
	require.NoError(t, ssn.InitNodeScoringPool())
	var tasks []*pod_info.PodInfo
	for _, task := range job.GetAllPodsMap() {
		tasks = append(tasks, task)
	}
	whole := coreOnly.NewSubScenario()
	whole.AddPotentialVictimsTasks(tasks)
	ssn.AddScenarioGenerator("refine-stale", portfolioTestFactory(&portfolioTestGenerator{
		name: "refine-stale", scenarios: []api.ScenarioInfo{whole, coreOnly},
	}))
	calls := 0
	solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), func(sn api.ScenarioInfo) bool {
		calls++
		require.Len(t, sn.GetVictims()[job.UID].Tasks, 3, "lookahead must complete the broken victim gang before validation")
		return true
	}, generatorTestVictimsQueueFactory(ssn, job), framework.Reclaim, nil)
	solved, statement, _, _ := solver.SolveWithResult(ssn, coreOnly.GetPreemptor())
	require.True(t, solved)
	require.NotNil(t, statement)
	defer statement.Discard()
	require.GreaterOrEqual(t, calls, 3, "exercise initial simulation, refinement trial, and replay")
	var survivors []*pod_info.PodInfo
	for _, task := range tasks {
		if pod_status.IsActiveAllocatedStatus(task.Status) {
			survivors = append(survivors, task)
		}
	}
	require.True(t, len(survivors) == 0 || job.CloneWithTasks(survivors).IsGangSatisfied())
	statement.Discard()
	for _, task := range tasks {
		require.Equal(t, pod_status.Running, task.Status)
	}
	for _, task := range coreOnly.GetPreemptor().GetAllPodsMap() {
		require.Equal(t, pod_status.Pending, task.Status)
		require.Empty(t, task.NodeName)
	}
}

func TestMainIntegrationFallbackCreditsStaleCompletion(t *testing.T) {
	ssn, coreOnly, job := newMultiNodeGangCoreOnlySubScenario(t)
	require.NoError(t, ssn.InitNodeScoringPool())
	pending := addGeneratorTestPendingJob(t, ssn, 3, 40, "pending-three")
	setGeneratorTestMinAvailable(pending, 3)
	selected := podgroup_info.GetTasksToAllocate(pending, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.PartialTaskAllocation)
	// NodeLocalGreedy's retained fallback projects its validated outer prefix
	// onto one node. Outside the bounded index, this is the only remaining route.
	sn := scenario.NewByNodeScenario(ssn, pending, selected, nil, nil)
	sn.AddPotentialVictimsTasks(coreOnly.PotentialVictimsTasks())
	g := &VictimBundleGenerator{ctx: &SolveContext{Session: ssn, ActionType: framework.Reclaim},
		initialized: true, fallbackStarted: true, pending: selected,
		emitted: map[string]bool{}, fallback: &portfolioTestGenerator{name: "projected-core", scenarios: []api.ScenarioInfo{sn}}}
	g.initializeCapacity()
	completed := copyCandidate(sn)
	addVictimsLeftStale(ssn, completed)
	require.Len(t, completed.PotentialVictimsTasks(), 3)
	require.True(t, g.fallbackGPUCapacity(completed), "completed plan covers the complete three-task demand")
	result := newByPodSolver(ssn.ClusterInfo.Nodes, nil, false, framework.Reclaim).solve(ssn, completed)
	require.True(t, result.solved, "retained simulation witnesses feasibility after completion")
	result.statement.Discard()
	require.NotNil(t, g.Next(), "capacity rejection must not hide a feasible stale-completed fallback plan")
	require.False(t, job.IsStale())
}

func TestMainIntegrationHierarchicalSurplusSubsetKeepsOriginalGang(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node": 6})
	job, tasks := addGeneratorTestJob(t, ssn, 6, 20, "victim", "node")
	root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	root.SetMinSubGroup(ptr.To(int32(2)))
	for index, name := range []string{"a", "b", "c"} {
		child := subgroup_info.NewSubGroupSet(name, nil)
		child.AddPodSet(subgroup_info.NewPodSet(name, 1, nil))
		root.AddSubGroup(child)
		for _, task := range tasks[index*2 : index*2+2] {
			task.SubGroupName = name
			child.GetDescendantPodSets()[name].AssignTask(task)
		}
	}
	job.RootSubGroupSet = root
	job.PodSets = root.GetDescendantPodSets()
	require.True(t, job.IsGangSatisfied())
	pending := addGeneratorTestPendingJob(t, ssn, 2, 10, "pending")
	setGeneratorTestMinAvailable(pending, 2)
	g := &VictimBundleGenerator{ctx: &SolveContext{Session: ssn, PartialPendingJob: pending,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, job)}}
	g.initialize()
	require.Greater(t, len(g.batches), 3, "exercise recursive surplus and root-member removal before the final core")
	independent := 0
	for index, batch := range g.batches {
		if batch.required == uint64(1)<<index {
			independent++
		}
	}
	require.Greater(t, independent, 1, "later surplus batches must remain independently selectable")
	t.Logf("checking %d closed subsets across %d batches (%d independent)", (1<<len(g.batches))-1, len(g.batches), independent)
	for subset := uint64(1); subset < uint64(1)<<len(g.batches); subset++ {
		closed := subset
		for index, batch := range g.batches {
			if subset&(uint64(1)<<index) != 0 {
				closed |= batch.required
			}
		}
		removed := map[common_info.PodID]bool{}
		for index, batch := range g.batches {
			if closed&(uint64(1)<<index) != 0 {
				for _, task := range batch.tasks {
					removed[task.UID] = true
				}
			}
		}
		var survivors []*pod_info.PodInfo
		for _, task := range tasks {
			if !removed[task.UID] {
				survivors = append(survivors, task)
			}
		}
		require.True(t, len(survivors) == 0 || job.CloneWithTasks(survivors).IsGangSatisfied(),
			"subset %b closed to %b must satisfy the original hierarchy", subset, closed)
	}
}
