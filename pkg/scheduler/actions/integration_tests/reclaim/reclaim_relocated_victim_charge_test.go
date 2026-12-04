// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim_test

import (
	"testing"

	. "go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

// A 20-unit gpu-memory victim costs 0.5 GPU on node0 (40 per GPU) and 0.25 GPU once the simulation moves it to
// node1 (80 per GPU). The reclaim takes node0 for a 2-GPU job, evicts victim_whole and keeps victim_relocated.
// Afterwards d1 holds 1.25 GPUs of its 1-GPU fair share (125%), and d2 holds 4 GPUs of its fair share.
func TestReclaimUsesDestinationChargeOfRelocatedVictim(t *testing.T) {
	tests := []struct {
		name               string
		reclaimerDeptShare float64
		expectReclaim      bool
	}{
		{
			// d2 ends at 4/3 = 133%, above d1's 125%, so the reclaim must be rejected. Charging the kept victim
			// at its old 0.5 GPU puts d1 at 150% and lets the reclaim through.
			name:               "rejects when the reclaimer department ends more saturated than the victim department",
			reclaimerDeptShare: 3,
			expectReclaim:      false,
		},
		{
			// d2 ends at 4/3.3 = 121%, below d1's 125%.
			name:               "accepts when the reclaimer department stays less saturated than the victim department",
			reclaimerDeptShare: 3.3,
			expectReclaim:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			test_utils.InitTestingInfrastructure()
			controller := NewController(t)
			defer controller.Finish()

			topology := relocatedVictimTopology(tt.reclaimerDeptShare)
			ssn := test_utils.BuildSession(topology, controller)
			reclaim.New().Execute(ssn)

			task := func(job string) (pod_status.PodStatus, string) {
				for _, task := range ssn.ClusterInfo.PodGroupInfos[common_info.PodGroupID(job)].GetAllPodsMap() {
					return task.Status, task.NodeName
				}
				t.Fatalf("job %s has no tasks", job)
				return pod_status.Pending, ""
			}

			reclaimerStatus, reclaimerNode := task("reclaimer")
			wholeStatus, _ := task("victim_whole")
			relocatedStatus, relocatedNode := task("victim_relocated")

			if !tt.expectReclaim {
				if reclaimerStatus != pod_status.Pending {
					t.Fatalf("expected reclaimer to stay pending, got %s on %s", reclaimerStatus, reclaimerNode)
				}
				if wholeStatus != pod_status.Running || relocatedStatus != pod_status.Running || relocatedNode != "node0" {
					t.Fatalf("expected victims to keep running on node0, got victim_whole=%s, victim_relocated=%s on %s",
						wholeStatus, relocatedStatus, relocatedNode)
				}
				return
			}

			if reclaimerStatus != pod_status.Pipelined || reclaimerNode != "node0" {
				t.Fatalf("expected reclaimer to be pipelined to node0, got %s on %s", reclaimerStatus, reclaimerNode)
			}
			if wholeStatus != pod_status.Releasing {
				t.Fatalf("expected victim_whole to be releasing, got %s", wholeStatus)
			}
			if relocatedStatus != pod_status.Pipelined || relocatedNode != "node1" {
				t.Fatalf("expected victim_relocated to be pipelined to node1, got %s on %s", relocatedStatus, relocatedNode)
			}
		})
	}
}

func relocatedVictimTopology(reclaimerDeptShare float64) test_utils.TestTopologyBasic {
	running := func(name, queue, node string, gpus float64, preemptibility v2alpha2.Preemptibility) *jobs_fake.TestJobBasic {
		return &jobs_fake.TestJobBasic{
			Name:                name,
			RequiredGPUsPerTask: gpus,
			Priority:            constants.PriorityTrainNumber,
			Preemptibility:      preemptibility,
			QueueName:           queue,
			Tasks:               []*tasks_fake.TestTaskBasic{{NodeName: node, State: pod_status.Running}},
		}
	}
	pending := func(name, queue string, gpus float64) *jobs_fake.TestJobBasic {
		return &jobs_fake.TestJobBasic{
			Name:                name,
			RequiredGPUsPerTask: gpus,
			Priority:            constants.PriorityTrainNumber,
			QueueName:           queue,
			Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
		}
	}

	victimWhole := running("victim_whole", "qa", "node0", 1, v2alpha2.Preemptible)
	victimWhole.Tasks[0].NodeAffinityNames = []string{"node0"}
	victimRelocated := running("victim_relocated", "qa", "node0", 0, v2alpha2.Preemptible)
	victimRelocated.RequiredGpuMemory = 20
	victimRelocated.Tasks[0].GPUGroups = []string{"victim_relocated"}

	return test_utils.TestTopologyBasic{
		Name: "reclaim validator charges a kept victim at its destination",
		Jobs: []*jobs_fake.TestJobBasic{
			victimWhole,
			victimRelocated,
			running("qa_pinned", "qa", "node2", 1, v2alpha2.NonPreemptible),
			running("qc_pinned0", "qc", "node3", 1, v2alpha2.NonPreemptible),
			running("qc_pinned1", "qc", "node4", 1, v2alpha2.NonPreemptible),
			pending("reclaimer", "qb", 2),
			// Fits no node; keeps d3's fair share from being handed to d1 and d2.
			pending("unschedulable", "qd", 3),
		},
		Nodes: map[string]nodes_fake.TestNodeBasic{
			"node0": {GPUs: 2, GPUMemory: 40},
			"node1": {GPUs: 1, GPUMemory: 80},
			"node2": {GPUs: 1, GPUMemory: 40},
			"node3": {GPUs: 1, GPUMemory: 40},
			"node4": {GPUs: 1, GPUMemory: 40},
		},
		Queues: []test_utils.TestQueueBasic{
			{Name: "qa", DeservedGPUs: 1, ParentQueue: "d1"},
			{Name: "qb", DeservedGPUs: 2, ParentQueue: "d2"},
			{Name: "qc", DeservedGPUs: reclaimerDeptShare - 2, ParentQueue: "d2"},
			{Name: "qd", DeservedGPUs: 5 - reclaimerDeptShare, ParentQueue: "d3"},
		},
		Departments: []test_utils.TestDepartmentBasic{
			{Name: "d1", DeservedGPUs: 1},
			{Name: "d2", DeservedGPUs: reclaimerDeptShare},
			{Name: "d3", DeservedGPUs: 5 - reclaimerDeptShare},
		},
		Mocks: &test_utils.TestMock{
			CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheEvictions:  2,
				NumberOfPipelineActions: 2,
			},
		},
	}
}
