// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package allocate_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func TestSemiPreemptibleCoreQuotaUsesTaskOrder(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	for _, tc := range []struct {
		name          string
		surplus, core int64
		discard       bool
		want          pod_status.PodStatus
	}{
		{"larger core exhausts quota", 1, 4, false, pod_status.Pending},
		{"smaller core leaves quota", 4, 1, false, pod_status.Binding},
		{"discard preserves admission", 1, 4, true, pod_status.Pending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					{
						Name:            "elastic",
						QueueName:       "q",
						Preemptibility:  v2alpha2.SemiPreemptible,
						RootSubGroupSet: jobs_fake.DefaultSubGroup(1),
						Tasks: []*tasks_fake.TestTaskBasic{
							{State: pod_status.Running, NodeName: "node", RequiredGPUs: &tc.surplus},
							{State: pod_status.Running, NodeName: "node", RequiredGPUs: &tc.core, Priority: ptr.To(10)},
						},
					},
					{
						Name:                "next",
						QueueName:           "q",
						Preemptibility:      v2alpha2.NonPreemptible,
						RequiredGPUsPerTask: 1,
						Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
					},
				},
				Queues: []test_utils.TestQueueBasic{{Name: "q", DeservedGPUs: 4, MaxAllowedGPUs: 8}},
				Nodes:  map[string]nodes_fake.TestNodeBasic{"node": {GPUs: 8}},
				Mocks:  &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{NumberOfCacheBinds: 1}},
			}, gomock.NewController(t))
			// The fallback UID order prefers elastic-0, but task priority protects elastic-1.
			job := ssn.ClusterInfo.PodGroupInfos["elastic"]
			require.Equal(t, []string{"elastic-1"}, podgroup_info.GetCorePodNames(job, ssn.TaskOrderFn))

			next := ssn.ClusterInfo.PodGroupInfos["next"]
			if tc.discard {
				tasks := []*pod_info.PodInfo{next.GetAllPodsMap()["next-0"]}
				before := ssn.IsJobOverQueueCapacityFn(next, tasks).IsSchedulable
				stmt := ssn.Statement()
				require.NoError(t, stmt.Evict(job.GetAllPodsMap()["elastic-0"], "reclaim", eviction_info.EvictionMetadata{}))
				stmt.Discard()
				require.Equal(t, before, ssn.IsJobOverQueueCapacityFn(next, tasks).IsSchedulable,
					"discarding an eviction must not change admission")
			}

			allocate.New().Execute(ssn)
			got := next.GetAllPodsMap()["next-0"].Status
			require.Equal(t, tc.want, got, "expected %s, got %s", tc.want, got)
			if tc.want == pod_status.Pending {
				require.NotEmpty(t, next.JobFitErrors)
				require.Equal(t, v2alpha2.NonPreemptibleOverQuota, next.JobFitErrors[0].Reason())
			}
		})
	}
}
