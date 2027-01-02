// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package nodelocalgreedy

import (
	"fmt"
	"sort"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_affinity"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/queue_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	k8splugins "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/plugins"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/multinodegang"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/scheduler_util"
	"github.com/kai-scheduler/api/constants"
	schedulingv2 "github.com/kai-scheduler/api/scheduling/v2"
	schedulingv2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

type SolveContext = solvers.SolveContext
type GenerateVictimsQueue = solvers.GenerateVictimsQueue

func TestNodeLocalGreedyEmitsRecordedVictimsBeforePotentialVictims(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1})
	recordedJob, recordedTasks := addGeneratorTestJob(t, ssn, 1, 1, "team-recorded", "node-1")
	victimJob, victimTasks := addGeneratorTestJob(t, ssn, 1, 2, "team-victim", "node-2")
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")

	generator := NewNodeLocalGreedyGenerator(&SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		RecordedVictimsJobs:  []*podgroup_info.PodGroupInfo{recordedJob},
		RecordedVictimsTasks: recordedTasks,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, victimJob),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	require.Equal(t, constants.GeneratorNodeLocalGreedy, generator.Name())

	sn := requireByNodeScenario(t, generator.Next())
	require.ElementsMatch(t, podNames(recordedTasks), podNames(sn.RecordedVictimsTasks()))
	require.Empty(t, sn.PotentialVictimsTasks())

	sn = requireByNodeScenario(t, generator.Next())
	require.ElementsMatch(t, podNames(recordedTasks), podNames(sn.RecordedVictimsTasks()))
	require.ElementsMatch(t, podNames(victimTasks), podNames(sn.PotentialVictimsTasks()))
	require.Nil(t, generator.Next())
}

func TestNodeLocalGreedyKeepsWholeVictimJobs(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1})
	victimJob, victimTasks := addGeneratorTestJob(t, ssn, 2, 1, "team-victim", "node-1", "node-2")
	setGeneratorTestMinAvailable(victimJob, 2)
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")

	generator := NewNodeLocalGreedyGenerator(&SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, victimJob),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	sn := requireByNodeScenario(t, generator.Next())
	require.ElementsMatch(t, podNames(victimTasks), podNames(sn.PotentialVictimsTasks()))
	for _, task := range victimTasks {
		representative := sn.GetVictimJobRepresentativeById(task)
		require.NotNil(t, representative)
		require.Len(t, representative.GetAllPodsMap(), len(victimTasks))
	}
	require.Nil(t, generator.Next())
}

func TestNodeLocalGreedyKeepsVictimRepresentativesPerJob(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 2})
	firstJob, firstTasks := addGeneratorTestJob(t, ssn, 1, 1, "team-first", "node-1")
	secondJob, secondTasks := addGeneratorTestJob(t, ssn, 1, 2, "team-second", "node-1")
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")

	generator := NewNodeLocalGreedyGenerator(&SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, firstJob, secondJob),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	sn := requireByNodeScenario(t, generator.Next())
	require.ElementsMatch(t, podNames(secondTasks), podNames(sn.PotentialVictimsTasks()))

	for _, task := range secondTasks {
		representative := sn.GetVictimJobRepresentativeById(task)
		require.NotNil(t, representative)
		require.Equal(t, secondJob.UID, representative.UID)
		require.ElementsMatch(t, podNames(secondTasks), podNamesFromMap(representative.GetAllPodsMap()))
	}

	sn = requireByNodeScenario(t, generator.Next())
	require.ElementsMatch(t, append(podNames(firstTasks), podNames(secondTasks)...), podNames(sn.PotentialVictimsTasks()))
	for _, task := range firstTasks {
		representative := sn.GetVictimJobRepresentativeById(task)
		require.NotNil(t, representative)
		require.Equal(t, firstJob.UID, representative.UID)
		require.ElementsMatch(t, podNames(firstTasks), podNamesFromMap(representative.GetAllPodsMap()))
	}
	for _, task := range secondTasks {
		representative := sn.GetVictimJobRepresentativeById(task)
		require.NotNil(t, representative)
		require.Equal(t, secondJob.UID, representative.UID)
		require.ElementsMatch(t, podNames(secondTasks), podNamesFromMap(representative.GetAllPodsMap()))
	}
}

func TestNodeLocalGreedyPreservesAccumulatedVictimQueueProgression(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1})
	firstJob, firstTasks := addGeneratorTestJob(t, ssn, 1, 1, "team-first", "node-1")
	secondJob, secondTasks := addGeneratorTestJob(t, ssn, 1, 2, "team-second", "node-2")
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")

	generator := NewNodeLocalGreedyGenerator(&SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, firstJob, secondJob),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	first := requireByNodeScenario(t, generator.Next())
	require.ElementsMatch(t, podNames(secondTasks), podNames(first.PotentialVictimsTasks()))

	second := requireByNodeScenario(t, generator.Next())
	require.ElementsMatch(t, podNames(firstTasks), podNames(second.PotentialVictimsTasks()))
	require.Nil(t, generator.Next())
}

func TestNodeLocalGreedyOrdersCandidatesBySmallestUsefulNode(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 2})
	oneGpuJob, oneGpuTasks := addGeneratorTestJob(t, ssn, 1, 1, "team-small", "node-1")
	twoGpuJob, twoGpuTasks := addGeneratorTestJob(t, ssn, 2, 2, "team-large", "node-2", "node-2")
	setGeneratorTestMinAvailable(twoGpuJob, 2)
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")

	generator := NewNodeLocalGreedyGenerator(&SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, twoGpuJob, oneGpuJob),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	first := requireByNodeScenario(t, generator.Next())
	require.ElementsMatch(t, podNames(oneGpuTasks), podNames(first.PotentialVictimsTasks()))

	second := requireByNodeScenario(t, generator.Next())
	require.ElementsMatch(t, podNames(twoGpuTasks), podNames(second.PotentialVictimsTasks()))
	require.Nil(t, generator.Next())
}

func TestNodeLocalGreedyFiltersInsufficientAccumulatedScenarios(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 2})
	oneGpuJob, _ := addGeneratorTestJob(t, ssn, 1, 1, "team-small", "node-1")
	twoGpuJob, twoGpuTasks := addGeneratorTestJob(t, ssn, 2, 2, "team-large", "node-2", "node-2")
	setGeneratorTestMinAvailable(twoGpuJob, 2)
	pendingJob := addGeneratorTestPendingJob(t, ssn, 2, 10, "team-pending")
	setGeneratorTestMinAvailable(pendingJob, 2)

	generator := NewNodeLocalGreedyGenerator(&SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, oneGpuJob, twoGpuJob),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	first := requireByNodeScenario(t, generator.Next())
	require.ElementsMatch(t, podNames(twoGpuTasks), podNames(first.PotentialVictimsTasks()))
	require.Nil(t, generator.Next())
}

func TestNodeLocalGreedySkipsNodesThatCannotHostAPendingTask(t *testing.T) {
	// node-3 is idle, so the accumulated filter passes from the first victim on. Evicting node-1's victim frees one
	// GPU next to a GPU no victim holds; evicting node-2's victim frees both of its GPUs.
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 2, "node-2": 2, "node-3": 2})
	smallVictim, _ := addGeneratorTestJob(t, ssn, 1, 1, "team-victim", "node-1")
	addGeneratorTestJob(t, ssn, 1, 2, "team-other", "node-1")
	largeVictim, largeVictimTasks := addGeneratorTestJob(t, ssn, 2, 3, "team-victim", "node-2")
	setGeneratorTestMinAvailable(largeVictim, 2)
	pendingJob := addGeneratorTestPendingJobRequesting(t, ssn, 1, 10, "team-pending", requireGPUs(2))

	generator := NewNodeLocalGreedyGenerator(&SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, smallVictim, largeVictim),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	require.Equal(t, [][]string{podNames(largeVictimTasks)}, drainPotentialVictimNames(t, generator))
}

func TestNodeLocalGreedySkipsNodesNoPendingTaskMayRunOn(t *testing.T) {
	// Both nodes are full. The pending task may run only in pool a, on node-1, so evicting node-2's victim, first in
	// the queue, cannot make room for it.
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 2, "node-2": 2})
	withGeneratorTestK8sPlugins(t, ssn)
	ssn.ClusterInfo.Nodes["node-1"].Node.Labels = map[string]string{"pool": "a"}
	outsideVictim, _ := addGeneratorTestJob(t, ssn, 1, 1, "team-victim", "node-2")
	insideVictim, insideVictimTasks := addGeneratorTestJob(t, ssn, 1, 2, "team-victim", "node-1")
	addGeneratorTestJob(t, ssn, 2, 3, "team-other", "node-1", "node-2")
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
	for _, task := range pendingJob.GetAllPodsMap() {
		task.Pod.Spec.NodeSelector = map[string]string{"pool": "a"}
	}

	generator := NewNodeLocalGreedyGenerator(&SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, outsideVictim, insideVictim),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	require.Equal(t, [][]string{podNames(insideVictimTasks)}, drainPotentialVictimNames(t, generator))
}

func TestNodeLocalGreedyCountsTheNodesFreeGPUs(t *testing.T) {
	for _, tt := range []struct {
		name          string
		otherGPU      func(t *testing.T, ssn *framework.Session)
		expectEmitted bool
	}{
		{
			name:          "idle",
			otherGPU:      func(*testing.T, *framework.Session) {},
			expectEmitted: true,
		},
		{
			name: "releasing",
			otherGPU: func(t *testing.T, ssn *framework.Session) {
				addGeneratorTestReleasingJob(t, ssn, 2, "team-other", "node-1")
			},
			expectEmitted: true,
		},
		{
			name: "held by a running pod that is not a victim",
			otherGPU: func(t *testing.T, ssn *framework.Session) {
				addGeneratorTestJob(t, ssn, 1, 2, "team-other", "node-1")
			},
			expectEmitted: false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// node-9 is idle, so the accumulated filter passes in every case.
			ssn := newGeneratorTestSession(t, map[string]int{"node-1": 2, "node-9": 2})
			victim, victimTasks := addGeneratorTestJob(t, ssn, 1, 1, "team-victim", "node-1")
			tt.otherGPU(t, ssn)
			pendingJob := addGeneratorTestPendingJobRequesting(t, ssn, 1, 10, "team-pending", requireGPUs(2))

			generator := NewNodeLocalGreedyGenerator(&SolveContext{
				Session:              ssn,
				ActionType:           framework.Reclaim,
				PartialPendingJob:    pendingJob,
				GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, victim),
				FeasibleNodes:        ssn.ClusterInfo.Nodes,
			})

			require.NotNil(t, generator)
			var expected [][]string
			if tt.expectEmitted {
				expected = [][]string{podNames(victimTasks)}
			}
			require.Equal(t, expected, drainPotentialVictimNames(t, generator))
		})
	}
}

func TestNodeLocalGreedyCountsRecordedVictimsOnTheNode(t *testing.T) {
	for _, tt := range []struct {
		name          string
		recordedNode  string
		expectEmitted bool
	}{
		{name: "recorded victim on the same node", recordedNode: "node-1", expectEmitted: true},
		{name: "recorded victim on another node", recordedNode: "node-2", expectEmitted: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// node-9 is idle, so the accumulated filter passes in every case.
			ssn := newGeneratorTestSession(t, map[string]int{"node-1": 2, "node-2": 2, "node-9": 2})
			victim, victimTasks := addGeneratorTestJob(t, ssn, 1, 1, "team-victim", "node-1")
			recordedJob, recordedTasks := addGeneratorTestJob(t, ssn, 1, 2, "team-recorded", tt.recordedNode)
			if tt.recordedNode != "node-1" {
				addGeneratorTestJob(t, ssn, 1, 3, "team-other", "node-1")
			}
			pendingJob := addGeneratorTestPendingJobRequesting(t, ssn, 1, 10, "team-pending", requireGPUs(2))

			generator := NewNodeLocalGreedyGenerator(&SolveContext{
				Session:              ssn,
				ActionType:           framework.Reclaim,
				PartialPendingJob:    pendingJob,
				RecordedVictimsJobs:  []*podgroup_info.PodGroupInfo{recordedJob},
				RecordedVictimsTasks: recordedTasks,
				GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, victim),
				FeasibleNodes:        ssn.ClusterInfo.Nodes,
			})

			require.NotNil(t, generator)
			// The scenario of the recorded victims alone comes first, as before.
			expected := [][]string{{}}
			if tt.expectEmitted {
				expected = append(expected, podNames(victimTasks))
			}
			require.Equal(t, expected, drainPotentialVictimNames(t, generator))
		})
	}
}

func TestNodeLocalGreedyCountsOnlyTheNodesShareOfAVictimBatch(t *testing.T) {
	// The gang's pod on node-b frees nothing on node-a. node-9 is idle, so the accumulated filter passes.
	ssn := newGeneratorTestSession(t, map[string]int{"node-a": 2, "node-b": 2, "node-9": 2})
	gang, gangTasks := addGeneratorTestJob(t, ssn, 2, 1, "team-gang", "node-a", "node-b")
	setGeneratorTestMinAvailable(gang, 2)
	addGeneratorTestJob(t, ssn, 1, 5, "team-other", "node-a")
	single, singleTasks := addGeneratorTestJob(t, ssn, 1, 6, "team-single", "node-b")
	pendingJob := addGeneratorTestPendingJobRequesting(t, ssn, 1, 10, "team-pending", requireGPUs(2))

	generator := NewNodeLocalGreedyGenerator(&SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, gang, single),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	require.Equal(t, [][]string{podNames(append(gangTasks, singleTasks...))}, drainPotentialVictimNames(t, generator))
}

func TestNodeLocalGreedyKeepsEveryNodeForPendingTasksWithoutGPUs(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 2})
	victim, victimTasks := addGeneratorTestJob(t, ssn, 1, 1, "team-victim", "node-1")
	addGeneratorTestJob(t, ssn, 1, 2, "team-other", "node-1")
	pendingJob := addGeneratorTestPendingJobRequesting(t, ssn, 1, 10, "team-pending", v1.ResourceRequirements{})

	generator := NewNodeLocalGreedyGenerator(&SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, victim),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	require.Equal(t, [][]string{podNames(victimTasks)}, drainPotentialVictimNames(t, generator))
}

func TestNodeLocalGreedyReturnsNilWhenVictimQueueExhausted(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1})
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")

	generator := NewNodeLocalGreedyGenerator(&SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	require.Nil(t, generator.Next())
}

func TestNodeLocalGreedyDoesNotBuildScenariosUntilNext(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1})
	victimJob, victimTasks := addGeneratorTestJob(t, ssn, 1, 1, "team-victim", "node-1")
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
	queueBuilds := 0

	generator := NewNodeLocalGreedyGenerator(&SolveContext{
		Session:           ssn,
		ActionType:        framework.Reclaim,
		PartialPendingJob: pendingJob,
		GenerateVictimsQueue: func() *utils.JobsOrderByQueues {
			queueBuilds++
			return generatorTestVictimsQueue(ssn, victimJob)
		},
		FeasibleNodes: ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	require.Zero(t, queueBuilds)

	sn := requireByNodeScenario(t, generator.Next())
	require.Equal(t, 1, queueBuilds)
	require.ElementsMatch(t, podNames(victimTasks), podNames(sn.PotentialVictimsTasks()))

	require.Nil(t, generator.Next())
	require.Equal(t, 1, queueBuilds)
}

func TestNodeLocalGreedyUsesIndependentVictimsQueue(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1})
	victimJob, victimTasks := addGeneratorTestJob(t, ssn, 1, 1, "team-victim", "node-1")
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")
	ctx := &SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, victimJob),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	}

	nodeLocal := NewNodeLocalGreedyGenerator(ctx)
	require.NotNil(t, nodeLocal)
	require.NotNil(t, nodeLocal.Next())

	multiNode := multinodegang.NewMultiNodeGangGenerator(ctx)
	require.NotNil(t, multiNode)
	sn := requireByNodeScenario(t, multiNode.Next())
	require.ElementsMatch(t, podNames(victimTasks), podNames(sn.PotentialVictimsTasks()))
}

func TestNodeLocalGreedyRequeuesElasticVictims(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 3})
	victimJob, victimTasks := addGeneratorTestJob(t, ssn, 3, 1, "team-victim", "node-1", "node-1", "node-1")
	setGeneratorTestMinAvailable(victimJob, 1)
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")

	generator := NewNodeLocalGreedyGenerator(&SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, victimJob),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	firstEvictableTasks, _ := podgroup_info.GetTasksToEvict(victimJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn)

	sn := requireByNodeScenario(t, generator.Next())
	require.ElementsMatch(t, podNames(firstEvictableTasks), podNames(sn.PotentialVictimsTasks()))

	sn = requireByNodeScenario(t, generator.Next())
	require.NotEmpty(t, sn.PotentialVictimsTasks())
	require.Subset(t, podNames(victimTasks), podNames(sn.PotentialVictimsTasks()))
	for next := generator.Next(); next != nil; next = generator.Next() {
		sn = requireByNodeScenario(t, next)
		require.NotEmpty(t, sn.PotentialVictimsTasks())
		require.Subset(t, podNames(victimTasks), podNames(sn.PotentialVictimsTasks()))
	}
}

func TestNodeLocalGreedyRequeuesRecordedOverlap(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 3})
	victimJob, victimTasks := addGeneratorTestJob(t, ssn, 3, 1, "team-victim", "node-1", "node-1", "node-1")
	setGeneratorTestMinAvailable(victimJob, 1)
	recordedTasks, _ := podgroup_info.GetTasksToEvict(victimJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn)
	recordedJob := victimJob.CloneWithTasks(recordedTasks)
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")

	generator := NewNodeLocalGreedyGenerator(&SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		RecordedVictimsJobs:  []*podgroup_info.PodGroupInfo{recordedJob},
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, victimJob),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	sn := requireByNodeScenario(t, generator.Next())
	require.ElementsMatch(t, podNames(recordedTasks), podNames(sn.RecordedVictimsTasks()))
	require.Empty(t, sn.PotentialVictimsTasks())

	sn = requireByNodeScenario(t, generator.Next())
	require.NotEmpty(t, sn.PotentialVictimsTasks())
	require.Subset(t, podNames(victimTasks), podNames(sn.PotentialVictimsTasks()))
	for next := generator.Next(); next != nil; next = generator.Next() {
		sn = requireByNodeScenario(t, next)
		require.NotEmpty(t, sn.PotentialVictimsTasks())
		require.Subset(t, podNames(victimTasks), podNames(sn.PotentialVictimsTasks()))
	}
}

func TestScenarioGeneratorConstructorsRejectMalformedContext(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1})
	victimJob, _ := addGeneratorTestJob(t, ssn, 1, 1, "team-victim", "node-1")
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")

	valid := &SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, victimJob),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	}
	tests := []struct {
		name string
		ctx  framework.ScenarioGeneratorContext
	}{
		{name: "nil context", ctx: nil},
		{name: "wrong context type", ctx: emptyGeneratorContext{}},
		{name: "nil session", ctx: cloneSolveContext(valid, func(ctx *SolveContext) { ctx.Session = nil })},
		{name: "nil cluster info", ctx: cloneSolveContext(valid, func(ctx *SolveContext) { ctx.Session = &framework.Session{} })},
		{name: "nil nodes", ctx: cloneSolveContext(valid, func(ctx *SolveContext) {
			ctx.Session = newGeneratorTestSession(t, map[string]int{"node-1": 1})
			ctx.Session.ClusterInfo.Nodes = nil
		})},
		{name: "nil pod group infos", ctx: cloneSolveContext(valid, func(ctx *SolveContext) {
			ctx.Session = newGeneratorTestSession(t, map[string]int{"node-1": 1})
			ctx.Session.ClusterInfo.PodGroupInfos = nil
		})},
		{name: "nil pending job", ctx: cloneSolveContext(valid, func(ctx *SolveContext) { ctx.PartialPendingJob = nil })},
		{name: "nil feasible nodes", ctx: cloneSolveContext(valid, func(ctx *SolveContext) { ctx.FeasibleNodes = nil })},
		{name: "nil victim queue source", ctx: cloneSolveContext(valid, func(ctx *SolveContext) { ctx.GenerateVictimsQueue = nil })},
		{name: "fallback-only victim queue", ctx: cloneSolveContext(valid, func(ctx *SolveContext) {
			ctx.GenerateVictimsQueue = nil
			ctx.VictimsQueue = generatorTestVictimsQueue(ssn, victimJob)
		})},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Nil(t, NewNodeLocalGreedyGenerator(tt.ctx))
			require.Nil(t, multinodegang.NewMultiNodeGangGenerator(tt.ctx))
		})
	}
}

func TestMultiNodeGangPreservesWholeGangVictims(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 1, "node-2": 1})
	victimJob, victimTasks := addGeneratorTestJob(t, ssn, 2, 1, "team-victim", "node-1", "node-2")
	setGeneratorTestMinAvailable(victimJob, 2)
	pendingJob := addGeneratorTestPendingJob(t, ssn, 1, 10, "team-pending")

	generator := multinodegang.NewMultiNodeGangGenerator(&SolveContext{
		Session:              ssn,
		ActionType:           framework.Reclaim,
		PartialPendingJob:    pendingJob,
		GenerateVictimsQueue: generatorTestVictimsQueueFactory(ssn, victimJob),
		FeasibleNodes:        ssn.ClusterInfo.Nodes,
	})

	require.NotNil(t, generator)
	require.Equal(t, constants.GeneratorMultiNodeGang, generator.Name())

	sn := requireByNodeScenario(t, generator.Next())
	require.ElementsMatch(t, podNames(victimTasks), podNames(sn.PotentialVictimsTasks()))
	for _, task := range victimTasks {
		representative := sn.GetVictimJobRepresentativeById(task)
		require.NotNil(t, representative)
		require.Len(t, representative.GetAllPodsMap(), len(victimTasks))
	}
}

func newGeneratorTestSession(t *testing.T, nodeGPUs map[string]int) *framework.Session {
	t.Helper()

	defaultQueue := createQueue("default")
	defaultQueue.ParentQueue = ""

	return &framework.Session{
		ClusterInfo: &api.ClusterInfo{
			PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{},
			Queues: map[common_info.QueueID]*queue_info.QueueInfo{
				defaultQueue.UID: defaultQueue,
			},
			Nodes: newGeneratorTestNodes(t, nodeGPUs),
		},
	}
}

func newGeneratorTestNodes(t *testing.T, nodeGPUs map[string]int) map[string]*node_info.NodeInfo {
	t.Helper()

	resourceLists := make([]v1.ResourceList, 0, len(nodeGPUs))
	for _, gpus := range nodeGPUs {
		resourceLists = append(resourceLists, generatorTestNodeResources(gpus))
	}
	vectorMap := resource_info.BuildResourceVectorMap(resourceLists)

	nodes := map[string]*node_info.NodeInfo{}
	for name, gpus := range nodeGPUs {
		controller := gomock.NewController(t)
		nodePodAffinityInfo := pod_affinity.NewMockNodePodAffinityInfo(controller)
		nodePodAffinityInfo.EXPECT().AddPod(gomock.Any()).AnyTimes()
		nodePodAffinityInfo.EXPECT().RemovePod(gomock.Any()).AnyTimes()

		node := &v1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Status: v1.NodeStatus{
				Allocatable: generatorTestNodeResources(gpus),
				Capacity:    generatorTestNodeResources(gpus),
			},
		}
		nodes[name] = node_info.NewNodeInfo(node, nodePodAffinityInfo, vectorMap)
	}
	return nodes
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

func generatorTestNodeResources(gpus int) v1.ResourceList {
	return v1.ResourceList{
		resource_info.GPUResourceName: resource.MustParse(strconv.Itoa(gpus)),
		v1.ResourcePods:               resource.MustParse("100"),
	}
}

func createQueue(queueName string) *queue_info.QueueInfo {
	return queue_info.NewQueueInfo(&schedulingv2.Queue{
		ObjectMeta: metav1.ObjectMeta{
			Name: queueName,
		},
		Spec: schedulingv2.QueueSpec{
			ParentQueue: "default",
			Resources: &schedulingv2.QueueResources{
				GPU: schedulingv2.QueueResource{
					Quota: 1,
				},
			},
		},
	})
}

func createJobWithTasks(
	tasksPerJob int, jobID int, queueName string, tasksStatus v1.PodPhase, podResources []v1.ResourceRequirements,
) (*podgroup_info.PodGroupInfo, []*pod_info.PodInfo) {
	jobTasks := []*pod_info.PodInfo{}
	namespace := "kai-" + queueName
	jobName := fmt.Sprintf("job%d", jobID)
	jobUID := common_info.NewPodGroupID(namespace, jobName)

	for taskID := 0; taskID < tasksPerJob; taskID++ {
		taskNum := jobID*tasksPerJob + taskID
		jobTasks = append(jobTasks, pod_info.NewTaskInfo(
			buildPod(
				strconv.Itoa(taskNum),
				fmt.Sprintf("pod-%d", taskNum),
				namespace,
				jobName,
				tasksStatus,
				podResources,
			),
			resource_info.NewResourceVectorMap(),
		))
	}

	newJob := podgroup_info.NewPodGroupInfo(jobUID, jobTasks...)
	newJob.SetPodGroup(&schedulingv2alpha2.PodGroup{
		ObjectMeta: metav1.ObjectMeta{
			Name:      jobName,
			Namespace: namespace,
			UID:       types.UID(jobUID),
		},
		Spec: schedulingv2alpha2.PodGroupSpec{
			MinMember: ptr.To(int32(1)),
			Queue:     queueName,
		},
	})

	return newJob, jobTasks
}

func buildPod(
	uid, name, namespace, podGroupID string, status v1.PodPhase, resources []v1.ResourceRequirements,
) *v1.Pod {
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			UID:       types.UID(uid),
			Annotations: map[string]string{
				constants.PodGroupAnnotationForPod: podGroupID,
			},
		},
		Spec: v1.PodSpec{
			Containers: func() []v1.Container {
				var containers []v1.Container
				for _, r := range resources {
					containers = append(containers, v1.Container{
						Resources: r,
					})
				}
				return containers
			}(),
		},
		Status: v1.PodStatus{
			Phase: status,
		},
	}

	if status == v1.PodRunning {
		pod.Spec.NodeName = "node-1"
	}

	return pod
}

func requireOneGPU() v1.ResourceRequirements {
	return v1.ResourceRequirements{
		Requests: v1.ResourceList{
			resource_info.GPUResourceName: resource.MustParse("1"),
		},
	}
}

func requireGPUs(gpus int) v1.ResourceRequirements {
	return v1.ResourceRequirements{
		Requests: v1.ResourceList{
			resource_info.GPUResourceName: resource.MustParse(strconv.Itoa(gpus)),
		},
	}
}

func addGeneratorTestPendingJob(
	t *testing.T, ssn *framework.Session, tasksPerJob int, jobID int, queueName string,
) *podgroup_info.PodGroupInfo {
	t.Helper()

	return addGeneratorTestPendingJobRequesting(t, ssn, tasksPerJob, jobID, queueName, requireOneGPU())
}

func addGeneratorTestPendingJobRequesting(
	t *testing.T, ssn *framework.Session, tasksPerJob int, jobID int, queueName string,
	podResources v1.ResourceRequirements,
) *podgroup_info.PodGroupInfo {
	t.Helper()

	job, _ := createJobWithTasks(tasksPerJob, jobID, queueName, v1.PodPending, []v1.ResourceRequirements{podResources})
	addGeneratorTestQueue(ssn, queueName)
	ssn.ClusterInfo.PodGroupInfos[job.UID] = job
	return job
}

// addGeneratorTestReleasingJob adds a one-pod, one-GPU job whose pod is terminating on nodeName.
func addGeneratorTestReleasingJob(t *testing.T, ssn *framework.Session, jobID int, queueName, nodeName string) {
	t.Helper()

	job, tasks := createJobWithTasks(1, jobID, queueName, v1.PodRunning, []v1.ResourceRequirements{requireOneGPU()})
	addGeneratorTestQueue(ssn, queueName)
	ssn.ClusterInfo.PodGroupInfos[job.UID] = job
	tasks[0].Status = pod_status.Releasing
	tasks[0].NodeName = nodeName
	tasks[0].Pod.Spec.NodeName = nodeName
	require.NoError(t, ssn.ClusterInfo.Nodes[nodeName].AddTask(tasks[0]))
}

// drainPotentialVictimNames returns the sorted potential victim pod names of every scenario the generator emits.
func drainPotentialVictimNames(t *testing.T, generator framework.ScenarioGenerator) [][]string {
	t.Helper()

	var victimSets [][]string
	for next := generator.Next(); next != nil; next = generator.Next() {
		victimSets = append(victimSets, podNames(requireByNodeScenario(t, next).PotentialVictimsTasks()))
	}
	return victimSets
}

func addGeneratorTestJob(
	t *testing.T, ssn *framework.Session, tasksPerJob int, jobID int, queueName string, nodeNames ...string,
) (*podgroup_info.PodGroupInfo, []*pod_info.PodInfo) {
	t.Helper()

	job, tasks := createJobWithTasks(tasksPerJob, jobID, queueName, v1.PodRunning, []v1.ResourceRequirements{requireOneGPU()})
	addGeneratorTestQueue(ssn, queueName)
	ssn.ClusterInfo.PodGroupInfos[job.UID] = job

	for index, task := range tasks {
		nodeName := nodeNames[index%len(nodeNames)]
		task.NodeName = nodeName
		task.Pod.Spec.NodeName = nodeName
		require.NoError(t, ssn.ClusterInfo.Nodes[nodeName].AddTask(task))
	}
	return job, tasks
}

func addGeneratorTestQueue(ssn *framework.Session, queueName string) {
	queue := createQueue(queueName)
	ssn.ClusterInfo.Queues[queue.UID] = queue
}

func setGeneratorTestMinAvailable(job *podgroup_info.PodGroupInfo, minAvailable int) {
	for _, podSet := range job.GetAllPodSets() {
		podSet.SetMinAvailable(int32(minAvailable))
	}
	job.PodGroup.Spec.MinMember = ptr.To(int32(minAvailable))
}

func generatorTestVictimsQueue(
	ssn *framework.Session, jobs ...*podgroup_info.PodGroupInfo,
) *utils.JobsOrderByQueues {
	victimsQueue := utils.NewJobsOrderByQueues(ssn, utils.JobsOrderInitOptions{
		VictimQueue:       true,
		MaxJobsQueueDepth: scheduler_util.QueueCapacityInfinite,
	})
	for _, job := range jobs {
		victimsQueue.PushJob(job)
	}
	return &victimsQueue
}

func generatorTestVictimsQueueFactory(
	ssn *framework.Session, jobs ...*podgroup_info.PodGroupInfo,
) GenerateVictimsQueue {
	return func() *utils.JobsOrderByQueues {
		return generatorTestVictimsQueue(ssn, jobs...)
	}
}

func cloneSolveContext(ctx *SolveContext, mutate func(*SolveContext)) *SolveContext {
	clone := *ctx
	mutate(&clone)
	return &clone
}

type emptyGeneratorContext struct{}

func (emptyGeneratorContext) Action() framework.ActionType {
	return framework.Reclaim
}

func requireByNodeScenario(t *testing.T, scenarioInfo api.ScenarioInfo) *scenario.ByNodeScenario {
	t.Helper()

	sn, ok := scenarioInfo.(*scenario.ByNodeScenario)
	require.True(t, ok)
	require.NotNil(t, sn)
	return sn
}

func podNames(tasks []*pod_info.PodInfo) []string {
	names := make([]string, 0, len(tasks))
	for _, task := range tasks {
		names = append(names, task.Name)
	}
	sort.Strings(names)
	return names
}

func podNamesFromMap(tasks pod_info.PodsMap) []string {
	names := make([]string, 0, len(tasks))
	for _, task := range tasks {
		names = append(names, task.Name)
	}
	sort.Strings(names)
	return names
}
