// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package proportion

import (
	"testing"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	rs "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/resource_share"
)

func gpuVector(gpus float64) resource_info.ResourceVector {
	return resource_info.NewResourceVectorWithValues(0, 0, gpus, testVectorMap)
}

func relocationTestQueues() map[common_info.QueueID]*rs.QueueAttributes {
	return map[common_info.QueueID]*rs.QueueAttributes{
		"d1": {UID: "d1", ChildQueues: []common_info.QueueID{"qa"},
			QueueResourceShare: rs.QueueResourceShare{GPU: rs.ResourceShare{Allocated: 2.5}}},
		"qa": {UID: "qa", ParentQueue: "d1",
			QueueResourceShare: rs.QueueResourceShare{GPU: rs.ResourceShare{Allocated: 2.5}}},
		"qb": {UID: "qb",
			QueueResourceShare: rs.QueueResourceShare{GPU: rs.ResourceShare{Allocated: 1}}},
	}
}

// movedVictim returns a victim whose single task was charged startGPUs when the job solution started and
// currentGPUs at the placement the simulation gave it.
func movedVictim(
	pp *proportionPlugin, status pod_status.PodStatus, startGPUs, currentGPUs float64,
) *api.VictimInfo {
	task := &pod_info.PodInfo{
		UID:                    "task",
		Status:                 pod_status.Running,
		AcceptedResourceVector: gpuVector(startGPUs),
		VectorMap:              testVectorMap,
	}
	pp.recordSolutionStartCharge(task)
	task.Status = status
	task.AcceptedResourceVector = gpuVector(currentGPUs)

	return &api.VictimInfo{
		Job: &podgroup_info.PodGroupInfo{
			Queue: "qa",
			PodSets: map[string]*subgroup_info.PodSet{
				podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 1, nil),
			},
		},
		Tasks: []*pod_info.PodInfo{task},
	}
}

func TestRecordSolutionStartChargeKeepsFirstCharge(t *testing.T) {
	pp := &proportionPlugin{queues: relocationTestQueues(), allowConsolidatingReclaim: true}
	task := &pod_info.PodInfo{UID: "task", AcceptedResourceVector: gpuVector(0.5), VectorMap: testVectorMap}

	pp.recordSolutionStartCharge(task)
	if pp.solutionStartCharges != nil {
		t.Fatalf("expected no charges to be recorded outside a job solution")
	}

	pp.OnJobSolutionStartFn()
	pp.recordSolutionStartCharge(task)
	task.AcceptedResourceVector = gpuVector(0.25)
	pp.recordSolutionStartCharge(task)
	if got := pp.solutionStartCharges[task.UID].Get(resource_info.GPUIndex); got != 0.5 {
		t.Fatalf("expected the first recorded charge 0.5, got %v", got)
	}

	pp.OnJobSolutionStartFn()
	if _, found := pp.solutionStartCharges[task.UID]; found {
		t.Fatalf("expected a new job solution to start without recorded charges")
	}
}

func TestRelocationCreditsTakeKeptVictimChargeChangeOffQueueHierarchy(t *testing.T) {
	pp := &proportionPlugin{queues: relocationTestQueues(), allowConsolidatingReclaim: true}
	pp.OnJobSolutionStartFn()
	victim := movedVictim(pp, pod_status.Pipelined, 0.5, 0.25)

	if resources := pp.getVictimResources(victim); len(resources) != 0 {
		t.Fatalf("expected the kept victim to be left out of the evicted resources, got %v", resources)
	}

	credits := pp.addRelocationCredits(nil, victim)
	queues := pp.queuesWithRelocationCredits(credits)
	for _, queueID := range []common_info.QueueID{"qa", "d1"} {
		if got := queues[queueID].GetAllocatedShare()[rs.GpuResource]; got != 2.25 {
			t.Fatalf("expected queue %s to hold 2.25 GPUs after the relocation, got %v", queueID, got)
		}
		if got := pp.jobSimulationQueues[queueID].GetAllocatedShare()[rs.GpuResource]; got != 2.5 {
			t.Fatalf("expected the job simulation snapshot of %s to stay at 2.5 GPUs, got %v", queueID, got)
		}
	}
	if queues["qb"] != pp.jobSimulationQueues["qb"] {
		t.Fatalf("expected an unaffected queue to be shared, not cloned")
	}
}

func TestRelocationCreditsIgnoreVictimsWithUnchangedCharge(t *testing.T) {
	pp := &proportionPlugin{queues: relocationTestQueues(), allowConsolidatingReclaim: true}
	pp.OnJobSolutionStartFn()
	victim := movedVictim(pp, pod_status.Pipelined, 0.5, 0.5)

	credits := pp.addRelocationCredits(nil, victim)
	if len(credits) != 0 {
		t.Fatalf("expected no credits for a victim kept at the same charge, got %v", credits)
	}
	queues := pp.queuesWithRelocationCredits(credits)
	if queues["qa"] != pp.jobSimulationQueues["qa"] {
		t.Fatalf("expected the job simulation queues to be used as is")
	}
}
