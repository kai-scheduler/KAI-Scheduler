// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim

import (
	"fmt"
	"testing"

	"go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/preempt"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/stalegangeviction"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

// Mirrors elasticJobReclaim in test/e2e/scale/kwok_workload_scenarios.go:
// one full-node pod per node in a single elastic victim, minMember=N/2,
// followed by N-minMember independent full-node single-pod reclaimers.
// Session construction and verification are excluded from the timed actions.
// API creation, informer propagation, binding, and subsequent cycles remain
// the responsibility of the live scale test.
func BenchmarkReclaimKWOKElasticFullCycle(b *testing.B) {
	for _, nodes := range []int{500, 1000} {
		b.Run(fmt.Sprintf("%dNodes", nodes), func(b *testing.B) {
			defer gock.Off()
			topology := kwokElasticReclaimTopology(nodes)
			b.ReportAllocs()
			for b.Loop() {
				b.StopTimer()
				controller := gomock.NewController(b)
				ssn := test_utils.BuildSession(topology, controller)
				b.StartTimer()
				runKWOKElasticSchedulingCycle(ssn)
				b.StopTimer()
				assertKWOKElasticReclaim(b, ssn, nodes)
				controller.Finish()
				b.StartTimer()
			}
			b.ReportMetric(float64(nodes-nodes/2), "reclaimers/op")
		})
	}
}

func TestReclaimKWOKElasticPreservesFloor(t *testing.T) {
	for _, nodes := range []int{8, 15} {
		t.Run(fmt.Sprintf("%dNodes", nodes), func(t *testing.T) {
			defer gock.Off()
			controller := gomock.NewController(t)
			defer controller.Finish()
			ssn := test_utils.BuildSession(kwokElasticReclaimTopology(nodes), controller)
			runKWOKElasticSchedulingCycle(ssn)
			assertKWOKElasticReclaim(t, ssn, nodes)
		})
	}
}

func runKWOKElasticSchedulingCycle(ssn *framework.Session) {
	for _, action := range []framework.Action{
		allocate.New(), consolidation.New(), reclaim.New(), preempt.New(), stalegangeviction.New(),
	} {
		action.Execute(ssn)
	}
}

func kwokElasticReclaimTopology(numNodes int) test_utils.TestTopologyBasic {
	const gpusPerNode = 8
	minMember := numNodes / 2
	reclaimers := numNodes - minMember
	nodes := make(map[string]nodes_fake.TestNodeBasic, numNodes)
	victimTasks := make([]*tasks_fake.TestTaskBasic, 0, numNodes)
	for i := range numNodes {
		node := fmt.Sprintf("node-%04d", i)
		nodes[node] = nodes_fake.TestNodeBasic{GPUs: gpusPerNode}
		victimTasks = append(victimTasks, &tasks_fake.TestTaskBasic{NodeName: node, State: pod_status.Running})
	}
	jobs := []*jobs_fake.TestJobBasic{{
		Name: "kwok-elastic-victim", QueueName: "kwok-elastic-victim-queue",
		Priority: constants.PriorityTrainNumber, RequiredGPUsPerTask: gpusPerNode,
		RootSubGroupSet: jobs_fake.DefaultSubGroup(int32(minMember)), Tasks: victimTasks,
	}}
	for i := range reclaimers {
		jobs = append(jobs, &jobs_fake.TestJobBasic{
			Name: fmt.Sprintf("kwok-elastic-reclaimer-%04d", i), QueueName: "kwok-elastic-reclaimer-queue",
			Priority: constants.PriorityTrainNumber, RequiredGPUsPerTask: gpusPerNode,
			Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
		})
	}
	return test_utils.TestTopologyBasic{
		Name: "KWOK elastic distributed job reclaim", Nodes: nodes, Jobs: jobs,
		Queues: []test_utils.TestQueueBasic{
			{Name: "kwok-elastic-victim-queue", DeservedGPUs: 0, GPUOverQuotaWeight: 1},
			{Name: "kwok-elastic-reclaimer-queue", DeservedGPUs: float64(reclaimers * gpusPerNode), GPUOverQuotaWeight: 1},
		},
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
			NumberOfCacheEvictions: numNodes, NumberOfPipelineActions: numNodes,
		}},
	}
}

func assertKWOKElasticReclaim(tb testing.TB, ssn *framework.Session, nodes int) {
	tb.Helper()
	minMember := nodes / 2
	reclaimers := nodes - minMember
	victimRunning, victimReleasing, pending, pipelined := 0, 0, 0, 0
	releasedNodes := make(map[string]bool, reclaimers)
	pipelineNodes := make(map[string]bool, reclaimers)
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		for _, task := range job.GetAllPodsMap() {
			if job.Name == "kwok-elastic-victim" {
				switch task.Status {
				case pod_status.Running:
					victimRunning++
				case pod_status.Releasing:
					victimReleasing++
					releasedNodes[task.NodeName] = true
				default:
					tb.Fatalf("victim task %s has unexpected state %v", task.Name, task.Status)
				}
				continue
			}
			switch task.Status {
			case pod_status.Pending:
				pending++
			case pod_status.Pipelined:
				pipelined++
				if pipelineNodes[task.NodeName] {
					tb.Fatalf("multiple full-node reclaimers pipelined on %s", task.NodeName)
				}
				pipelineNodes[task.NodeName] = true
			default:
				tb.Fatalf("reclaimer task %s has unexpected state %v", task.Name, task.Status)
			}
		}
	}
	if victimRunning != minMember || victimReleasing != reclaimers || pipelined != reclaimers || pending != 0 {
		tb.Fatalf("want victim running/releasing=%d/%d, reclaimers pipelined/pending=%d/%d; got %d/%d and %d/%d",
			minMember, reclaimers, reclaimers, 0, victimRunning, victimReleasing, pipelined, pending)
	}
	for node := range pipelineNodes {
		if !releasedNodes[node] {
			tb.Fatalf("reclaimer on %s has no matching full-node victim eviction", node)
		}
	}
}
