// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package persistent_pipelines

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/dra_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
)

// The known downside of saving only the node: pods that wait on one node pick their devices again in every cycle, in
// restore order. A pod that fits any device can take the only one that suits a pod placed after it.
func TestMixedDevicesDependOnTheOrder(t *testing.T) {
	// mixedCluster has a "big" and a "small" device, both held by terminating pods. flexible waits for any device, and
	// was placed when only the small one could be evicted. picky needs the big one.
	mixedCluster := func(t *testing.T, pickyPriority int32) *cluster {
		c := draCluster(t, 2)
		c.topology.ResourceSlices[0].Models = []string{"big", "small"}
		c.addDRAJob("on-big", high+20, "0")
		c.addDRAJob("on-small", low, "1")
		c.addDRAJob("flexible", high, "")
		ssn := c.cycle()
		require.Equal(t, "1", heldDevice(ssn, "flexible"))

		c.topology.Jobs[0].Priority = low
		c.addDRAJob("picky", pickyPriority, "")
		c.topology.ResourceClaims[3].Model = "big"
		ssn = c.cycle()
		require.Equal(t, "0", heldDevice(ssn, "picky"))
		c.expect("both are saved", states{"flexible-0": "saved@node0", "picky-0": "saved@node0"})
		require.Equal(t, 2, c.evictions)
		return c
	}

	t.Run("the picky pod is placed first", func(t *testing.T) {
		c := mixedCluster(t, high+10)
		for range 2 {
			c.cycle()
		}
		c.expect("both keep waiting", states{"flexible-0": "saved@node0", "picky-0": "saved@node0"})
		c.finish("on-big-0", "on-small-0")
		c.cycle()
		c.expect("both start", states{"flexible-0": "running@node0", "picky-0": "running@node0"})
		require.Equal(t, "0", c.device("picky"))
		require.Equal(t, 2, c.evictions)
	})

	t.Run("the flexible pod is placed first", func(t *testing.T) {
		c := mixedCluster(t, high-5)
		ssn := c.cycle()
		require.Equal(t, "0", heldDevice(ssn, "flexible"))
		c.expect("the picky pod loses its place", states{"flexible-0": "saved@node0", "picky-0": "pending"})

		c.finish("on-big-0", "on-small-0")
		for range 2 {
			c.cycle()
		}
		c.expect("it stays pending next to the idle small device", states{"flexible-0": "running@node0", "picky-0": "pending"})
		require.Equal(t, "0", c.device("flexible"))
	})
}

// The same downside with equal GPUs: a pod that waits for a part of a shared GPU can take a whole GPU instead.
func TestSharedGPUNextToAWholeGPU(t *testing.T) {
	for _, test := range []struct {
		gpuOrder string
		want     states
	}{
		{"gpupack", states{"half-0": "saved@node0", "whole-0": "running@node0"}},
		{"gpuspread", states{"half-0": "running@node0", "whole-0": "pending"}},
	} {
		t.Run(test.gpuOrder, func(t *testing.T) {
			c := newCluster(t, true, test_utils.TestTopologyBasic{
				Nodes:  nodes(map[string]int{"node0": 2}),
				Queues: oneQueue(4),
				Jobs: []*jobs_fake.TestJobBasic{
					onGroups(job("neighbor", "a", high, 0.5, "node0"), "gpu-a"),
					onGroups(job("victim-half", "a", low, 0.5, "node0"), "gpu-a"), job("victim-whole", "a", low, 1, "node0"),
					job("half", "a", high, 0.5, ""), job("whole", "a", mid, 1, ""),
				},
			})
			config := &conf.SchedulerConfiguration{Actions: "allocate", Tiers: []conf.Tier{{}}}
			for _, plugin := range test_utils.BuildSchedulerConfig(c.topology).Tiers[0].Plugins {
				if plugin.Name == "gpupack" {
					plugin.Name = test.gpuOrder
				}
				config.Tiers[0].Plugins = append(config.Tiers[0].Plugins, conf.PluginOption{Name: plugin.Name})
			}
			c.topology.Mocks.SchedulerConf = config
			c.task("victim-half-0").State, c.task("victim-whole-0").State = pod_status.Releasing, pod_status.Releasing
			c.saveOn("half-0", "node0")
			c.saveOn("whole-0", "node0")

			c.finish("victim-whole-0")
			c.cycle()
			c.expect("the whole GPU is free", test.want)
		})
	}
}

// Restore places gang-0 on the first device and then drops the gang, so the other pod takes that device. When allocate
// places the gang again, gang-0 must get another one.
func TestDroppedGangDoesNotKeepItsDevices(t *testing.T) {
	c := draCluster(t, 2, job("gang", "a", high, 1, "", ""), job("other", "a", mid, 1, ""))
	c.topology.ExtendedResources = map[v1.ResourceName]string{"nvidia.com/gpu": "nvidia.com/gpu"}
	c.topology.Nodes["node1"] = nodes_fake.TestNodeBasic{}
	c.topology.ResourceSlices = append(c.topology.ResourceSlices, &dra_fake.TestResourceSlice{
		Name: "more-gpus", NodeName: "node1", DeviceClassName: "nvidia.com/gpu", Count: 1})
	c.saveOn("gang-0", "node0")
	c.saveOn("gang-1", "lost-node")
	c.saveOn("other-0", "node0")
	c.cycle()

	users := map[string]string{}
	for _, claim := range c.topology.ResourceClaims {
		device := claim.ClaimStatus.Allocation.Devices.Results[0]
		id := fmt.Sprintf("%s/%s", device.Pool, device.Device)
		require.Empty(t, users[id], "device %s has two users", id)
		users[id] = claim.OwnerPodName
	}
	require.Len(t, users, 3)
	for _, uid := range []common_info.PodID{"gang-0", "gang-1", "other-0"} {
		require.Equal(t, pod_status.Running, c.task(uid).State)
	}
}
