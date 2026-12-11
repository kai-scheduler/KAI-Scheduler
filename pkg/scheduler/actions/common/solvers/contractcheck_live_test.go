// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/contractcheck"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/solver_comparison"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

// These bounded fixtures exercise the real JobSolver and registered default
// NodeLocalGreedy/MultiNodeGang generators. They do not instrument every existing
// action table. Both implementations are injectable at the SolveWithResult seam.
func TestContractComparisonLiveJobSolver(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	for _, test := range []struct {
		name                          string
		pods, nodes                   int
		victims, reject, insufficient bool
	}{
		{name: "idle single", pods: 1, nodes: 1},
		{name: "single reclaim", pods: 1, nodes: 1, victims: true},
		{name: "gang reclaim", pods: 2, nodes: 2, victims: true},
		{name: "validator rejection", pods: 2, nodes: 2, victims: true, reject: true},
		{name: "insufficient capacity", pods: 2, nodes: 1, insufficient: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			build := func() *framework.Session {
				pending := &jobs_fake.TestJobBasic{Name: "pending", QueueName: "pending-q", RequiredGPUsPerTask: 1, Priority: 100}
				topology := test_utils.TestTopologyBasic{Nodes: map[string]nodes_fake.TestNodeBasic{}, Queues: []test_utils.TestQueueBasic{{Name: "pending-q", DeservedGPUs: float64(test.pods)}, {Name: "victim-q", DeservedGPUs: 0.1}}}
				for i := 0; i < test.pods; i++ {
					pending.Tasks = append(pending.Tasks, &tasks_fake.TestTaskBasic{State: pod_status.Pending})
				}
				topology.Jobs = append(topology.Jobs, pending)
				for i := 0; i < test.nodes; i++ {
					node := fmt.Sprintf("node-%d", i)
					topology.Nodes[node] = nodes_fake.TestNodeBasic{GPUs: 1}
					if test.victims {
						topology.Jobs = append(topology.Jobs, &jobs_fake.TestJobBasic{Name: fmt.Sprintf("victim-%d", i), Preemptibility: enginev2alpha2.Preemptible, QueueName: "victim-q", RequiredGPUsPerTask: 1, Priority: 100, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: node}}})
					}
				}
				return test_utils.BuildSession(topology, gomock.NewController(t))
			}
			initialSession := build()
			pending := findPending(initialSession)
			problem := contractcheck.ComparisonCase{Initial: captureTasks(initialSession), PendingJobUID: string(pending.UID), Mode: contractcheck.Admission}
			for _, task := range pending.GetAllPodsMap() {
				problem.RequiredTasks = append(problem.RequiredTasks, string(task.UID))
			}
			sort.Strings(problem.RequiredTasks)
			queue := liveVictimQueue(initialSession, pending)
			problem.VictimBatches = liveVictimBatches(queue)
			for !queue.IsEmpty() {
				problem.VictimOrder = append(problem.VictimOrder, string(queue.PopNextJob().UID))
			}
			scalar := liveScalarProblem(initialSession, problem)
			type implementation func(*framework.Session, *podgroup_info.PodGroupInfo, solvers.SolutionValidator) (bool, *framework.Statement)
			makeImplementation := func(frozen bool) implementation {
				return func(ssn *framework.Session, job *podgroup_info.PodGroupInfo, validator solvers.SolutionValidator) (bool, *framework.Statement) {
					var nodes []*node_info.NodeInfo
					for _, node := range ssn.ClusterInfo.Nodes {
						nodes = append(nodes, node)
					}
					queue := func() *utils.JobsOrderByQueues { return liveVictimQueue(ssn, job) }
					ssn.OnJobSolutionStart()
					if frozen {
						solver_comparison.UseBaselineGenerators(ssn)
						solved, statement, _, _ := solvers.NewBaselineJobsSolver(nodes, validator, queue, framework.Reclaim, nil).SolveWithResult(ssn, job)
						return solved, statement
					}
					solved, statement, _, _ := solvers.NewJobsSolver(nodes, validator, queue, framework.Reclaim, nil).SolveWithResult(ssn, job)
					return solved, statement
				}
			}
			baseline, current := makeImplementation(true), makeImplementation(false)
			runner := func(impl implementation) contractcheck.Runner {
				return func(start contractcheck.Snapshot) (contractcheck.Outcome, error) {
					ssn := build()
					job := findPending(ssn)
					if !reflect.DeepEqual(start, captureTasks(ssn)) {
						return contractcheck.Outcome{}, fmt.Errorf("fixture rebuild differs from common starting snapshot")
					}
					before := captureTasks(ssn)
					reconstructed, err := solver_comparison.BeginJob(ssn, job)
					if err != nil {
						return contractcheck.Outcome{}, err
					}
					retained := ssn.ReclaimScenarioValidatorFn
					validator := func(sn api.ScenarioInfo) bool { return !test.reject && retained(sn) }
					solved, statement := impl(ssn, job, validator)
					if statement != nil {
						defer statement.Discard()
					}
					out := contractcheck.Outcome{Solved: solved, LiveStatement: statement != nil, PolicyAccepted: reconstructed.ValidateFinal(validator) == nil, Final: captureTasks(ssn)}
					out.Evicted = capturedEvictions(before, out.Final)
					if solved && !job.IsGangSatisfied() {
						return out, fmt.Errorf("original gang not satisfied")
					}
					if statement != nil {
						statement.Discard()
					}
					if !reflect.DeepEqual(before, captureTasks(ssn)) {
						return out, fmt.Errorf("discard/rejection leaked projected task state")
					}
					return out, nil
				}
			}
			validate := func(_ contractcheck.Snapshot, out contractcheck.Outcome) error {
				certificate := contractcheck.Candidate{Solved: out.Solved, Victims: out.Evicted}
				for _, task := range out.Final.Tasks {
					if task.JobUID == problem.PendingJobUID && task.Location.Node != "" {
						certificate.Placements = append(certificate.Placements, contractcheck.Placement{Task: task.UID, Node: task.Location.Node})
					}
				}
				return contractcheck.Check(scalar, certificate)
			}
			result, err := contractcheck.RunPaired(problem, runner(baseline), runner(current), validate)
			require.NoError(t, err)
			require.Equal(t, test.victims && !test.reject && !test.insufficient, result.CoverageRequired)
			require.Equal(t, 0, result.CandidateScore.Compare(result.BaselineScore))
			if result.CoverageRequired {
				bypass := func(ssn *framework.Session, job *podgroup_info.PodGroupInfo, _ solvers.SolutionValidator) (bool, *framework.Statement) {
					return current(ssn, job, nil)
				}
				_, err = contractcheck.RunPaired(problem, runner(baseline), runner(bypass), validate)
				require.NoError(t, err, "independent final validation accepts valid effects without callback evidence")
			}
		})
	}
}

func liveVictimQueue(ssn *framework.Session, pending *podgroup_info.PodGroupInfo) *utils.JobsOrderByQueues {
	return utils.GetVictimsQueue(ssn, func(job *podgroup_info.PodGroupInfo) bool { return job.UID != pending.UID })
}
func findPending(ssn *framework.Session) *podgroup_info.PodGroupInfo {
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		if job.Name == "pending" {
			return job
		}
	}
	panic("missing pending job")
}
func captureTasks(ssn *framework.Session) contractcheck.Snapshot {
	snapshot := contractcheck.Snapshot{}
	nodes := map[string]any{}
	for name, node := range ssn.ClusterInfo.Nodes {
		nodes[name] = map[string]any{"node": node.Node, "allocatable": node.AllocatableVector, "idle": node.IdleVector, "used": node.UsedVector, "releasing": node.ReleasingVector}
	}
	payload, err := json.Marshal(map[string]any{"config": ssn.Config, "nodes": nodes})
	if err != nil {
		panic(err)
	}
	snapshot.Payload = payload
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		for _, task := range job.GetAllPodsMap() {
			state := contractcheck.TaskState{UID: string(task.UID), JobUID: string(job.UID), Status: fmt.Sprint(int(task.Status))}
			// Releasing resources remain occupied now; the certificate checks eventual
			// capacity AFTER actual victims depart, consistent with pipelined placement.
			if pod_status.IsActiveAllocatedStatus(task.Status) {
				state.Location.Node = task.NodeName
				state.Running = task.Status != pod_status.Pipelined
				state.Active = true
				for _, group := range task.FractionalGpuGroups {
					state.Location.Devices = append(state.Location.Devices, group.ID)
				}
				for _, zone := range task.NUMAPlacement.ZoneIndices() {
					state.Location.NUMA = append(state.Location.NUMA, fmt.Sprint(zone))
				}
			}
			snapshot.Tasks = append(snapshot.Tasks, state)
		}
	}
	sort.Slice(snapshot.Tasks, func(i, j int) bool { return snapshot.Tasks[i].UID < snapshot.Tasks[j].UID })
	return snapshot
}
func liveScalarProblem(ssn *framework.Session, comparison contractcheck.ComparisonCase) contractcheck.Problem {
	p := contractcheck.Problem{PendingGroup: comparison.PendingJobUID, RequiredTasks: comparison.RequiredTasks}
	var nodes []string
	for name := range ssn.ClusterInfo.Nodes {
		nodes = append(nodes, name)
		p.Nodes = append(p.Nodes, contractcheck.Node{ID: name, Capacity: contractcheck.Resources{"gpu": 1}})
	}
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		p.Groups = append(p.Groups, contractcheck.Group{ID: string(job.UID), MinActive: len(job.GetAllPodsMap())})
		for _, task := range job.GetAllPodsMap() {
			p.Tasks = append(p.Tasks, contractcheck.Task{ID: string(task.UID), Group: string(job.UID), Node: task.NodeName, Demand: contractcheck.Resources{"gpu": 1}, EligibleNodes: nodes, Evictable: job.UID != common_info.PodGroupID(comparison.PendingJobUID)})
		}
	}
	return p
}

// Deferred resize callers consume the statement rather than JobSolver's ordinary
// admission progress boolean. Preserve and expose that existing distinction.
func TestContractComparisonLiveDeferredResize(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	build := func() *framework.Session {
		topology := test_utils.TestTopologyBasic{DeferredResizePreemption: true,
			Nodes:  map[string]nodes_fake.TestNodeBasic{"node-0": {CPUMillis: 4}},
			Queues: []test_utils.TestQueueBasic{{Name: "pending-q", DeservedCPUs: test_utils.CreateFloat64Pointer(3000), DeservedMemory: test_utils.CreateFloat64Pointer(100000)}, {Name: "victim-q", DeservedCPUs: test_utils.CreateFloat64Pointer(1000), DeservedMemory: test_utils.CreateFloat64Pointer(100000)}},
			Jobs: []*jobs_fake.TestJobBasic{
				{Name: "pending", QueueName: "pending-q", RequiredCPUsPerTask: 3, Priority: 100, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node-0", ResizeStatus: &tasks_fake.TestResizeStatus{ActualCPUs: 1, Deferred: true}}}},
				{Name: "victim", Preemptibility: enginev2alpha2.Preemptible, QueueName: "victim-q", RequiredCPUsPerTask: 2, Priority: 100, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node-0"}}},
			},
		}
		return test_utils.BuildSession(topology, gomock.NewController(t))
	}
	ssn := build()
	job := findPending(ssn)
	var resizeTask string
	for _, task := range job.GetAllPodsMap() {
		resizeTask = string(task.UID)
	}
	problem := contractcheck.ComparisonCase{Initial: captureTasks(ssn), PendingJobUID: string(job.UID), Mode: contractcheck.Resize, ResizeTask: resizeTask}
	queue := liveVictimQueue(ssn, job)
	problem.VictimBatches = liveVictimBatches(queue)
	for !queue.IsEmpty() {
		problem.VictimOrder = append(problem.VictimOrder, string(queue.PopNextJob().UID))
	}
	runner := func(frozen bool) contractcheck.Runner {
		return func(start contractcheck.Snapshot) (contractcheck.Outcome, error) {
			ssn := build()
			job := findPending(ssn)
			before := captureTasks(ssn)
			if !reflect.DeepEqual(start, before) {
				return contractcheck.Outcome{}, fmt.Errorf("resize fixtures differ")
			}
			var task *pod_info.PodInfo
			for _, item := range job.GetAllPodsMap() {
				task = item
			}
			node := ssn.ClusterInfo.Nodes[task.NodeName]
			if node.IsInPlaceResizeAllocatable(task) {
				return contractcheck.Outcome{}, fmt.Errorf("fixture needs no reclaim")
			}
			representative := job.CloneWithTasks([]*pod_info.PodInfo{pod_info.NewResizeStandIn(task)})
			reconstructed, err := solver_comparison.BeginJob(ssn, representative)
			if err != nil {
				return contractcheck.Outcome{}, err
			}
			validator := ssn.ReclaimScenarioValidatorFn
			queue := func() *utils.JobsOrderByQueues { return liveVictimQueue(ssn, job) }
			ssn.OnJobSolutionStart()
			var admissionSolved bool
			var statement *framework.Statement
			var search *solvers.SearchResult
			if frozen {
				solver_comparison.UseBaselineGenerators(ssn)
				admissionSolved, statement, _, search = solvers.NewBaselineJobsSolver([]*node_info.NodeInfo{node}, validator, queue, framework.Reclaim, nil).SolveWithResult(ssn, representative)
			} else {
				admissionSolved, statement, _, search = solvers.NewJobsSolver([]*node_info.NodeInfo{node}, validator, queue, framework.Reclaim, nil).SolveWithResult(ssn, representative)
			}
			if statement != nil {
				defer statement.Discard()
			}
			require.Equal(t, !frozen, admissionSolved, "frozen raw admission flag differs from normalized candidate resize success")
			require.NotNil(t, statement, "baseline resize caller consumes the returned live statement")
			require.Equal(t, solvers.SearchResultSolved, search.Reason())
			out := contractcheck.Outcome{RawAdmissionSolved: &admissionSolved, SearchReason: string(search.Reason()), Solved: statement != nil, LiveStatement: statement != nil, PolicyAccepted: reconstructed.ValidateFinal(ssn.ReclaimScenarioValidatorFn) == nil, Final: captureTasks(ssn), GrowthReady: node.IsInPlaceResizeAllocatable(task)}
			out.Evicted = capturedEvictions(before, out.Final)
			statement.Discard()
			require.Equal(t, before, captureTasks(ssn))
			return out, nil
		}
	}
	validate := func(_ contractcheck.Snapshot, out contractcheck.Outcome) error {
		cpus := 0
		for _, task := range out.Final.Tasks {
			if task.Location.Node != "" {
				if task.UID == resizeTask {
					cpus += 3
				} else {
					cpus += 2
				}
			}
		}
		if !out.GrowthReady || cpus > 4 {
			return fmt.Errorf("resize does not establish eventual CPU capacity")
		}
		return nil
	}
	result, err := contractcheck.RunPaired(problem, runner(true), runner(false), validate)
	require.NoError(t, err)
	require.True(t, result.CoverageRequired)
	require.Equal(t, []int{0}, result.BaselineScore.DirectRanks)
	require.Zero(t, result.BaselineScore.PodEvictions)
}

func liveVictimBatches(queue *utils.JobsOrderByQueues) []contractcheck.VictimBatch {
	var batches []contractcheck.VictimBatch
	for _, batch := range queue.Clone().DrainVictimBatches() {
		frozen := contractcheck.VictimBatch{JobUID: string(batch.JobUID)}
		for _, uid := range batch.TaskUIDs {
			frozen.TaskUIDs = append(frozen.TaskUIDs, string(uid))
		}
		batches = append(batches, frozen)
	}
	return batches
}

func capturedEvictions(before, after contractcheck.Snapshot) []string {
	var evicted []string
	for _, original := range before.Tasks {
		for _, final := range after.Tasks {
			if original.UID == final.UID && original.Running && (!final.Running || !reflect.DeepEqual(original.Location, final.Location)) {
				evicted = append(evicted, original.UID)
			}
		}
	}
	return evicted
}

func TestContractCaptureRealPodStatusesAndRetainedReservation(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	for _, status := range []pod_status.PodStatus{pod_status.Allocated, pod_status.Binding, pod_status.Bound, pod_status.Running, pod_status.Pipelined} {
		t.Run(status.String(), func(t *testing.T) {
			topology := test_utils.TestTopologyBasic{Nodes: map[string]nodes_fake.TestNodeBasic{"n": {GPUs: 1}}, Queues: []test_utils.TestQueueBasic{{Name: "q", DeservedGPUs: 1}}, Jobs: []*jobs_fake.TestJobBasic{{Name: "victim", QueueName: "q", RequiredGPUsPerTask: 1, Tasks: []*tasks_fake.TestTaskBasic{{State: status, NodeName: "n"}}}}}
			ssn := test_utils.BuildSession(topology, gomock.NewController(t))
			before := captureTasks(ssn)
			require.Len(t, before.Tasks, 1)
			require.Equal(t, fmt.Sprint(int(status)), before.Tasks[0].Status)
			require.Equal(t, status != pod_status.Pipelined, before.Tasks[0].Running)
			// Keep exactly the same node/device/NUMA placement while the real pod is
			// terminated and a reservation remains; geometry alone cannot cancel it.
			var job *podgroup_info.PodGroupInfo
			var task *pod_info.PodInfo
			for _, item := range ssn.ClusterInfo.PodGroupInfos {
				job = item
				for _, pod := range item.GetAllPodsMap() {
					task = pod
				}
			}
			require.NoError(t, job.UpdateTaskStatus(task, pod_status.Pipelined))
			after := captureTasks(ssn)
			effects := capturedEvictions(before, after)
			if status == pod_status.Pipelined {
				require.Empty(t, effects)
				return
			}
			require.Equal(t, []string{string(task.UID)}, effects)
			before.Tasks = append(before.Tasks, contractcheck.TaskState{UID: "p", JobUID: "pending", Status: "pending"})
			after.Tasks = append(after.Tasks, contractcheck.TaskState{UID: "p", JobUID: "pending", Status: "allocated", Location: contractcheck.Location{Node: "other"}, Active: true})
			problem := contractcheck.ComparisonCase{Initial: before, PendingJobUID: "pending", Mode: contractcheck.Admission, RequiredTasks: []string{"p"}, VictimOrder: []string{string(job.UID)}}
			reference, err := contractcheck.Freeze(problem)
			require.NoError(t, err)
			score, err := reference.Validate(contractcheck.Outcome{Solved: true, LiveStatement: true, PolicyAccepted: true, Final: after, Evicted: effects})
			require.NoError(t, err)
			require.Equal(t, 1, score.PodEvictions)
			require.Equal(t, 1, score.DisruptedJobs)
			require.Zero(t, score.Relocations)
		})
	}
}
