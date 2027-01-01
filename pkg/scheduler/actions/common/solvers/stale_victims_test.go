// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"testing"

	"golang.org/x/exp/maps"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

func newStaleTestTask(name, node string) *pod_info.PodInfo {
	pod := buildPod(name, name, "n1", "elastic", v1.PodRunning, nil)
	pod.Spec.NodeName = node
	return pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap())
}

func newStaleTestSession(job *podgroup_info.PodGroupInfo) *framework.Session {
	return &framework.Session{ClusterInfo: &api.ClusterInfo{
		PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{job.UID: job},
	}}
}

func newStaleTestScenario(
	ssn *framework.Session, recorded []*podgroup_info.PodGroupInfo, batches ...[]*pod_info.PodInfo,
) *scenario.ByNodeScenario {
	sn := scenario.NewByNodeScenario(ssn, podgroup_info.NewPodGroupInfo("pending"), nil, nil, recorded)
	for _, batch := range batches {
		sn.AddPotentialVictimsTasks(batch)
	}
	return sn
}

func potentialVictimNames(sn *scenario.ByNodeScenario) []string {
	var names []string
	for _, task := range sn.PotentialVictimsTasks() {
		names = append(names, task.Name)
	}
	return names
}

func TestAddVictimsLeftStale_CoreTakesSurplusElsewhere(t *testing.T) {
	surplus := newStaleTestTask("surplus-node2", "node2")
	coreA := newStaleTestTask("core-node1-a", "node1")
	coreB := newStaleTestTask("core-node1-b", "node1")
	job := podgroup_info.NewPodGroupInfo("n1/elastic", surplus, coreA, coreB)
	job.GetAllPodSets()[podgroup_info.DefaultSubGroup].SetMinAvailable(2)
	ssn := newStaleTestSession(job)

	sn := newStaleTestScenario(ssn, nil, []*pod_info.PodInfo{coreA, coreB})
	addVictimsLeftStale(ssn, sn)
	require.ElementsMatch(t, []string{"core-node1-a", "core-node1-b", "surplus-node2"}, potentialVictimNames(sn))

	sn = newStaleTestScenario(ssn, nil, []*pod_info.PodInfo{surplus})
	addVictimsLeftStale(ssn, sn)
	require.ElementsMatch(t, []string{"surplus-node2"}, potentialVictimNames(sn))
}

func TestAddVictimsLeftStale_CoreKeepsSurplusThatStillMeetsMin(t *testing.T) {
	surplus := newStaleTestTask("surplus-node2", "node2")
	core := newStaleTestTask("core-node1", "node1")
	job := podgroup_info.NewPodGroupInfo("n1/elastic", surplus, core)
	ssn := newStaleTestSession(job)

	sn := newStaleTestScenario(ssn, nil, []*pod_info.PodInfo{core})
	addVictimsLeftStale(ssn, sn)
	require.ElementsMatch(t, []string{"core-node1"}, potentialVictimNames(sn))
}

func TestAddVictimsLeftStale_OptionalSubGroupNotAdded(t *testing.T) {
	root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	root.SetMinSubGroup(ptr.To(int32(1)))
	root.AddPodSet(subgroup_info.NewPodSet("a", 1, nil))
	b := subgroup_info.NewSubGroupSet("b", nil)
	b.SetMinSubGroup(ptr.To(int32(0)))
	b.AddPodSet(subgroup_info.NewPodSet("b1", 1, nil))
	b.AddPodSet(subgroup_info.NewPodSet("b2", 1, nil))
	root.AddSubGroup(b)
	job := podgroup_info.NewPodGroupInfo("n1/elastic")
	job.RootSubGroupSet = root
	job.PodSets = root.GetDescendantPodSets()
	newTask := func(name, subGroup, node string) *pod_info.PodInfo {
		task := newStaleTestTask(name, node)
		task.SubGroupName = subGroup
		job.AddTaskInfo(task)
		return task
	}
	newTask("a-node3", "a", "node3")
	newTask("b1-node2", "b1", "node2")
	b2 := newTask("b2-node1", "b2", "node1")
	ssn := newStaleTestSession(job)

	sn := newStaleTestScenario(ssn, nil, []*pod_info.PodInfo{b2})
	addVictimsLeftStale(ssn, sn)
	require.ElementsMatch(t, []string{"b2-node1"}, potentialVictimNames(sn))
}

func TestAddVictimsLeftStale_RecordedVictimsNotAddedAgain(t *testing.T) {
	recordedSurplus := newStaleTestTask("surplus-node2", "node2")
	coreA := newStaleTestTask("core-node1-a", "node1")
	coreB := newStaleTestTask("core-node1-b", "node1")
	other := newStaleTestTask("core-node3", "node3")
	job := podgroup_info.NewPodGroupInfo("n1/elastic", recordedSurplus, coreA, coreB, other)
	job.GetAllPodSets()[podgroup_info.DefaultSubGroup].SetMinAvailable(2)
	ssn := newStaleTestSession(job)
	recorded := []*podgroup_info.PodGroupInfo{job.CloneWithTasks([]*pod_info.PodInfo{recordedSurplus})}

	sn := newStaleTestScenario(ssn, recorded, []*pod_info.PodInfo{coreA, coreB})
	addVictimsLeftStale(ssn, sn)
	require.ElementsMatch(t, []string{"core-node1-a", "core-node1-b", "core-node3"}, potentialVictimNames(sn))
}

func TestAddVictimsLeftStale_OnlyRecordedVictims(t *testing.T) {
	coreA := newStaleTestTask("core-node1-a", "node1")
	coreB := newStaleTestTask("core-node1-b", "node1")
	other := newStaleTestTask("core-node2", "node2")
	job := podgroup_info.NewPodGroupInfo("n1/elastic", coreA, coreB, other)
	job.GetAllPodSets()[podgroup_info.DefaultSubGroup].SetMinAvailable(2)
	ssn := newStaleTestSession(job)
	recorded := []*podgroup_info.PodGroupInfo{job.CloneWithTasks([]*pod_info.PodInfo{coreA, coreB})}

	sn := newStaleTestScenario(ssn, recorded)
	addVictimsLeftStale(ssn, sn)
	require.ElementsMatch(t, []string{"core-node2"}, potentialVictimNames(sn))
}

// MultiNodeGang picks victim batches by node too, so its sub-scenarios get the same check.
func TestAddVictimsLeftStale_MultiNodeGangSubScenario(t *testing.T) {
	ssn, sub, _ := newMultiNodeGangCoreOnlySubScenario(t)
	require.ElementsMatch(t, []string{"pod-60", "pod-61"}, potentialVictimNames(sub))

	addVictimsLeftStale(ssn, sub)
	require.ElementsMatch(t, []string{"pod-60", "pod-61", "pod-62"}, potentialVictimNames(sub))
}

// Preempt and reclaim grow the core-only scenario to the whole job before the fingerprint, so the whole-job
// scenario after it is a duplicate. Consolidation moves victims, so it grows nothing and simulates both.
func TestJobSolverAddsVictimsLeftStaleForPreemptAndReclaimOnly(t *testing.T) {
	whole := []string{"pod-60", "pod-61", "pod-62"}
	for action, want := range map[framework.ActionType][][]string{
		framework.Reclaim:       {whole},
		framework.Preempt:       {whole},
		framework.Consolidation: {{"pod-60", "pod-61"}, whole},
	} {
		t.Run(string(action), func(t *testing.T) {
			ssn, coreOnly, job := newMultiNodeGangCoreOnlySubScenario(t)
			require.NoError(t, ssn.InitNodeScoringPool())
			wholeJob := coreOnly.NewSubScenario()
			wholeJob.AddPotentialVictimsTasks(maps.Values(job.GetAllPodsMap()))
			ssn.AddScenarioGenerator("stale-test", portfolioTestFactory(&portfolioTestGenerator{
				name: "stale-test", scenarios: []api.ScenarioInfo{coreOnly, wholeJob},
			}))
			var seen [][]string
			validator := func(sn api.ScenarioInfo) bool {
				var names []string
				for _, task := range sn.GetVictims()[job.UID].Tasks {
					names = append(names, task.Name)
				}
				seen = append(seen, names)
				return false
			}
			solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), validator,
				generatorTestVictimsQueueFactory(ssn, job), action, nil)

			solved, _, _, _ := solver.SolveWithResult(ssn, coreOnly.GetPreemptor())

			require.False(t, solved)
			require.Len(t, seen, len(want))
			for i := range want {
				require.ElementsMatch(t, want[i], seen[i])
			}
		})
	}
}

// newMultiNodeGangCoreOnlySubScenario returns the first sub-scenario MultiNodeGang's emitter builds for an elastic
// job (minAvailable 2) whose core is on node-1 and surplus on node-2. A 2-GPU preemptor only fits node-1, so the
// sub-scenario takes the core and leaves the surplus.
func newMultiNodeGangCoreOnlySubScenario(
	t *testing.T,
) (*framework.Session, *scenario.ByNodeScenario, *podgroup_info.PodGroupInfo) {
	t.Helper()
	ssn := newGeneratorTestSession(t, map[string]int{"node-1": 2, "node-2": 1})
	job, tasks := addGeneratorTestJob(t, ssn, 3, 20, "team-victim", "node-1", "node-1", "node-2")
	setGeneratorTestMinAvailable(job, 2)

	twoGPUs := v1.ResourceRequirements{Requests: v1.ResourceList{
		resource_info.GPUResourceName: resource.MustParse("2"),
	}}
	pendingJob, _ := createJobWithTasks(1, 10, "team-pending", v1.PodPending, []v1.ResourceRequirements{twoGPUs})
	addGeneratorTestQueue(ssn, "team-pending")
	ssn.ClusterInfo.PodGroupInfos[pendingJob.UID] = pendingJob
	pendingTasks := podgroup_info.GetTasksToAllocate(pendingJob, ssn.SubGroupOrderFn, ssn.TaskOrderFn,
		podgroup_info.SimulatedTaskAllocation)

	base := scenario.NewByNodeScenario(ssn, pendingJob, pendingTasks, nil, nil)
	base.AddPotentialVictimsTasks([]*pod_info.PodInfo{tasks[2]})
	base.AddPotentialVictimsTasks([]*pod_info.PodInfo{tasks[0], tasks[1]})
	sub := newSubScenarioEmitter(ssn, base, map[string]*node_info.NodeInfo{}).next()
	require.NotNil(t, sub)
	return ssn, sub, job
}
