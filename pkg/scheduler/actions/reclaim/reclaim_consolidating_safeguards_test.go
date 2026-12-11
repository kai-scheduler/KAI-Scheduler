// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim_test

import (
	"testing"
	"time"

	. "go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/minruntime"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func buildConsolidatingReclaimSafeguardTopology(safeToDisrupt *bool) test_utils.TestTopologyBasic {
	return test_utils.TestTopologyBasic{
		Name: "consolidating reclaim safeguards",
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:                "job-a1",
				QueueName:           "queue-a",
				Priority:            constants.PriorityTrainNumber,
				RequiredGPUsPerTask: 4,
				SafeToDisrupt:       safeToDisrupt,
				Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node-0"}},
			},
			{
				Name:                "job-a2",
				QueueName:           "queue-a",
				Priority:            constants.PriorityTrainNumber,
				RequiredGPUsPerTask: 4,
				SafeToDisrupt:       safeToDisrupt,
				Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node-0"}},
			},
			{
				Name:                "job-a3",
				QueueName:           "queue-a",
				Priority:            constants.PriorityTrainNumber,
				RequiredGPUsPerTask: 4,
				SafeToDisrupt:       safeToDisrupt,
				Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node-0"}},
			},
			{
				Name:                "reclaimer",
				QueueName:           "queue-b",
				Priority:            constants.PriorityTrainNumber,
				RequiredGPUsPerTask: 12,
				Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
			},
		},
		Nodes: map[string]nodes_fake.TestNodeBasic{
			"node-0": {GPUs: 12},
			"node-1": {GPUs: 4},
			"node-2": {GPUs: 4},
		},
		Queues: []test_utils.TestQueueBasic{
			{Name: "parent", DeservedGPUs: 20, MaxAllowedGPUs: -1, GPUOverQuotaWeight: 1},
			{Name: "queue-a", ParentQueue: "parent", Priority: ptr.To(100), DeservedGPUs: 8, MaxAllowedGPUs: 24, GPUOverQuotaWeight: 1},
			{Name: "queue-b", ParentQueue: "parent", Priority: ptr.To(100), DeservedGPUs: 12, MaxAllowedGPUs: 12, GPUOverQuotaWeight: 1},
		},
		Mocks: &test_utils.TestMock{
			CacheRequirements: &test_utils.CacheMocking{
				NumberOfCacheBinds:      10,
				NumberOfCacheEvictions:  10,
				NumberOfPipelineActions: 10,
			},
		},
	}
}

func assertReclaimerScheduled(t *testing.T, ssn *framework.Session, want bool) {
	t.Helper()
	var reclaimer *podgroup_info.PodGroupInfo
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		if job.Name == "reclaimer" {
			reclaimer = job
			break
		}
	}
	if reclaimer == nil {
		t.Fatal("reclaimer job not found")
	}
	gotScheduled := reclaimer.GetNumPendingTasks() == 0
	if gotScheduled != want {
		t.Fatalf("reclaimer scheduled = %v, want %v (pending=%d)", gotScheduled, want, reclaimer.GetNumPendingTasks())
	}
}

func TestConsolidatingReclaimRespectsConsolidationSafeguards(t *testing.T) {
	test_utils.InitTestingInfrastructure()

	t.Run("respects SafeToDisrupt=false", func(t *testing.T) {
		controller := NewController(t)
		defer controller.Finish()
		defer gock.Off()

		ssn := test_utils.BuildSession(buildConsolidatingReclaimSafeguardTopology(ptr.To(false)), controller)
		reclaim.New().Execute(ssn)
		assertReclaimerScheduled(t, ssn, false)
	})

	t.Run("allows SafeToDisrupt=true baseline", func(t *testing.T) {
		controller := NewController(t)
		defer controller.Finish()
		defer gock.Off()

		ssn := test_utils.BuildSession(buildConsolidatingReclaimSafeguardTopology(ptr.To(true)), controller)
		reclaim.New().Execute(ssn)
		assertReclaimerScheduled(t, ssn, true)
	})

	t.Run("respects maxNumberConsolidationPreemptees", func(t *testing.T) {
		for _, tc := range []struct {
			limit int
			want  bool
		}{
			{limit: 0, want: false},
			{limit: 1, want: false},
			{limit: 2, want: true},
		} {
			controller := NewController(t)
			ssn := test_utils.BuildSession(buildConsolidatingReclaimSafeguardTopology(ptr.To(true)), controller)
			ssn.OverrideMaxNumberConsolidationPreemptees(tc.limit)
			reclaim.New().Execute(ssn)
			assertReclaimerScheduled(t, ssn, tc.want)
			controller.Finish()
			gock.Off()
		}
	})

	t.Run("respects minruntime consolidationMinRuntime via ConsolidationVictimFilter", func(t *testing.T) {
		for _, tc := range []struct {
			age  time.Duration
			want bool
		}{
			{age: 30 * time.Second, want: false},
			{age: 5 * time.Minute, want: true},
		} {
			controller := NewController(t)
			ssn := test_utils.BuildSession(buildConsolidatingReclaimSafeguardTopology(ptr.To(true)), controller)
			started := time.Now().Add(-tc.age)
			for _, job := range ssn.ClusterInfo.PodGroupInfos {
				if job.Queue == "queue-a" {
					job.LastStartTimestamp = &started
				}
			}
			mrPlugin := minruntime.New(framework.PluginArguments{
				"defaultReclaimMinRuntime":       "0s",
				"defaultPreemptMinRuntime":       "0s",
				"defaultConsolidationMinRuntime": "2m",
			})
			mrPlugin.OnSessionOpen(ssn)
			reclaim.New().Execute(ssn)
			assertReclaimerScheduled(t, ssn, tc.want)
			mrPlugin.OnSessionClose(ssn)
			controller.Finish()
			gock.Off()
		}
	})
}
