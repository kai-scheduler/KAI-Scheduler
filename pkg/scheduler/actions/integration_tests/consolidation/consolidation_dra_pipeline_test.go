// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package consolidation_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"

	featuregates "github.com/kai-scheduler/KAI-scheduler/pkg/common/feature_gates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/dra_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func TestConsolidationDoesNotReuseExclusiveDRAVictimDestination(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	featuregates.SetDynamicResourcesEnabledForTest(true)
	t.Cleanup(func() { featuregates.SetDynamicResourcesEnabledForTest(false) })

	const namespace, queue, destination, source = "test", "queue0", "node0", "node1"
	fixture := test_utils.TestTopologyBasic{
		Nodes:  map[string]nodes_fake.TestNodeBasic{destination: {}, source: {}},
		Queues: []test_utils.TestQueueBasic{{Name: queue, DeservedGPUs: 4}},
		TestDRAObjects: dra_fake.TestDRAObjects{
			DeviceClasses: []string{"nvidia.com/gpu"},
			ResourceSlices: []*dra_fake.TestResourceSlice{
				{Name: "destination-gpus", NodeName: destination, DeviceClassName: "nvidia.com/gpu", Count: 1},
				{Name: "source-gpus", NodeName: source, DeviceClassName: "nvidia.com/gpu", Count: 3},
			},
		},
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{}},
	}
	addJob := func(name string, status pod_status.PodStatus, node, device string) {
		claim := dra_fake.NewTestResourceClaim(name+"-claim", namespace, queue).GeneratedFor(name + "-0")
		if node != "" {
			claim.WithAllocation(node, device, name+"-0")
		}
		task := &tasks_fake.TestTaskBasic{
			State: status, NodeName: node,
			ResourceClaimTemplates: map[string]string{"gpu-template": claim.Name},
		}
		if status == pod_status.Pending {
			task.NodeAffinityNames = []string{source}
		}
		fixture.Jobs = append(fixture.Jobs, &jobs_fake.TestJobBasic{
			Name: name, Namespace: namespace, QueueName: queue, Priority: constants.PriorityTrainNumber,
			Tasks: []*tasks_fake.TestTaskBasic{task},
		})
		fixture.ResourceClaims = append(fixture.ResourceClaims, claim)
	}
	addJob("destination-holder", pod_status.Releasing, destination, "0")
	addJob("source-holder", pod_status.Releasing, source, "0")
	addJob("source-victim-a", pod_status.Running, source, "1")
	addJob("source-victim-b", pod_status.Running, source, "2")
	addJob("waiter-a", pod_status.Pending, "", "")
	addJob("waiter-b", pod_status.Pending, "", "")
	addJob("waiter-c", pod_status.Pending, "", "")

	session := test_utils.BuildSession(fixture, gomock.NewController(t))
	var evictions []string
	var pipelines int
	mockCache := session.Cache.(*cache.MockCache)
	mockCache.EXPECT().TaskPipelined(gomock.Any(), gomock.Any(), gomock.Any()).
		Do(func(_ *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, _ string) { pipelines++ }).AnyTimes()
	mockCache.EXPECT().Evict(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(pod *v1.Pod, _ *podgroup_info.PodGroupInfo, _ eviction_info.EvictionMetadata, _ string) error {
			evictions = append(evictions, pod.Name)
			return nil
		}).AnyTimes()

	allocate.New().Execute(session)
	require.Equal(t, 1, pipelines, "allocate must consume the only releasing GPU on the source node")
	require.Empty(t, evictions)
	consolidation.New().Execute(session)

	var destinationVictims []string
	for _, job := range session.ClusterInfo.PodGroupInfos {
		for _, task := range job.GetAllPodsMap() {
			if task.Status != pod_status.Pipelined || task.NodeName != destination {
				continue
			}
			allocation := task.ResourceClaimInfo["gpu-template"]
			require.NotNil(t, allocation)
			require.NotNil(t, allocation.Allocation)
			require.Len(t, allocation.Allocation.Devices.Results, 1)
			device := allocation.Allocation.Devices.Results[0]
			require.Equal(t, destination, device.Pool)
			require.Equal(t, "0", device.Device)
			destinationVictims = append(destinationVictims, task.Name)
		}
	}
	assert.LessOrEqual(t, len(destinationVictims), 1, "overlapping placements on the exclusive destination GPU: %v", destinationVictims)
	assert.LessOrEqual(t, len(evictions), 1, "one destination GPU can accommodate at most one evicted victim: %v", evictions)
}
