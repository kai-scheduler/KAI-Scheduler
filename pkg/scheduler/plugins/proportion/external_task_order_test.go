// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package proportion_test

import (
	"cmp"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

type reverseUIDPlugin struct{}

func (reverseUIDPlugin) Name() string                      { return "test-reverse-uid" }
func (reverseUIDPlugin) OnSessionClose(*framework.Session) {}
func (reverseUIDPlugin) OnSessionOpen(ssn *framework.Session) {
	ssn.AddTaskOrderFn(func(l, r interface{}) int {
		return cmp.Compare(r.(*pod_info.PodInfo).UID, l.(*pod_info.PodInfo).UID)
	})
}

func TestCoreQuotaWithExternalTaskOrder(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	plugin := reverseUIDPlugin{}
	framework.RegisterPluginBuilder(plugin.Name(), func(framework.PluginArguments) framework.Plugin {
		return plugin
	})

	for _, tc := range []struct {
		name, first, second string
	}{
		{"later tier", "proportion", plugin.Name()},
		{"already registered", plugin.Name(), "proportion"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := api.NewClusterInfo()
			v := resource_info.NewResourceVectorMap()
			data.ResourceVectorMap = v
			jobs, tasks, _ := jobs_fake.BuildJobsAndTasksMaps([]*jobs_fake.TestJobBasic{
				{
					Name: "elastic", QueueName: "q", Preemptibility: v2alpha2.SemiPreemptible,
					RootSubGroupSet: jobs_fake.DefaultSubGroup(1),
					Tasks: []*tasks_fake.TestTaskBasic{
						{State: pod_status.Running, NodeName: "node", RequiredGPUs: ptr.To[int64](1)},
						{State: pod_status.Running, NodeName: "node", RequiredGPUs: ptr.To[int64](4)},
					},
				},
				{
					Name: "next", QueueName: "q", Preemptibility: v2alpha2.NonPreemptible,
					RequiredGPUsPerTask: 1, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
				},
			}, v)
			data.PodGroupInfos = jobs
			data.Nodes = nodes_fake.BuildNodesInfoMap(map[string]nodes_fake.TestNodeBasic{"node": {GPUs: 8}}, tasks, nil, v)
			data.Queues = test_utils.BuildQueueInfoMap(test_utils.TestTopologyBasic{
				Queues: []test_utils.TestQueueBasic{{Name: "q", DeservedGPUs: 4, MaxAllowedGPUs: 8}},
			})

			mockCache := cache.NewMockCache(gomock.NewController(t))
			mockCache.EXPECT().Snapshot().Return(data, nil)
			mockCache.EXPECT().WaitForWorkers(gomock.Any())
			config := &conf.SchedulerConfiguration{Tiers: []conf.Tier{
				{Plugins: []conf.PluginOption{{Name: "ray"}, {Name: tc.first}}},
				{Plugins: []conf.PluginOption{{Name: tc.second}}},
			}}
			ssn, err := framework.OpenSession(mockCache, config, &conf.SchedulerParams{}, t.Name(), http.NewServeMux())
			require.NoError(t, err)
			defer framework.CloseSession(ssn)

			require.Equal(t, []string{"elastic-1"}, podgroup_info.GetCorePodNames(jobs["elastic"], ssn.TaskOrderFn))
			next := jobs["next"]
			result := ssn.IsJobOverQueueCapacityFn(next, []*pod_info.PodInfo{next.GetAllPodsMap()["next-0"]})
			require.Equal(t, v2alpha2.NonPreemptibleOverQuota, result.Reason)
			queue := result.Details.QueueDetails
			core := queue.QueueAllocatedNonPreemptibleResources[resource_info.GPUResourceName]
			total := queue.QueueAllocatedResources[resource_info.GPUResourceName]
			require.Equal(t, int64(4), core.Value())
			require.Equal(t, int64(5), total.Value())
		})
	}
}
