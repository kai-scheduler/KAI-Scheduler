// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package accumulated_scenario_filters

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func TestIncrementalVictimCapacity(t *testing.T) {
	nodes, vectors := createTestNodes(gomock.NewController(t), map[string]int{"n": 3},
		map[string]map[string]string{"n": {"rack": "r"}})
	ssn := &framework.Session{ClusterInfo: api.NewClusterInfo()}
	victim := func(name string) *pod_info.PodInfo {
		t.Helper()
		task := pod_info.NewTaskInfo(createRunningPodWithGpus(name, "default", "n", 1), vectors)
		require.NoError(t, nodes["n"].AddTask(task))
		ssn.ClusterInfo.PodGroupInfos[task.Job] = podgroup_info.NewPodGroupInfo(task.Job, task)
		return task
	}
	a, b, c := victim("a"), victim("b"), victim("c")
	root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	root.AddSubGroup(newConstrainedSubGroup(podgroup_info.DefaultSubGroup, "cluster", "rack", 1))
	job := buildJob("pending", []*tasks_fake.TestTaskBasic{
		{SubGroupName: "default", State: pod_status.Pending, RequiredGPUs: ptr.To(int64(3))},
	}, root, vectors)
	var tasks []*pod_info.PodInfo
	for _, task := range job.GetAllPodsMap() {
		tasks = append(tasks, task)
	}
	recorded := []*podgroup_info.PodGroupInfo{ssn.ClusterInfo.PodGroupInfos[a.Job]}
	sn := scenario.NewByNodeScenario(ssn, job, tasks, nil, recorded)
	idle := NewIdleGpusFilter(sn, nodes)
	topology := NewTopologyAwareIdleGpusFilter(sn, nodes)
	check := func(expected float64) {
		t.Helper()
		valid, err := idle.Filter(sn)
		require.NoError(t, err)
		require.Equal(t, expected, idle.nodesNameToIdleGpus["n"])
		require.Equal(t, expected == 3, valid)
	}

	check(1)
	// Reject a different recorded set before any freed capacity is applied.
	changed := scenario.NewByNodeScenario(ssn, job, tasks, nil, []*podgroup_info.PodGroupInfo{ssn.ClusterInfo.PodGroupInfos[b.Job]})
	_, err := idle.Filter(changed)
	require.ErrorContains(t, err, "recorded victims should remain the same")
	check(1)
	sn.AddPotentialVictimsTasks([]*pod_info.PodInfo{b})
	check(2)
	sn.AddPotentialVictimsTasks([]*pod_info.PodInfo{b})
	check(2)
	runFilterCheck(t, topology, sn, false, "a late filter must count each victim once")
	sn.AddPotentialVictimsTasks([]*pod_info.PodInfo{c})
	runFilterCheck(t, topology, sn, true, "all three GPUs can be freed")
	check(3)
	check(3)

	replacement := scenario.NewByNodeScenario(ssn, job, tasks, []*pod_info.PodInfo{b}, recorded)
	runFilterCheck(t, topology, replacement, false, "replacement does not include c")
	_, err = idle.Filter(replacement)
	require.ErrorContains(t, err, "previous list of potential victims")
	check(3)
}
