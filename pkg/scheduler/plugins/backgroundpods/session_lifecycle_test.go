// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package backgroundpods_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/backgroundpods"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/numa"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/reflectjoborder"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/api/constants"
)

// A cycle with no pending work must leave background pods running, even when NUMA opens later.
// NUMA topology also checks that virtual eviction releases the pod's recorded zone capacity.
func TestBackgroundPodsWithNuma(t *testing.T) {
	for _, topology := range []bool{false, true} {
		name := "without_topology"
		if topology {
			name = "with_topology"
		}
		t.Run(name, func(t *testing.T) {
			for _, order := range [][]string{{backgroundpods.Name, "numa"}, {"numa", backgroundpods.Name}} {
				t.Run(strings.Join(order, "_then_"), func(t *testing.T) {
					ssn := buildSession(t, []*jobs_fake.TestJobBasic{
						backgroundJob("background-job", 3),
						userJob("user-job", 3, pod_status.Running),
					})
					node := ssn.ClusterInfo.Nodes[nodeName]
					if topology {
						podByName(t, ssn, "background-job-0").Pod.Annotations[constants.NumaPlacementObserved] =
							`[{"zone":"zone-0","amount":{"nvidia.com/gpu":"3"}}]`
						podByName(t, ssn, "user-job-0").Pod.Annotations[constants.NumaPlacementObserved] =
							`[{"zone":"zone-1","amount":{"nvidia.com/gpu":"3"}}]`
						gpus := map[v1.ResourceName]string{constants.NvidiaGpuResource: "4"}
						node.NumaTopology = nodes_fake.NewNumaTopologyWithMap(
							node_info.TopologyPolicyRestricted, node_info.TopologyScopePod, ssn.ClusterInfo.ResourceVectorMap,
							nodes_fake.NewNumaZone("zone-0", gpus), nodes_fake.NewNumaZone("zone-1", gpus))
					}

					framework.RegisterPluginBuilder(backgroundpods.Name, backgroundpods.New)
					framework.RegisterPluginBuilder("numa", numa.New)
					schedulerCache := cache.NewMockCache(gomock.NewController(t))
					schedulerCache.EXPECT().Snapshot().Return(ssn.ClusterInfo, nil)
					schedulerCache.EXPECT().RecordJobStatusEvent(gomock.Any(), gomock.Any()).AnyTimes()
					schedulerCache.EXPECT().WaitForWorkers(gomock.Any())
					// No Cache.Evict expectation: a real eviction is a regression.
					config := &conf.SchedulerConfiguration{Actions: "allocate", Tiers: []conf.Tier{{
						Plugins: []conf.PluginOption{{Name: order[0]}, {Name: order[1]}},
					}}}
					opened, err := framework.OpenSession(schedulerCache, config, &conf.SchedulerParams{}, t.Name(), http.NewServeMux())
					require.NoError(t, err)
					require.Equal(t, pod_status.Releasing, podByName(t, opened, "background-job-0").Status)
					if topology {
						require.Equal(t, 4.0, node.NumaTopology.Zones[0].Available.Get(resource_info.GPUIndex),
							"the background pod's NUMA zone must be available to scheduling actions")
					}
					allocate.New().Execute(opened)
					framework.CloseSession(opened)

					require.Equal(t, pod_status.Running, podByName(t, ssn, "background-job-0").Status)
					require.Zero(t, node.ReleasingVector.Get(resource_info.GPUIndex))
					if topology {
						for _, zone := range node.NumaTopology.Zones {
							require.Equal(t, 1.0, zone.Available.Get(resource_info.GPUIndex))
						}
					}
				})
			}
		})
	}
}

func TestJobOrderReflectsBackgroundEviction(t *testing.T) {
	jobs := []*jobs_fake.TestJobBasic{
		backgroundJob("background-job", 3),
		userJob("running-b", 1, pod_status.Running),
		pendingUserJob("pending-a", 1, nil),
		pendingUserJob("pending-b", 1, nil),
	}
	for i, queue := range []string{"queue-a", "queue-b", "queue-a", "queue-b"} {
		jobs[i].QueueName = queue
	}
	test_utils.InitTestingInfrastructure()
	ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
		Name: t.Name(), Jobs: jobs,
		Nodes: map[string]nodes_fake.TestNodeBasic{nodeName: nodeInZone(nodeName)},
		Queues: []test_utils.TestQueueBasic{
			{Name: "queue-a", DeservedGPUs: 4, GPUOverQuotaWeight: 1},
			{Name: "queue-b", DeservedGPUs: 4, GPUOverQuotaWeight: 1},
		},
	}, gomock.NewController(t))
	podByName(t, ssn, "background-job-0").Pod.Labels[backgroundLabel] = "true"

	reflected := reflectjoborder.New(nil).(*reflectjoborder.JobOrderPlugin)
	original, found := framework.GetPluginBuilder("reflectjoborder")
	require.True(t, found)
	framework.RegisterPluginBuilder("reflectjoborder", func(framework.PluginArguments) framework.Plugin { return reflected })
	t.Cleanup(func() { framework.RegisterPluginBuilder("reflectjoborder", original) })
	schedulerCache := cache.NewMockCache(gomock.NewController(t))
	schedulerCache.EXPECT().Snapshot().Return(ssn.ClusterInfo, nil)
	schedulerCache.EXPECT().WaitForWorkers(gomock.Any())
	config := &conf.SchedulerConfiguration{Tiers: []conf.Tier{{
		Plugins: []conf.PluginOption{{Name: "proportion"}, {Name: backgroundpods.Name}, {Name: "reflectjoborder"}},
	}}}
	opened, err := framework.OpenSession(schedulerCache, config, &conf.SchedulerParams{}, t.Name(), http.NewServeMux())
	require.NoError(t, err)
	defer framework.CloseSession(opened)

	order := reflected.ReflectJobOrder.GlobalOrder
	require.Len(t, order, 2)
	require.Contains(t, string(order[0].ID), "pending-a",
		"background usage must not push queue-a behind queue-b")
}
