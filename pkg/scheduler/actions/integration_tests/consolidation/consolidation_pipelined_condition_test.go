// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package consolidation_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/record"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/status_updater"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	kaifake "github.com/kai-scheduler/api/client/clientset/versioned/fake"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

// Consolidation pipelines both the pending pod and the running victim it relocates. Only the
// pending pod waits to bind, so only it may be marked Pipelined; the victim is evicted and
// replaced and must keep its PodScheduled condition.
func TestConsolidationMarksOnlyPendingPodsPipelined(t *testing.T) {
	test_utils.InitTestingInfrastructure()

	const queue = "queue0"
	runningJob := func(name, node string) *jobs_fake.TestJobBasic {
		return &jobs_fake.TestJobBasic{
			Name: name, RequiredGPUsPerTask: 1, Priority: constants.PriorityTrainNumber, QueueName: queue,
			Tasks: []*tasks_fake.TestTaskBasic{{NodeName: node, State: pod_status.Running}},
		}
	}
	fixture := test_utils.TestTopologyBasic{
		Jobs: []*jobs_fake.TestJobBasic{
			runningJob("running_job0", "node0"),
			runningJob("running_job1", "node1"),
			{
				Name: "pending_job0", RequiredGPUsPerTask: 2, Priority: constants.PriorityTrainNumber, QueueName: queue,
				Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
			},
		},
		Nodes:  map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 2}, "node1": {GPUs: 2}},
		Queues: []test_utils.TestQueueBasic{{Name: queue, DeservedGPUs: 1}},
		Mocks:  &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{}},
	}

	session := test_utils.BuildSession(fixture, gomock.NewController(t))

	statusUpdater := status_updater.New(
		fake.NewSimpleClientset(), kaifake.NewSimpleClientset(), record.NewFakeRecorder(100), 1, false, "")
	stopCh := make(chan struct{})
	t.Cleanup(func() { close(stopCh) })
	statusUpdater.Run(stopCh)

	var pipelinedPods []*v1.Pod
	mockCache := session.Cache.(*cache.MockCache)
	mockCache.EXPECT().TaskPipelined(gomock.Any(), gomock.Any(), gomock.Any()).
		Do(func(task *pod_info.PodInfo, job *podgroup_info.PodGroupInfo, message string) {
			var podGroup *enginev2alpha2.PodGroup
			if job != nil {
				podGroup = job.PodGroup
			}
			statusUpdater.Pipelined(task.Pod, podGroup, message)
			pipelinedPods = append(pipelinedPods, task.Pod)
		}).AnyTimes()
	mockCache.EXPECT().Evict(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()

	consolidation.New().Execute(session)

	var pending, bound []*v1.Pod
	for _, pod := range pipelinedPods {
		if pod.Spec.NodeName == "" {
			pending = append(pending, pod)
		} else {
			bound = append(bound, pod)
		}
	}
	require.Len(t, pending, 1, "consolidation should pipeline the pending pod")
	require.Len(t, bound, 1, "consolidation should pipeline the relocated running victim")

	assert.Equal(t, status_updater.PodReasonPipelined, podScheduledReason(pending[0]))
	for _, condition := range bound[0].Status.Conditions {
		assert.NotEqual(t, v1.PodScheduled, condition.Type,
			"relocated victim %s must keep its PodScheduled condition", bound[0].Name)
	}
}

func podScheduledReason(pod *v1.Pod) string {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == v1.PodScheduled {
			return condition.Reason
		}
	}
	return ""
}
