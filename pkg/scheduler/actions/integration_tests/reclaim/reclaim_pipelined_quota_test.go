// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim

import (
	"testing"

	"go.uber.org/mock/gomock"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf_util"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func TestReclaimDoesNotCountPipelinedPodTowardQuota(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	topology := test_utils.TestTopologyBasic{
		Name: "reclaim does not evict in-quota running pod after allocate pipelines another pod",
		Nodes: map[string]nodes_fake.TestNodeBasic{
			"node-a": {GPUs: 8},
			"node-b": {GPUs: 8},
			// Spare capacity raises inference-a's fair share to 16 GPUs. Neither job can use it.
			"node-c": {GPUs: 8},
		},
		Queues: []test_utils.TestQueueBasic{
			{Name: "inference-a", DeservedGPUs: 8, GPUOverQuotaWeight: 1},
			{Name: "inference-b", DeservedGPUs: 8, GPUOverQuotaWeight: 1},
			{Name: "other"},
		},
		Jobs: []*jobs_fake.TestJobBasic{
			eightGPUJob("inference-a-running", "inference-a", "node-a", pod_status.Running, "node-a", "node-b"),
			eightGPUJob("inference-a-pending", "inference-a", "", pod_status.Pending, "node-a", "node-b"),
			eightGPUJob("inference-b", "inference-b", "", pod_status.Pending, "node-a"),
			eightGPUJob("other-terminating", "other", "node-b", pod_status.Releasing, "node-b"),
		},
		JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
			"other-terminating":   {GPUsRequired: 8, Status: pod_status.Releasing},
			"inference-a-pending": {GPUsRequired: 8, Status: pod_status.Pipelined, NodeName: "node-b"},
			"inference-a-running": {GPUsRequired: 8, Status: pod_status.Running, NodeName: "node-a"},
			"inference-b":         {GPUsRequired: 8, Status: pod_status.Pending},
		},
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
			NumberOfCacheEvictions:  0,
			NumberOfPipelineActions: 1,
		}},
	}
	ssn := test_utils.BuildSession(topology, gomock.NewController(t))

	actions, err := conf_util.GetActionsFromConfig(ssn.Config)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range actions {
		action.Execute(ssn)
		if action.Name() == framework.Allocate {
			afterAllocate := topology
			afterAllocate.JobExpectedResults = map[string]test_utils.TestExpectedResultBasic{
				"inference-a-pending": topology.JobExpectedResults["inference-a-pending"],
				"inference-a-running": {GPUsRequired: 8, Status: pod_status.Running, NodeName: "node-a"},
				"inference-b":         {GPUsRequired: 8, Status: pod_status.Pending},
			}
			test_utils.MatchExpectedAndRealTasks(t, 0, afterAllocate, ssn)
		}
	}

	test_utils.MatchExpectedAndRealTasks(t, 1, topology, ssn)
}

func TestReclaimPipelinedQuotaScenarios(t *testing.T) {
	test_utils.InitTestingInfrastructure()

	t.Run("pipelined-only displacement still succeeds when planned usage exceeds deserved quota", func(t *testing.T) {
		// inference-a (Deserved=8, FairShare=16) has 8 running GPUs on node-a and 8 pipelined GPUs on node-b
		// (where other-terminating is releasing). Its non-pipelined usage equals Deserved (8 <= 8), while its
		// planned Allocated usage exceeds Deserved (16 > 8).
		// inference-b (Deserved=8, affinity node-b) must be able to displace the pipelined pod on node-b while
		// leaving inference-a-running untouched on node-a.
		topology := test_utils.TestTopologyBasic{
			Name: "reclaim can still displace pipelined pod when planned usage exceeds deserved",
			Nodes: map[string]nodes_fake.TestNodeBasic{
				"node-a": {GPUs: 8},
				"node-b": {GPUs: 8},
				"node-c": {GPUs: 8},
			},
			Queues: []test_utils.TestQueueBasic{
				{Name: "inference-a", DeservedGPUs: 8, GPUOverQuotaWeight: 1},
				{Name: "inference-b", DeservedGPUs: 8, GPUOverQuotaWeight: 1},
				{Name: "other"},
			},
			Jobs: []*jobs_fake.TestJobBasic{
				eightGPUJob("inference-a-running", "inference-a", "node-a", pod_status.Running, "node-a"),
				eightGPUJob("inference-a-pending", "inference-a", "", pod_status.Pending, "node-b"),
				eightGPUJob("inference-b", "inference-b", "", pod_status.Pending, "node-b"),
				eightGPUJob("other-terminating", "other", "node-b", pod_status.Releasing, "node-b"),
			},
			JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
				"other-terminating":   {GPUsRequired: 8, Status: pod_status.Releasing},
				"inference-a-running": {GPUsRequired: 8, Status: pod_status.Running, NodeName: "node-a"},
				"inference-a-pending": {GPUsRequired: 8, Status: pod_status.Releasing},
				"inference-b":         {GPUsRequired: 8, Status: pod_status.Pipelined, NodeName: "node-b"},
			},
			Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheEvictions:  1,
				NumberOfPipelineActions: 2,
			}},
		}
		ssn := test_utils.BuildSession(topology, gomock.NewController(t))
		pendingTask := ssn.ClusterInfo.PodGroupInfos[common_info.PodGroupID("inference-a-pending")].
			GetAllPodsMap()[common_info.PodID("inference-a-pending-0")]
		stmt := ssn.Statement()
		if err := stmt.Pipeline(pendingTask, "node-b", false); err != nil {
			t.Fatalf("failed to pipeline inference-a-pending: %v", err)
		}
		if err := stmt.Commit(); err != nil {
			t.Fatalf("failed to commit pipeline statement: %v", err)
		}

		reclaim.New().Execute(ssn)
		test_utils.MatchExpectedAndRealTasks(t, 0, topology, ssn)
	})

	t.Run("genuine over-quota reclaim still succeeds with running and pipelined pods", func(t *testing.T) {
		topology := test_utils.TestTopologyBasic{
			Name: "genuinely over-quota queue still loses running pod even when another pod is pipelined",
			Nodes: map[string]nodes_fake.TestNodeBasic{
				"node-a": {GPUs: 8},
				"node-b": {GPUs: 8},
				"node-c": {GPUs: 8},
				"node-d": {GPUs: 8},
			},
			Queues: []test_utils.TestQueueBasic{
				{Name: "inference-a", DeservedGPUs: 8, GPUOverQuotaWeight: 1},
				{Name: "inference-b", DeservedGPUs: 8, GPUOverQuotaWeight: 1},
				{Name: "other"},
			},
			Jobs: []*jobs_fake.TestJobBasic{
				// inference-a has 12 running GPUs (over its 8-GPU deserved quota) plus 4 pipelined GPUs.
				gpuJob("inference-a-running-8", "inference-a", "node-a", pod_status.Running, 8, "node-a"),
				gpuJob("inference-a-running-4", "inference-a", "node-c", pod_status.Running, 4, "node-c"),
				gpuJob("inference-a-pending-4", "inference-a", "", pod_status.Pending, 4, "node-b"),
				gpuJob("inference-b", "inference-b", "", pod_status.Pending, 8, "node-a"),
				gpuJob("other-terminating", "other", "node-b", pod_status.Releasing, 8, "node-b"),
			},
			JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
				"other-terminating":     {GPUsRequired: 8, Status: pod_status.Releasing},
				"inference-a-running-4": {GPUsRequired: 4, Status: pod_status.Running, NodeName: "node-c"},
				"inference-a-pending-4": {GPUsRequired: 4, Status: pod_status.Pipelined, NodeName: "node-b"},
				"inference-a-running-8": {GPUsRequired: 8, Status: pod_status.Releasing},
				"inference-b":           {GPUsRequired: 8, Status: pod_status.Pipelined, NodeName: "node-a"},
			},
			Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheEvictions:  1,
				NumberOfPipelineActions: 2,
			}},
		}
		runFullCycleAndMatch(t, topology)
	})

	t.Run("fair share reclaim protects running pod when only pipelined pod exceeds fair share", func(t *testing.T) {
		// Both queues have Deserved=0 and OverQuotaWeight=1 across 16 GPUs -> FairShare=8 each.
		// Reclaimer (q-b) has Deserved=0 so only MaintainFairShareStrategy can reclaim.
		// q-a runs 8 GPUs on node-a (at FairShare=8) and pipelines 8 GPUs onto node-b (terminating pod).
		// q-b wants 8 GPUs on node-a: q-a's non-pipelined usage is 8 <= FairShare(8), so q-a-running stays Running.
		topology := test_utils.TestTopologyBasic{
			Name: "fair share reclaim does not evict running pod at fair share after another pod is pipelined",
			Nodes: map[string]nodes_fake.TestNodeBasic{
				"node-a": {GPUs: 8},
				"node-b": {GPUs: 8},
			},
			Queues: []test_utils.TestQueueBasic{
				{Name: "q-a", DeservedGPUs: 0, GPUOverQuotaWeight: 1},
				{Name: "q-b", DeservedGPUs: 0, GPUOverQuotaWeight: 1},
				{Name: "other"},
			},
			Jobs: []*jobs_fake.TestJobBasic{
				eightGPUJob("q-a-running", "q-a", "node-a", pod_status.Running, "node-a"),
				eightGPUJob("q-a-pending", "q-a", "", pod_status.Pending, "node-b"),
				eightGPUJob("q-b-pending", "q-b", "", pod_status.Pending, "node-a"),
				eightGPUJob("other-terminating", "other", "node-b", pod_status.Releasing, "node-b"),
			},
			JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
				"other-terminating": {GPUsRequired: 8, Status: pod_status.Releasing},
				"q-a-pending":       {GPUsRequired: 8, Status: pod_status.Pipelined, NodeName: "node-b"},
				"q-a-running":       {GPUsRequired: 8, Status: pod_status.Running, NodeName: "node-a"},
				"q-b-pending":       {GPUsRequired: 8, Status: pod_status.Pending},
			},
			Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheEvictions:  0,
				NumberOfPipelineActions: 1,
			}},
		}
		runFullCycleAndMatch(t, topology)
	})

	t.Run("shared parent queue non-pipelined usage protects sibling child running pod", func(t *testing.T) {
		// dept-a has Deserved=8; child-a pipelines 8 GPUs on node-b, child-b runs 8 GPUs on node-a.
		// dept-b has Deserved=8; dept-b-leaf wants 8 GPUs on node-a.
		// dept-a has Allocated=16, Pipelined=8, NonPipelined=8 (== Deserved), so child-b-running stays Running.
		topology := test_utils.TestTopologyBasic{
			Name: "shared parent queue protects child-b running pod when child-a pipelines a pod",
			Nodes: map[string]nodes_fake.TestNodeBasic{
				"node-a": {GPUs: 8},
				"node-b": {GPUs: 8},
				"node-c": {GPUs: 8},
			},
			Queues: []test_utils.TestQueueBasic{
				{Name: "dept-a", DeservedGPUs: 8, GPUOverQuotaWeight: 1},
				{Name: "child-a", ParentQueue: "dept-a", DeservedGPUs: 0, GPUOverQuotaWeight: 1},
				{Name: "child-b", ParentQueue: "dept-a", DeservedGPUs: 8, GPUOverQuotaWeight: 1},
				{Name: "dept-b", DeservedGPUs: 8, GPUOverQuotaWeight: 1},
				{Name: "dept-b-leaf", ParentQueue: "dept-b", DeservedGPUs: 8, GPUOverQuotaWeight: 1},
				{Name: "other"},
			},
			Jobs: []*jobs_fake.TestJobBasic{
				eightGPUJob("child-b-running", "child-b", "node-a", pod_status.Running, "node-a"),
				eightGPUJob("child-a-pending", "child-a", "", pod_status.Pending, "node-b"),
				eightGPUJob("dept-b-pending", "dept-b-leaf", "", pod_status.Pending, "node-a"),
				eightGPUJob("other-terminating", "other", "node-b", pod_status.Releasing, "node-b"),
			},
			JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
				"other-terminating": {GPUsRequired: 8, Status: pod_status.Releasing},
				"child-a-pending":   {GPUsRequired: 8, Status: pod_status.Pipelined, NodeName: "node-b"},
				"child-b-running":   {GPUsRequired: 8, Status: pod_status.Running, NodeName: "node-a"},
				"dept-b-pending":    {GPUsRequired: 8, Status: pod_status.Pending},
			},
			Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheEvictions:  0,
				NumberOfPipelineActions: 1,
			}},
		}
		runFullCycleAndMatch(t, topology)
	})

	t.Run("CPU and memory-only pipelined pod does not cause quota reclaim of in-quota running pod", func(t *testing.T) {
		const mem8GB = 8000 * 1000 * 1000
		topology := test_utils.TestTopologyBasic{
			Name: "CPU and memory-only running pod stays protected after another pod is pipelined",
			Nodes: map[string]nodes_fake.TestNodeBasic{
				"node-a": {GPUs: 0, CPUMillis: 8, CPUMemory: mem8GB},
				"node-b": {GPUs: 0, CPUMillis: 8, CPUMemory: mem8GB},
				"node-c": {GPUs: 0, CPUMillis: 8, CPUMemory: mem8GB},
			},
			Queues: []test_utils.TestQueueBasic{
				{Name: "cpu-a", DeservedCPUs: ptr.To(8000.0), DeservedMemory: ptr.To(8000.0)},
				{Name: "cpu-b", DeservedCPUs: ptr.To(8000.0), DeservedMemory: ptr.To(8000.0)},
				{Name: "other"},
			},
			Jobs: []*jobs_fake.TestJobBasic{
				cpuMemJob("cpu-a-running", "cpu-a", "node-a", pod_status.Running, 8, mem8GB, "node-a", "node-b"),
				cpuMemJob("cpu-a-pending", "cpu-a", "", pod_status.Pending, 8, mem8GB, "node-a", "node-b"),
				cpuMemJob("cpu-b-pending", "cpu-b", "", pod_status.Pending, 8, mem8GB, "node-a"),
				cpuMemJob("other-terminating", "other", "node-b", pod_status.Releasing, 8, mem8GB, "node-b"),
			},
			JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
				"other-terminating": {MilliCpuRequired: 8000, Status: pod_status.Releasing},
				"cpu-a-pending":     {MilliCpuRequired: 8000, Status: pod_status.Pipelined, NodeName: "node-b"},
				"cpu-a-running":     {MilliCpuRequired: 8000, Status: pod_status.Running, NodeName: "node-a"},
				"cpu-b-pending":     {MilliCpuRequired: 8000, Status: pod_status.Pending},
			},
			Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheEvictions:  0,
				NumberOfPipelineActions: 1,
			}},
		}
		runFullCycleAndMatch(t, topology)
	})

	t.Run("fractional GPU pipelined pod does not cause quota reclaim of in-quota running pod", func(t *testing.T) {
		topology := test_utils.TestTopologyBasic{
			Name: "fractional GPU running pod stays protected after another fractional pod is pipelined",
			Nodes: map[string]nodes_fake.TestNodeBasic{
				"node-a": {GPUs: 1},
				"node-b": {GPUs: 1},
				"node-c": {GPUs: 1},
			},
			Queues: []test_utils.TestQueueBasic{
				{Name: "frac-a", DeservedGPUs: 0.5, GPUOverQuotaWeight: 1},
				{Name: "frac-b", DeservedGPUs: 0.5, GPUOverQuotaWeight: 1},
				{Name: "other"},
			},
			Jobs: []*jobs_fake.TestJobBasic{
				{
					Name:                "frac-a-running",
					QueueName:           "frac-a",
					RequiredGPUsPerTask: 0.5,
					Priority:            constants.PriorityTrainNumber,
					Tasks: []*tasks_fake.TestTaskBasic{{
						NodeName:          "node-a",
						State:             pod_status.Running,
						GPUGroups:         []string{"0"},
						NodeAffinityNames: []string{"node-a", "node-b"},
					}},
				},
				{
					Name:                "other-filler-a",
					QueueName:           "other",
					RequiredGPUsPerTask: 0.5,
					Priority:            constants.PriorityBuildNumber,
					Tasks: []*tasks_fake.TestTaskBasic{{
						NodeName:          "node-a",
						State:             pod_status.Running,
						GPUGroups:         []string{"0"},
						NodeAffinityNames: []string{"node-a"},
					}},
				},
				{
					Name:                "frac-a-pending",
					QueueName:           "frac-a",
					RequiredGPUsPerTask: 0.5,
					Priority:            constants.PriorityTrainNumber,
					Tasks: []*tasks_fake.TestTaskBasic{{
						State:             pod_status.Pending,
						NodeAffinityNames: []string{"node-a", "node-b"},
					}},
				},
				{
					Name:                "frac-b-pending",
					QueueName:           "frac-b",
					RequiredGPUsPerTask: 0.5,
					Priority:            constants.PriorityTrainNumber,
					Tasks: []*tasks_fake.TestTaskBasic{{
						State:             pod_status.Pending,
						NodeAffinityNames: []string{"node-a"},
					}},
				},
				{
					Name:                "other-terminating",
					QueueName:           "other",
					RequiredGPUsPerTask: 1,
					Priority:            constants.PriorityTrainNumber,
					Tasks: []*tasks_fake.TestTaskBasic{{
						NodeName:          "node-b",
						State:             pod_status.Releasing,
						NodeAffinityNames: []string{"node-b"},
					}},
				},
			},
			JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
				"other-terminating": {GPUsRequired: 1, Status: pod_status.Releasing},
				"other-filler-a":    {GPUsRequired: 0.5, Status: pod_status.Running, NodeName: "node-a"},
				"frac-a-pending":    {GPUsRequired: 0.5, Status: pod_status.Pipelined, NodeName: "node-b"},
				"frac-a-running":    {GPUsRequired: 0.5, Status: pod_status.Running, NodeName: "node-a"},
				"frac-b-pending":    {GPUsRequired: 0.5, Status: pod_status.Pending},
			},
			Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheEvictions:  0,
				NumberOfPipelineActions: 1,
			}},
		}
		runFullCycleAndMatch(t, topology)
	})

	t.Run("GPU-memory pipelined pod does not cause quota reclaim of in-quota running pod", func(t *testing.T) {
		topology := test_utils.TestTopologyBasic{
			Name: "GPU-memory running pod stays protected after another GPU-memory pod is pipelined",
			Nodes: map[string]nodes_fake.TestNodeBasic{
				"node-a": {GPUs: 1, GPUMemory: 100},
				"node-b": {GPUs: 1, GPUMemory: 100},
				"node-c": {GPUs: 1, GPUMemory: 100},
			},
			Queues: []test_utils.TestQueueBasic{
				{Name: "mem-a", DeservedGPUs: 0.5, GPUOverQuotaWeight: 1},
				{Name: "mem-b", DeservedGPUs: 0.5, GPUOverQuotaWeight: 1},
				{Name: "other"},
			},
			Jobs: []*jobs_fake.TestJobBasic{
				{
					Name:              "mem-a-running",
					QueueName:         "mem-a",
					RequiredGpuMemory: 50,
					Priority:          constants.PriorityTrainNumber,
					Tasks: []*tasks_fake.TestTaskBasic{{
						NodeName:          "node-a",
						State:             pod_status.Running,
						GPUGroups:         []string{"0"},
						NodeAffinityNames: []string{"node-a", "node-b"},
					}},
				},
				{
					Name:              "other-filler-mem",
					QueueName:         "other",
					RequiredGpuMemory: 50,
					Priority:          constants.PriorityBuildNumber,
					Tasks: []*tasks_fake.TestTaskBasic{{
						NodeName:          "node-a",
						State:             pod_status.Running,
						GPUGroups:         []string{"0"},
						NodeAffinityNames: []string{"node-a"},
					}},
				},
				{
					Name:              "mem-a-pending",
					QueueName:         "mem-a",
					RequiredGpuMemory: 50,
					Priority:          constants.PriorityTrainNumber,
					Tasks: []*tasks_fake.TestTaskBasic{{
						State:             pod_status.Pending,
						NodeAffinityNames: []string{"node-a", "node-b"},
					}},
				},
				{
					Name:              "mem-b-pending",
					QueueName:         "mem-b",
					RequiredGpuMemory: 50,
					Priority:          constants.PriorityTrainNumber,
					Tasks: []*tasks_fake.TestTaskBasic{{
						State:             pod_status.Pending,
						NodeAffinityNames: []string{"node-a"},
					}},
				},
				{
					Name:                "other-terminating",
					QueueName:           "other",
					RequiredGPUsPerTask: 1,
					Priority:            constants.PriorityTrainNumber,
					Tasks: []*tasks_fake.TestTaskBasic{{
						NodeName:          "node-b",
						State:             pod_status.Releasing,
						NodeAffinityNames: []string{"node-b"},
					}},
				},
			},
			JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
				"other-terminating": {GPUsRequired: 1, Status: pod_status.Releasing},
				"other-filler-mem":  {GPUsRequired: 0, Status: pod_status.Running, NodeName: "node-a", DontValidateGPUGroup: true},
				"mem-a-pending":     {GPUsRequired: 0, Status: pod_status.Pipelined, NodeName: "node-b", DontValidateGPUGroup: true},
				"mem-a-running":     {GPUsRequired: 0, Status: pod_status.Running, NodeName: "node-a", DontValidateGPUGroup: true},
				"mem-b-pending":     {GPUsRequired: 0, Status: pod_status.Pending},
			},
			Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheEvictions:  0,
				NumberOfPipelineActions: 1,
			}},
		}
		runFullCycleAndMatch(t, topology)
	})

	t.Run("consolidating reclaim moves in-quota running pod while pipelined pod remains on another node", func(t *testing.T) {
		// node-a has 4 GPUs: inference-a-running (4 GPUs, affinity node-a or node-c).
		// node-b has 4 GPUs: other-terminating (4 GPUs) -> Allocate pipelines inference-a-pending (4 GPUs) on node-b.
		// node-c has 4 idle GPUs. inference-a-pending only accepts node-b, inference-b only accepts node-a,
		// and inference-a-running can consolidate onto node-c when allowConsolidatingReclaim is enabled.
		// Result: inference-b (4 GPUs, affinity node-a) reclaims node-a by consolidating inference-a-running
		// onto node-c without counting inference-a-running as an evicted non-pipelined victim.
		topology := test_utils.TestTopologyBasic{
			Name: "allowConsolidatingReclaim consolidates running victim when pipelined pod also exists",
			Nodes: map[string]nodes_fake.TestNodeBasic{
				"node-a": {GPUs: 4},
				"node-b": {GPUs: 4},
				"node-c": {GPUs: 4},
			},
			Queues: []test_utils.TestQueueBasic{
				{Name: "inference-a", DeservedGPUs: 4, GPUOverQuotaWeight: 1},
				{Name: "inference-b", DeservedGPUs: 4, GPUOverQuotaWeight: 1},
				{Name: "other"},
			},
			Jobs: []*jobs_fake.TestJobBasic{
				gpuJob("inference-a-running", "inference-a", "node-a", pod_status.Running, 4, "node-a", "node-c"),
				gpuJob("inference-a-pending", "inference-a", "", pod_status.Pending, 4, "node-b"),
				gpuJob("inference-b", "inference-b", "", pod_status.Pending, 4, "node-a"),
				gpuJob("other-terminating", "other", "node-b", pod_status.Releasing, 4, "node-b"),
			},
			JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
				"other-terminating":   {GPUsRequired: 4, Status: pod_status.Releasing},
				"inference-a-pending": {GPUsRequired: 4, Status: pod_status.Pipelined, NodeName: "node-b"},
				"inference-a-running": {GPUsRequired: 4, Status: pod_status.Pipelined, NodeName: "node-c"},
				"inference-b":         {GPUsRequired: 4, Status: pod_status.Pipelined, NodeName: "node-a"},
			},
			Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheEvictions:  1,
				NumberOfPipelineActions: 3,
			}},
		}
		runFullCycleAndMatch(t, topology)
	})

	t.Run("opt-in queuePriorityInQuotaReclaim still reclaims in-quota running pod when pipelined pod exists", func(t *testing.T) {
		topology := test_utils.TestTopologyBasic{
			Name: "higher priority queue reclaims in-quota running pod even with pipelined pod",
			Nodes: map[string]nodes_fake.TestNodeBasic{
				"node-a": {GPUs: 8},
				"node-b": {GPUs: 8},
				"node-c": {GPUs: 8},
			},
			Queues: []test_utils.TestQueueBasic{
				{Name: "inference-a", DeservedGPUs: 8, GPUOverQuotaWeight: 1, Priority: ptr.To(1)},
				{Name: "inference-b", DeservedGPUs: 8, GPUOverQuotaWeight: 1, Priority: ptr.To(2)},
				{Name: "other"},
			},
			Jobs: []*jobs_fake.TestJobBasic{
				eightGPUJob("inference-a-running", "inference-a", "node-a", pod_status.Running, "node-a", "node-b"),
				eightGPUJob("inference-a-pending", "inference-a", "", pod_status.Pending, "node-a", "node-b"),
				eightGPUJob("inference-b", "inference-b", "", pod_status.Pending, "node-a"),
				eightGPUJob("other-terminating", "other", "node-b", pod_status.Releasing, "node-b"),
			},
			JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
				"other-terminating":   {GPUsRequired: 8, Status: pod_status.Releasing},
				"inference-a-pending": {GPUsRequired: 8, Status: pod_status.Pipelined, NodeName: "node-b"},
				"inference-a-running": {GPUsRequired: 8, Status: pod_status.Releasing},
				"inference-b":         {GPUsRequired: 8, Status: pod_status.Pipelined, NodeName: "node-a"},
			},
			Mocks: &test_utils.TestMock{
				CacheRequirements: &test_utils.CacheMocking{
					NumberOfCacheEvictions:  1,
					NumberOfPipelineActions: 2,
				},
				SchedulerConf: pipelinedTestConfigWithQueuePriorityInQuotaReclaim(),
			},
		}
		runFullCycleAndMatch(t, topology)
	})

	t.Run("consolidation moving a running pod in an over-quota queue still allows reclaim", func(t *testing.T) {
		// queue0 (Deserved=4) starts with 5 running GPUs: 2 on node-a, 2+1 on node-b.
		// Consolidation relocates q0-running-1 (2 GPUs) from node-b to node-a via Evict+Pipeline
		// and pipelines q0-pending (3 GPUs) onto node-b.
		// Because q0-running-1 was already running at session open, it must NOT count as Pipelined,
		// so queue0's non-pipelined usage remains 5 > 4 and queue1 reclaims node-b.
		topology := test_utils.TestTopologyBasic{
			Name: "consolidation moving running pod in over-quota queue still allows reclaim",
			Nodes: map[string]nodes_fake.TestNodeBasic{
				"node-a": {GPUs: 4},
				"node-b": {GPUs: 4},
			},
			Queues: []test_utils.TestQueueBasic{
				{Name: "queue0", DeservedGPUs: 4, GPUOverQuotaWeight: 1},
				{Name: "queue1", DeservedGPUs: 4, GPUOverQuotaWeight: 1},
			},
			Jobs: []*jobs_fake.TestJobBasic{
				gpuJob("q0-running-0", "queue0", "node-a", pod_status.Running, 2),
				gpuJob("q0-running-1", "queue0", "node-b", pod_status.Running, 2),
				gpuJob("q0-running-2", "queue0", "node-b", pod_status.Running, 1),
				gpuJob("q0-pending", "queue0", "", pod_status.Pending, 3),
				gpuJob("q1-pending", "queue1", "", pod_status.Pending, 4),
			},
			JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
				"q0-running-0": {GPUsRequired: 2, Status: pod_status.Running, NodeName: "node-a"},
				"q0-running-1": {GPUsRequired: 2, Status: pod_status.Pipelined, NodeName: "node-a"},
				"q0-running-2": {GPUsRequired: 1, Status: pod_status.Releasing},
				"q0-pending":   {GPUsRequired: 3, Status: pod_status.Releasing},
				"q1-pending":   {GPUsRequired: 4, Status: pod_status.Pipelined, NodeName: "node-b"},
			},
			Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheEvictions:  3,
				NumberOfPipelineActions: 3,
			}},
		}
		runAllocateConsolidateReclaimAndMatch(t, topology)
	})

	t.Run("consolidation moving a running pod in an in-quota queue plus pipelining pending pod protects running pods", func(t *testing.T) {
		// queue0 (Deserved=4) starts with 4 running GPUs: q0-running-0 (2 GPUs on node-a) and
		// q0-running-1 (2 GPUs on node-b, affinity node-a or node-b).
		// Spare node-c (4 GPUs) raises queue0's fair share to 8 GPUs.
		// Consolidation relocates q0-running-1 onto node-a (filling node-a) and pipelines q0-pending (4 GPUs) onto node-b.
		// Now queue0 has Allocated=8, Pipelined=4 (q0-pending only), NonPipelined=4 == Deserved(4).
		// Reclaim for queue1's q1-pending (4 GPUs, affinity node-a) must NOT evict q0-running-0 or relocated q0-running-1.
		topology := test_utils.TestTopologyBasic{
			Name: "consolidation moving running pod in in-quota queue protects running pods from reclaim",
			Nodes: map[string]nodes_fake.TestNodeBasic{
				"node-a": {GPUs: 4},
				"node-b": {GPUs: 4},
				"node-c": {GPUs: 4},
			},
			Queues: []test_utils.TestQueueBasic{
				{Name: "queue0", DeservedGPUs: 4, GPUOverQuotaWeight: 1},
				{Name: "queue1", DeservedGPUs: 4, GPUOverQuotaWeight: 1},
			},
			Jobs: []*jobs_fake.TestJobBasic{
				gpuJob("q0-running-0", "queue0", "node-a", pod_status.Running, 2, "node-a"),
				gpuJob("q0-running-1", "queue0", "node-b", pod_status.Running, 2, "node-a", "node-b"),
				gpuJob("q0-pending", "queue0", "", pod_status.Pending, 4, "node-b"),
				gpuJob("q1-pending", "queue1", "", pod_status.Pending, 4, "node-a"),
			},
			JobExpectedResults: map[string]test_utils.TestExpectedResultBasic{
				"q0-running-0": {GPUsRequired: 2, Status: pod_status.Running, NodeName: "node-a"},
				"q0-running-1": {GPUsRequired: 2, Status: pod_status.Pipelined, NodeName: "node-a"},
				"q0-pending":   {GPUsRequired: 4, Status: pod_status.Pipelined, NodeName: "node-b"},
				"q1-pending":   {GPUsRequired: 4, Status: pod_status.Pending},
			},
			Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheEvictions:  1,
				NumberOfPipelineActions: 2,
			}},
		}
		runAllocateConsolidateReclaimAndMatch(t, topology)
	})
}

func runAllocateConsolidateReclaimAndMatch(t *testing.T, topology test_utils.TestTopologyBasic) {
	t.Helper()
	ssn := test_utils.BuildSession(topology, gomock.NewController(t))
	for _, action := range []framework.Action{allocate.New(), consolidation.New(), reclaim.New()} {
		action.Execute(ssn)
	}
	test_utils.MatchExpectedAndRealTasks(t, 0, topology, ssn)
}

func pipelinedTestConfigWithQueuePriorityInQuotaReclaim() *conf.SchedulerConfiguration {
	config, err := conf_util.GetDefaultSchedulerConf()
	if err != nil {
		panic(err)
	}
	config.ScenarioSearchBudgets = nil
	for i, plugin := range config.Tiers[0].Plugins {
		if plugin.Name == "proportion" {
			config.Tiers[0].Plugins[i].Arguments = map[string]string{"queuePriorityInQuotaReclaim": "true"}
		}
	}
	return config
}

func runFullCycleAndMatch(t *testing.T, topology test_utils.TestTopologyBasic) {
	t.Helper()
	ssn := test_utils.BuildSession(topology, gomock.NewController(t))
	actions, err := conf_util.GetActionsFromConfig(ssn.Config)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range actions {
		action.Execute(ssn)
	}
	test_utils.MatchExpectedAndRealTasks(t, 0, topology, ssn)
}

func eightGPUJob(name, queue, node string, status pod_status.PodStatus, affinity ...string) *jobs_fake.TestJobBasic {
	return gpuJob(name, queue, node, status, 8, affinity...)
}

func gpuJob(name, queue, node string, status pod_status.PodStatus, gpus float64, affinity ...string) *jobs_fake.TestJobBasic {
	return &jobs_fake.TestJobBasic{
		Name:                name,
		QueueName:           queue,
		RequiredGPUsPerTask: gpus,
		Priority:            constants.PriorityTrainNumber,
		Tasks:               []*tasks_fake.TestTaskBasic{{NodeName: node, State: status, NodeAffinityNames: affinity}},
	}
}

func cpuMemJob(name, queue, node string, status pod_status.PodStatus, cpus, memMB float64, affinity ...string) *jobs_fake.TestJobBasic {
	return &jobs_fake.TestJobBasic{
		Name:                  name,
		QueueName:             queue,
		RequiredCPUsPerTask:   cpus,
		RequiredMemoryPerTask: memMB,
		Priority:              constants.PriorityTrainNumber,
		Tasks:                 []*tasks_fake.TestTaskBasic{{NodeName: node, State: status, NodeAffinityNames: affinity}},
	}
}
