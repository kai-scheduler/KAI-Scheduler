// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package predicates

import (
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	k8sframework "k8s.io/kubernetes/pkg/scheduler/framework"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/predicates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func TestSimulationRechecksGlobalPredicatesOnLocalHit(t *testing.T) {
	vectorMap := resource_info.NewResourceVectorMap()
	jobs, tasks, _ := jobs_fake.BuildJobsAndTasksMaps([]*jobs_fake.TestJobBasic{
		{Name: "job", Tasks: []*tasks_fake.TestTaskBasic{{}}},
	}, vectorMap)
	nodes := nodes_fake.BuildNodesInfoMap(map[string]nodes_fake.TestNodeBasic{"n": {}}, tasks, nil, vectorMap)
	job := jobs["job"]
	task := job.GetAllPodsMap()["job-0"]
	node := nodes["n"]
	ssn := &framework.Session{ClusterInfo: &api.ClusterInfo{Nodes: nodes, PodGroupInfos: jobs}}
	var localCalls, globalCalls int
	allowed, capacity := true, true
	required := func(*v1.Pod) bool { return true }
	pp := &predicatesPlugin{ssn: ssn, localFilters: k8s_internal.SessionPredicates{
		predicates.NodeAffinity: {IsFilterRequired: required, Filter: func(*v1.Pod, *k8sframework.NodeInfo) (bool, []string, error) {
			localCalls++
			return true, nil, nil
		}},
	}}
	remote := k8s_internal.SessionPredicates{
		predicates.PodAffinity: {IsFilterRequired: required, Filter: func(*v1.Pod, *k8sframework.NodeInfo) (bool, []string, error) {
			globalCalls++
			return allowed, []string{"another node changed"}, nil
		}},
	}
	check := func() error {
		return pp.evaluateTaskOnPredicates(task, job, node, remote,
			func(*pod_info.PodInfo, *podgroup_info.PodGroupInfo, *node_info.NodeInfo) *api.SchedulableResult {
				return &api.SchedulableResult{IsSchedulable: capacity}
			}, func() bool { return false }, SkipPredicates{})
	}
	t.Cleanup(ssn.BeginNodeScoreCache())
	require.NoError(t, check())
	allowed = false
	require.ErrorContains(t, check(), "another node changed")
	allowed, capacity = true, false
	require.ErrorContains(t, check(), "enough capacity")
	capacity = true
	require.NoError(t, check())
	require.Equal(t, 1, localCalls)
	require.Equal(t, 3, globalCalls)
	require.Empty(t, task.NodeName)
	require.Empty(t, task.Pod.Spec.NodeName)
}
