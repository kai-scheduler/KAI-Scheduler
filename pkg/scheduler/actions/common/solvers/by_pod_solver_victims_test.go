// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_affinity"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/queue_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

// An extended resource that GPU jobs never request, like Koordinator's batch-cpu.
const batchCPUResource v1.ResourceName = "kubernetes.io/batch-cpu"

// node-1 has one GPU, used by a GPU job, and a pod that requests only batch-cpu. A pending one-GPU job fits once the
// GPU job is evicted, so the batch-cpu pod must not be a victim, whether or not it could be placed again.
func TestSolveEvictsOnlyTheVictimsThePreemptorNeeds(t *testing.T) {
	tests := []struct {
		name string
		// batchCPUAllocatable below the batch pod's request of 1000 is an over-committed node: Koordinator lowers
		// batch-cpu allocatable when production pods use more CPU, below what running batch pods already request.
		batchCPUAllocatable string
		// rejectBatchPlacement makes the batch pod fail placement in the simulation, as a full node or queue would.
		rejectBatchPlacement bool
		allowConsolidation   bool
	}{
		{name: "batch-cpu over-committed", batchCPUAllocatable: "500"},
		{name: "batch-cpu over-committed, consolidation allowed", batchCPUAllocatable: "500", allowConsolidation: true},
		{name: "batch pod cannot be placed again", batchCPUAllocatable: "8000", rejectBatchPlacement: true},
		{name: "batch pod is placed again", batchCPUAllocatable: "8000"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newUnneededVictimFixture(t, test.batchCPUAllocatable)
			if test.rejectBatchPlacement {
				fixture.ssn.AddPredicateFn(rejectJob(fixture.batchVictim.Job))
			}
			solver := newByPodSolver(map[string]*node_info.NodeInfo{}, nil, test.allowConsolidation, framework.Reclaim)

			result := solver.solve(fixture.ssn, fixture.scenario)

			require.True(t, result.solved)
			require.Equal(t, []string{fixture.gpuVictim.Name}, victimNames(result.victimsTasks))
			require.Len(t, result.victimJobs, 1)
			require.Equal(t, fixture.gpuVictim.Job, result.victimJobs[0].UID)
			require.Equal(t, pod_status.Running, fixture.batchVictim.Status)
			result.statement.Discard()
		})
	}
}

// The validator judges the victims that are evicted, not the ones that were dropped.
func TestSolveValidatesTheReducedVictimSet(t *testing.T) {
	fixture := newUnneededVictimFixture(t, "500")
	var lastValidated []common_info.PodGroupID
	validator := func(s api.ScenarioInfo) bool {
		lastValidated = nil
		for id := range s.GetVictims() {
			lastValidated = append(lastValidated, id)
		}
		return true
	}
	solver := newByPodSolver(map[string]*node_info.NodeInfo{}, validator, false, framework.Reclaim)

	result := solver.solve(fixture.ssn, fixture.scenario)

	require.True(t, result.solved)
	require.Equal(t, []common_info.PodGroupID{fixture.gpuVictim.Job}, lastValidated)
	result.statement.Discard()
}

// When the validator rejects the reduced victim set, the full set that it accepted is used.
func TestSolveKeepsTheFullVictimSetWhenTheValidatorRejectsTheReducedOne(t *testing.T) {
	fixture := newUnneededVictimFixture(t, "500")
	validator := func(s api.ScenarioInfo) bool { return len(s.GetVictims()) == 2 }
	solver := newByPodSolver(map[string]*node_info.NodeInfo{}, validator, false, framework.Reclaim)

	result := solver.solve(fixture.ssn, fixture.scenario)

	require.True(t, result.solved)
	require.ElementsMatch(t,
		[]string{fixture.gpuVictim.Name, fixture.batchVictim.Name}, victimNames(result.victimsTasks))
	result.statement.Discard()
}

// The batch pod stays a victim when the preemptor cannot run beside it, as with pod anti-affinity.
func TestSolveKeepsANonOverlappingVictimThePreemptorNeeds(t *testing.T) {
	fixture := newUnneededVictimFixture(t, "500")
	preemptor := fixture.scenario.GetPreemptor()
	batchVictim := fixture.batchVictim
	fixture.ssn.AddPredicateFn(func(task *pod_info.PodInfo, job *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
		if job.UID != preemptor.UID {
			return nil
		}
		if pod, found := node.PodInfos[pod_info.PodKey(batchVictim.Pod)]; found && pod.Status != pod_status.Releasing {
			return fmt.Errorf("pod %s repels the preemptor", batchVictim.Name)
		}
		return nil
	})
	solver := newByPodSolver(map[string]*node_info.NodeInfo{}, nil, false, framework.Reclaim)

	result := solver.solve(fixture.ssn, fixture.scenario)

	require.True(t, result.solved)
	require.ElementsMatch(t,
		[]string{fixture.gpuVictim.Name, fixture.batchVictim.Name}, victimNames(result.victimsTasks))
	result.statement.Discard()
}

// No extra simulation is run once the search budget is spent: the victims of the first simulation are kept.
func TestSolveKeepsTheSimulatedVictimsWhenTheBudgetIsExhausted(t *testing.T) {
	fixture := newUnneededVictimFixture(t, "500")
	solver := newByPodSolver(map[string]*node_info.NodeInfo{}, nil, false, framework.Reclaim)
	solver.budgetExhausted = func() bool { return true }

	result := solver.solve(fixture.ssn, fixture.scenario)

	require.True(t, result.solved)
	require.ElementsMatch(t,
		[]string{fixture.gpuVictim.Name, fixture.batchVictim.Name}, victimNames(result.victimsTasks))
	result.statement.Discard()
}

func rejectJob(jobID common_info.PodGroupID) func(*pod_info.PodInfo, *podgroup_info.PodGroupInfo, *node_info.NodeInfo) error {
	return func(_ *pod_info.PodInfo, job *podgroup_info.PodGroupInfo, _ *node_info.NodeInfo) error {
		if job.UID == jobID {
			return fmt.Errorf("job %s cannot be placed", jobID)
		}
		return nil
	}
}

func victimNames(tasks []*pod_info.PodInfo) []string {
	names := make([]string, 0, len(tasks))
	for _, task := range tasks {
		names = append(names, task.Name)
	}
	return names
}

type unneededVictimFixture struct {
	ssn         *framework.Session
	scenario    *scenario.ByNodeScenario
	gpuVictim   *pod_info.PodInfo
	batchVictim *pod_info.PodInfo
}

// newUnneededVictimFixture builds node-1 with one GPU, running a one-GPU job and a pod that requests only 1000
// batch-cpu, and a pending one-GPU job. Both running pods are potential victims, the batch pod first, as the scenario
// builder adds the lowest-priority victim first.
//
// The test session has no job-order plugin, so jobs are placed in queue-name order. The queue names put the preemptor
// first, as priority order does in a real session.
func newUnneededVictimFixture(t *testing.T, batchCPUAllocatable string) *unneededVictimFixture {
	t.Helper()

	nodeResources := v1.ResourceList{
		resource_info.GPUResourceName: resource.MustParse("1"),
		v1.ResourceCPU:                resource.MustParse("8"),
		v1.ResourceMemory:             resource.MustParse("32Gi"),
		v1.ResourcePods:               resource.MustParse("100"),
		batchCPUResource:              resource.MustParse(batchCPUAllocatable),
	}
	vectorMap := resource_info.BuildResourceVectorMap([]v1.ResourceList{nodeResources})

	controller := gomock.NewController(t)
	nodePodAffinityInfo := pod_affinity.NewMockNodePodAffinityInfo(controller)
	nodePodAffinityInfo.EXPECT().AddPod(gomock.Any()).AnyTimes()
	nodePodAffinityInfo.EXPECT().RemovePod(gomock.Any()).AnyTimes()
	node := node_info.NewNodeInfo(&v1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node-1"},
		Status:     v1.NodeStatus{Allocatable: nodeResources, Capacity: nodeResources},
	}, nodePodAffinityInfo, vectorMap)

	defaultQueue := createQueue("default")
	defaultQueue.ParentQueue = ""
	ssn := &framework.Session{
		ClusterInfo: &api.ClusterInfo{
			PodGroupInfos:     map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{},
			Queues:            map[common_info.QueueID]*queue_info.QueueInfo{defaultQueue.UID: defaultQueue},
			Nodes:             map[string]*node_info.NodeInfo{"node-1": node},
			ResourceVectorMap: vectorMap,
		},
	}
	require.NoError(t, ssn.InitNodeScoringPool())

	gpuRequest := v1.ResourceRequirements{Requests: v1.ResourceList{
		resource_info.GPUResourceName: resource.MustParse("1"),
		v1.ResourceCPU:                resource.MustParse("1"),
		v1.ResourceMemory:             resource.MustParse("1Gi"),
	}}
	batchRequest := v1.ResourceRequirements{Requests: v1.ResourceList{
		batchCPUResource: resource.MustParse("1000"),
	}}

	pendingTask := addVictimTestJob(t, ssn, vectorMap, 10, "q1-pending", v1.PodPending, gpuRequest)
	gpuVictim := addVictimTestJob(t, ssn, vectorMap, 20, "q2-gpu", v1.PodRunning, gpuRequest)
	batchVictim := addVictimTestJob(t, ssn, vectorMap, 30, "q3-batch", v1.PodRunning, batchRequest)
	pendingJob := ssn.ClusterInfo.PodGroupInfos[pendingTask.Job]

	pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.SimulatedTaskAllocation)
	sn := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, []*pod_info.PodInfo{batchVictim, gpuVictim}, nil)
	return &unneededVictimFixture{ssn: ssn, scenario: sn, gpuVictim: gpuVictim, batchVictim: batchVictim}
}

func addVictimTestJob(
	t *testing.T, ssn *framework.Session, vectorMap *resource_info.ResourceVectorMap, jobID int, queueName string,
	phase v1.PodPhase, request v1.ResourceRequirements,
) *pod_info.PodInfo {
	t.Helper()

	template, templateTasks := createJobWithTasks(1, jobID, queueName, phase, []v1.ResourceRequirements{request})
	task := pod_info.NewTaskInfo(templateTasks[0].Pod, vectorMap)
	job := podgroup_info.NewPodGroupInfoWithVectorMap(template.UID, vectorMap, task)
	job.SetPodGroup(template.PodGroup)
	addGeneratorTestQueue(ssn, queueName)
	ssn.ClusterInfo.PodGroupInfos[job.UID] = job
	if phase == v1.PodRunning {
		require.NoError(t, ssn.ClusterInfo.Nodes[task.NodeName].AddTask(task))
	}
	return task
}

func TestSharesRequestedResources(t *testing.T) {
	vectorMap := resource_info.BuildResourceVectorMap([]v1.ResourceList{{batchCPUResource: resource.MustParse("1")}})
	newTask := func(requests v1.ResourceList, claims ...v1.PodResourceClaim) *pod_info.PodInfo {
		pod := buildPod("uid", "pod", "ns", "job", v1.PodPending, []v1.ResourceRequirements{{Requests: requests}})
		pod.Spec.ResourceClaims = claims
		return pod_info.NewTaskInfo(pod, vectorMap)
	}
	gpu := v1.ResourceList{resource_info.GPUResourceName: resource.MustParse("1")}
	gpuAndCPU := v1.ResourceList{
		resource_info.GPUResourceName: resource.MustParse("1"), v1.ResourceCPU: resource.MustParse("1"),
	}
	cpu := v1.ResourceList{v1.ResourceCPU: resource.MustParse("1")}
	batchCPU := v1.ResourceList{batchCPUResource: resource.MustParse("1000")}
	claim := v1.PodResourceClaim{Name: "gpu"}

	tests := []struct {
		name      string
		victim    *pod_info.PodInfo
		preemptor *pod_info.PodInfo
		want      bool
	}{
		{name: "both request GPUs", victim: newTask(gpu), preemptor: newTask(gpuAndCPU), want: true},
		{name: "both request CPU", victim: newTask(cpu), preemptor: newTask(gpuAndCPU), want: true},
		{name: "victim requests only batch-cpu", victim: newTask(batchCPU), preemptor: newTask(gpuAndCPU), want: false},
		{name: "both request batch-cpu", victim: newTask(batchCPU), preemptor: newTask(batchCPU), want: true},
		{name: "victim requests only CPU, preemptor only GPUs", victim: newTask(cpu), preemptor: newTask(gpu), want: false},
		{name: "both have resource claims", victim: newTask(nil, claim), preemptor: newTask(nil, claim), want: true},
		{name: "only the victim has a resource claim", victim: newTask(nil, claim), preemptor: newTask(gpu), want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, sharesRequestedResources(test.victim, []*pod_info.PodInfo{test.preemptor}))
		})
	}
}
