// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func TestVictimQueueOrderTracksUsage(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	// Three victims compete for two slots. Queue A wins the first by priority.
	// Once A reaches its quota, queue B should win the second.
	for _, tc := range []struct {
		name       string
		spareGPUs  int
		brokenGang bool
	}{
		{name: "both restored in place"},
		{name: "restoration changes fallback order", spareGPUs: 1},
		{name: "both allocated in fallback", spareGPUs: 2},
		{name: "restoration after gang rollback", brokenGang: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ssn := victimOrderSession(t, tc.spareGPUs, tc.brokenGang)
			groups := ssn.ClusterInfo.PodGroupInfos
			pending := groups["p"]
			a1 := groups["a1"].GetAllPodsMap()["a1-0"]
			a2 := groups["a2"].GetAllPodsMap()["a2-0"]
			b1 := groups["b1"].GetAllPodsMap()["b1-0"]
			victims := []*pod_info.PodInfo{a1, a2, b1}
			if tc.brokenGang {
				for _, task := range groups["gang"].GetAllPodsMap() {
					victims = append(victims, task)
				}
			}
			var feasible []*node_info.NodeInfo
			for _, node := range ssn.ClusterInfo.Nodes {
				feasible = append(feasible, node)
			}
			stmt := ssn.Statement()
			defer stmt.Discard()
			require.NoError(t, common.EvictAllPreemptees(ssn, victims, pending, stmt, framework.Reclaim))
			queue := common.GetJobsToAllocate(ssn, victims, pending)
			restores := 0
			ssn.AddEventHandler(&framework.EventHandler{AllocateFunc: func(e *framework.Event) {
				if e.Task == a1 && e.Task.Status == pod_status.Running {
					restores++
				}
			}})
			require.True(t, common.TryToVirtuallyAllocatePreemptor(ssn, stmt, feasible, pending, queue, victims, podgroup_info.PartialTaskAllocation, true))
			require.Equal(t, pod_status.Releasing, a2.Status, "queue A must yield to B after taking one GPU")
			for _, task := range []*pod_info.PodInfo{a1, b1} {
				if task.Pod.Spec.NodeName == "other" || tc.spareGPUs == 0 {
					require.Equal(t, pod_status.Running, task.Status)
					require.Equal(t, task.Pod.Spec.NodeName, task.NodeName)
				} else {
					require.Equal(t, pod_status.Pipelined, task.Status)
					require.Equal(t, "spare", task.NodeName)
				}
			}
			if tc.brokenGang {
				require.Equal(t, 2, restores)
				for _, task := range groups["gang"].GetAllPodsMap() {
					require.Equal(t, pod_status.Releasing, task.Status)
				}
			}
		})
	}
}

func victimOrderSession(t *testing.T, spareGPUs int, brokenGang bool) *framework.Session {
	t.Helper()
	victim := func(name, queue string, age int) *jobs_fake.TestJobBasic {
		return &jobs_fake.TestJobBasic{
			Name: name, QueueName: queue, Priority: constants.PriorityTrainNumber, JobAgeInMinutes: age, RequiredGPUsPerTask: 1,
			Tasks: []*tasks_fake.TestTaskBasic{{NodeName: "home", State: pod_status.Running, NodeAffinityNames: []string{"home", "spare"}}},
		}
	}
	nodes := map[string]nodes_fake.TestNodeBasic{"home": {GPUs: 3}}
	if spareGPUs > 0 {
		nodes["spare"] = nodes_fake.TestNodeBasic{GPUs: spareGPUs}
	}
	request := float64(spareGPUs + 1)
	a1, a2 := victim("a1", "a", 10), victim("a2", "a", 5)
	if spareGPUs == 1 {
		// A2 tries first but cannot stay. A1 then returns on a separate node,
		// so B1 must get the spare GPU even though A2 was considered first.
		a2.JobAgeInMinutes = 15
		nodes["home"] = nodes_fake.TestNodeBasic{GPUs: 2}
		nodes["other"] = nodes_fake.TestNodeBasic{GPUs: 1}
		a1.Tasks[0].NodeName = "other"
		a1.Tasks[0].NodeAffinityNames = []string{"other"}
	}
	jobs := []*jobs_fake.TestJobBasic{a1, a2, victim("b1", "b", 5)}
	queues := []test_utils.TestQueueBasic{
		{Name: "a", Priority: ptr.To(20), DeservedGPUs: 1},
		{Name: "b", Priority: ptr.To(10), DeservedGPUs: 1},
	}
	if brokenGang {
		// Only the member on the isolated node can return. Its sibling is pinned
		// to the full home node, so the restoration pass must run again.
		nodes["home"] = nodes_fake.TestNodeBasic{GPUs: 4}
		nodes["isolated"] = nodes_fake.TestNodeBasic{GPUs: 1}
		request++
		gang := victim("gang", "g", 1)
		gang.RootSubGroupSet = jobs_fake.DefaultSubGroup(2)
		gang.Tasks = append(gang.Tasks, &tasks_fake.TestTaskBasic{NodeName: "isolated", State: pod_status.Running, NodeAffinityNames: []string{"isolated"}})
		jobs = append(jobs, gang)
		queues = append(queues, test_utils.TestQueueBasic{Name: "g", Priority: ptr.To(5), DeservedGPUs: 1})
	}
	queues = append(queues, test_utils.TestQueueBasic{Name: "pq", Priority: ptr.To(30), DeservedGPUs: request})
	jobs = append(jobs, &jobs_fake.TestJobBasic{
		Name: "p", QueueName: "pq", Priority: constants.PriorityInferenceNumber, RequiredGPUsPerTask: request,
		Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending, NodeAffinityNames: []string{"home"}}},
	})
	return test_utils.BuildSession(test_utils.TestTopologyBasic{
		Name: t.Name(), Jobs: jobs, Nodes: nodes, Queues: queues,
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{}},
	}, gomock.NewController(t))
}
