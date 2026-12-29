// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package persistent_pipelines

import (
	"fmt"
	"testing"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/restore"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/dra_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

// waitingCluster has full nodes of 8 GPUs. Every GPU is held by a terminating pod that a saved pod waits for.
func waitingCluster(b *testing.B, numNodes int, persistent bool) *cluster {
	topology := test_utils.TestTopologyBasic{Nodes: nodes(nil), Queues: oneQueue(float64(numNodes * 8))}
	for i := range numNodes {
		node := fmt.Sprintf("node%d", i)
		topology.Nodes[node] = nodes(map[string]int{node: 8})[node]
		for g := range 8 {
			victim := job(fmt.Sprintf("victim-%d-%d", i, g), "a", low, 1, node)
			victim.Tasks[0].State = pod_status.Releasing
			topology.Jobs = append(topology.Jobs, victim, job(fmt.Sprintf("waiting-%d-%d", i, g), "a", high, 1, ""))
		}
	}
	c := newCluster(b, persistent, topology)
	if persistent {
		for i := range numNodes {
			for g := range 8 {
				c.saveOn(fmt.Sprintf("waiting-%d-%d-0", i, g), fmt.Sprintf("node%d", i))
			}
		}
	}
	return c
}

// BenchmarkRestore measures the restore step alone.
func BenchmarkRestore(b *testing.B) {
	for _, numNodes := range []int{10, 50, 100} {
		b.Run(fmt.Sprintf("waitingPods=%d", numNodes*8), func(b *testing.B) {
			c := waitingCluster(b, numNodes, true)
			for b.Loop() {
				b.StopTimer()
				ssn := c.openSession()
				b.StartTimer()
				restore.Execute(ssn)
			}
			if len(c.requests) != numNodes*8 {
				b.Fatalf("%d placements are left", len(c.requests))
			}
		})
	}
}

// BenchmarkRestoreDRA is like BenchmarkRestore, for pods that wait for DRA devices.
func BenchmarkRestoreDRA(b *testing.B) {
	for _, numNodes := range []int{10, 50} {
		b.Run(fmt.Sprintf("waitingPods=%d", numNodes*8), func(b *testing.B) {
			c := draCluster(b, 8)
			c.topology.Nodes = map[string]nodes_fake.TestNodeBasic{}
			c.topology.Queues = oneQueue(float64(numNodes * 8))
			c.topology.ResourceSlices = nil
			for i := range numNodes {
				node := fmt.Sprintf("node%d", i)
				c.topology.Nodes[node] = nodes_fake.TestNodeBasic{}
				c.topology.ResourceSlices = append(c.topology.ResourceSlices, &dra_fake.TestResourceSlice{
					Name: node, NodeName: node, DeviceClassName: "nvidia.com/gpu", Count: 8})
				for g := range 8 {
					victim, waiting := fmt.Sprintf("victim-%d-%d", i, g), fmt.Sprintf("waiting-%d-%d", i, g)
					c.addDRAJob(victim, low, "")
					c.addDRAJob(waiting, high, "")
					c.task(common_info.PodID(victim + "-0")).State = pod_status.Releasing
					c.task(common_info.PodID(victim + "-0")).NodeName = node
					claims := c.topology.ResourceClaims
					claims[len(claims)-2].WithAllocation(node, fmt.Sprint(g), victim+"-0")
					c.saveOn(waiting+"-0", node)
					c.requests[common_info.PodID(waiting+"-0")].Spec.ResourceClaimAllocations =
						[]schedulingv1alpha2.ResourceClaimAllocation{{
							Name: "gpu", Allocation: claims[len(claims)-2].ClaimStatus.Allocation.DeepCopy()}}
				}
			}
			for b.Loop() {
				b.StopTimer()
				ssn := c.openSession()
				b.StartTimer()
				restore.Execute(ssn)
			}
			if len(c.requests) != numNodes*8 || c.saves != 0 {
				b.Fatalf("%d placements are left, %d changed", len(c.requests), c.saves)
			}
		})
	}
}

// BenchmarkCycleWithWaitingPods compares a whole cycle, including the snapshot, with allocate pipelining the same pods.
func BenchmarkCycleWithWaitingPods(b *testing.B) {
	for _, numNodes := range []int{10, 50, 100} {
		for _, persistent := range []bool{false, true} {
			b.Run(fmt.Sprintf("waitingPods=%d/persistent=%v", numNodes*8, persistent), func(b *testing.B) {
				c := waitingCluster(b, numNodes, persistent)
				for b.Loop() {
					c.cycle()
				}
			})
		}
	}
}
