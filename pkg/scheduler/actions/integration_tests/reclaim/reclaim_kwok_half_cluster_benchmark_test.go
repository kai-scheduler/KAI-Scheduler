// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim

import (
	"fmt"
	"testing"

	"go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
)

type kwokHalfClusterCase struct {
	name     string
	packed   bool
	affinity bool
}

var kwokHalfClusterCases = []kwokHalfClusterCase{
	{name: "PackedKWOK", packed: true, affinity: true},
	{name: "PackedNoAffinityControl", packed: true},
	{name: "RoundRobinKWOKControl", affinity: true},
}

// Matches the half-capacity workload in test/e2e/scale/kwok_test.go:
// eight one-GPU victims per node and one N/2-pod gang requesting eight GPUs
// per pod. KWOK affinity and tolerations match addKWOKTaintsAndAffinity.
// Only reclaim.Execute is timed; API eviction, session closure and subsequent
// binding remain covered by the live scale test.
// Victim rank/placement correlation was not captured in the historical run:
// packed and round-robin layouts are explicit controls, not a snapshot replay.
func BenchmarkReclaimKWOKHalfCluster(b *testing.B) {
	for _, nodes := range []int{500, 1000} {
		b.Run(fmt.Sprintf("%dNodes", nodes), func(b *testing.B) {
			for _, fixture := range kwokHalfClusterCases {
				b.Run(fixture.name, func(b *testing.B) {
					defer gock.Off()
					topology := kwokHalfClusterReclaimTopology(nodes, fixture)
					b.ReportAllocs()
					for b.Loop() {
						b.StopTimer()
						controller := gomock.NewController(b)
						ssn := test_utils.BuildSession(topology, controller)
						applyKWOKHalfClusterConstraints(ssn, fixture.affinity)
						b.StartTimer()
						reclaim.New().Execute(ssn)
						b.StopTimer()
						assertKWOKHalfClusterReclaimed(b, ssn, nodes)
						controller.Finish()
						b.StartTimer()
					}
				})
			}
		})
	}
}

func TestReclaimKWOKHalfCluster(t *testing.T) {
	for _, fixture := range kwokHalfClusterCases {
		t.Run(fixture.name, func(t *testing.T) {
			defer gock.Off()
			controller := gomock.NewController(t)
			defer controller.Finish()
			ssn := test_utils.BuildSession(kwokHalfClusterReclaimTopology(8, fixture), controller)
			applyKWOKHalfClusterConstraints(ssn, fixture.affinity)
			reclaim.New().Execute(ssn)
			assertKWOKHalfClusterReclaimed(t, ssn, 8)
		})
	}
}

func kwokHalfClusterReclaimTopology(nodes int, fixture kwokHalfClusterCase) test_utils.TestTopologyBasic {
	topology := buildLargeJobReclaimTopology(kwokHalfClusterReclaimParams(nodes))
	for name, node := range topology.Nodes {
		node.Labels = map[string]string{"type": "kwok"}
		node.Taints = []v1.Taint{{Key: "kwok.x-k8s.io/node", Value: "fake", Effect: v1.TaintEffectNoSchedule}}
		topology.Nodes[name] = node
	}
	for i := range 5 {
		topology.Nodes[fmt.Sprintf("real-worker-%d", i)] = nodes_fake.TestNodeBasic{GPUs: 1}
	}
	for i := range 3 {
		topology.Nodes[fmt.Sprintf("system-node-%d", i)] = nodes_fake.TestNodeBasic{}
	}
	if fixture.packed {
		for i, job := range topology.Jobs[:nodes*8] {
			job.Tasks[0].NodeName = fmt.Sprintf("node%d", i/8)
		}
	}
	return topology
}

func kwokHalfClusterReclaimParams(nodes int) largeJobReclaimParams {
	return largeJobReclaimParams{
		TopologyName: "KWOK half-cluster reclaim", PendingJobName: "kwok-half-cluster-gang",
		NumNodes: nodes, GPUsPerNode: 8, NumRunningJobs: nodes * 8,
		RunningJobGPUsPerTask: 1, PendingJobGPUsPerTask: 8, PendingJobTasks: nodes / 2,
		Queue0DeservedGPUs: 0, Queue1DeservedGPUs: nodes * 8,
		NumberOfCacheBinds: nodes * 4, NumberOfCacheEvictions: nodes * 10,
		NumberOfPipelineActions: nodes * 10,
	}
}

func applyKWOKHalfClusterConstraints(ssn *framework.Session, affinity bool) {
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		for _, task := range job.GetAllPodsMap() {
			task.Pod.Spec.Tolerations = []v1.Toleration{{
				Key: "kwok.x-k8s.io/node", Value: "fake", Effect: v1.TaintEffectNoSchedule,
			}}
			// Keep victim placement identical in the control: real workers have
			// one GPU, so dropping victim affinity would allow their relocation.
			if !affinity && job.Name == "kwok-half-cluster-gang" {
				continue
			}
			task.Pod.Spec.Affinity = &v1.Affinity{NodeAffinity: &v1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &v1.NodeSelector{
					NodeSelectorTerms: []v1.NodeSelectorTerm{{MatchExpressions: []v1.NodeSelectorRequirement{{
						Key: "type", Operator: v1.NodeSelectorOpIn, Values: []string{"kwok"},
					}}}},
				},
			}}
		}
	}
}

func assertKWOKHalfClusterReclaimed(tb testing.TB, ssn *framework.Session, nodes int) {
	tb.Helper()
	pipelined := map[string]int{}
	released := map[string]int{}
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		for _, task := range job.GetAllPodsMap() {
			if job.Name == "kwok-half-cluster-gang" {
				if task.Status != pod_status.Pipelined || ssn.ClusterInfo.Nodes[task.NodeName].Node.Labels["type"] != "kwok" {
					tb.Fatalf("gang task %s has state %v on %q", task.Name, task.Status, task.NodeName)
				}
				pipelined[task.NodeName]++
			} else {
				switch task.Status {
				case pod_status.Releasing:
					released[task.NodeName]++
				case pod_status.Running:
				default:
					tb.Fatalf("victim task %s has unexpected state %v", task.Name, task.Status)
				}
			}
		}
	}
	if len(pipelined) != nodes/2 || len(released) != nodes/2 {
		tb.Fatalf("want %d pipelined and reclaimed nodes, got %d and %d", nodes/2, len(pipelined), len(released))
	}
	for node, count := range pipelined {
		if count != 1 || released[node] != 8 {
			tb.Fatalf("node %s: want one gang pod and eight victim evictions, got %d and %d", node, count, released[node])
		}
	}
}
