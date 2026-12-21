// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package allocate_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants/labels"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func TestAllocateTaskPriorityFallback(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	created := time.Unix(100, 0)
	for _, tc := range []struct {
		name             string
		secondPriority   string
		secondCreated    time.Time
		binding, pending common_info.PodID
	}{
		{"same non-integer priority and age use UID", "high", created, "worker-0", "worker-1"},
		{"older pod wins despite larger UID", "high", created.Add(-time.Second), "worker-1", "worker-0"},
		{"valid priority wins despite newer pod", "1", created.Add(time.Second), "worker-1", "worker-0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{{
					Name:                "worker",
					QueueName:           "q",
					Preemptibility:      v2alpha2.Preemptible,
					RequiredGPUsPerTask: 1,
					RootSubGroupSet:     jobs_fake.DefaultSubGroup(1),
					Tasks: []*tasks_fake.TestTaskBasic{
						{State: pod_status.Pending},
						{State: pod_status.Pending},
					},
				}},
				Queues: []test_utils.TestQueueBasic{{Name: "q", DeservedGPUs: 2, MaxAllowedGPUs: 2}},
				Nodes:  map[string]nodes_fake.TestNodeBasic{"node": {GPUs: 1}},
				Mocks:  &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{NumberOfCacheBinds: 1}},
			}, gomock.NewController(t))

			pods := ssn.ClusterInfo.PodGroupInfos["worker"].GetAllPodsMap()
			pods["worker-0"].Pod.Labels[labels.TaskOrderLabelKey] = "high"
			pods["worker-1"].Pod.Labels[labels.TaskOrderLabelKey] = tc.secondPriority
			pods["worker-0"].Pod.CreationTimestamp = metav1.NewTime(created)
			pods["worker-1"].Pod.CreationTimestamp = metav1.NewTime(tc.secondCreated)

			// Map iteration can put the expected pod first even when both comparisons return false.
			assert.True(t, ssn.TaskOrderFn(pods[tc.binding], pods[tc.pending]))
			assert.False(t, ssn.TaskOrderFn(pods[tc.pending], pods[tc.binding]))

			allocate.New().Execute(ssn)

			pods = ssn.ClusterInfo.PodGroupInfos["worker"].GetAllPodsMap()
			assert.Equal(t, pod_status.Binding, pods[tc.binding].Status)
			assert.Equal(t, pod_status.Pending, pods[tc.pending].Status)
		})
	}
}
