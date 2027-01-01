// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package persistent_pipelines

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	featuregates "github.com/kai-scheduler/KAI-scheduler/pkg/common/feature_gates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/dra_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func onGroups(j *jobs_fake.TestJobBasic, groups ...string) *jobs_fake.TestJobBasic {
	j.Tasks[0].GPUGroups = groups
	return j
}

func TestSharedGPUWaitsForItsGroup(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 1}),
		Queues: oneQueue(4),
		Jobs: []*jobs_fake.TestJobBasic{
			onGroups(job("victim", "a", low, 0.5, "node0"), "gpu-a"),
			onGroups(job("neighbor", "a", high, 0.5, "node0"), "gpu-a"),
			job("requester", "a", high, 0.5, ""),
		},
	})
	c.cycle()
	c.topology.Jobs = append(c.topology.Jobs, job("other", "a", low, 0.5, ""))
	for range 2 {
		ssn := c.cycle()
		require.Equal(t, []string{"gpu-a"}, inSession(ssn, "requester", "requester-0").GPUGroupIDs())
	}
	require.Equal(t, 1, c.saves)
	c.expect("waiting", states{"requester-0": "saved@node0", "neighbor-0": "running@node0"})
	c.finish("victim-0")
	c.cycle()
	c.expect("bound", states{"requester-0": "running@node0", "other-0": "pending"})
	require.Equal(t, []string{"gpu-a"}, c.task("requester-0").GPUGroups)
	require.Equal(t, 1, c.evictions)
}

func TestSharedGPUWhoseUsersAllLeave(t *testing.T) {
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 1}),
		Queues: oneQueue(4),
		Jobs: []*jobs_fake.TestJobBasic{
			onGroups(job("victim", "a", low, 0.5, "node0"), "gpu-a"),
			onGroups(job("neighbor", "a", high, 0.5, "node0"), "gpu-a"),
			job("requester", "a", high, 0.5, ""),
		},
	})
	c.cycle()
	c.expect("saved", states{"requester-0": "saved@node0"})

	// The neighbor is deleted by its user, so nobody keeps the shared GPU anymore.
	c.task("neighbor-0").State = pod_status.Releasing
	c.cycle()
	c.expect("still saved", states{"requester-0": "saved@node0"})
	c.finish("victim-0", "neighbor-0")
	c.cycle()
	c.expect("bound", states{"requester-0": "running@node0"})
	require.Equal(t, 1, c.evictions)
}

func TestSharedGPUsMadeFromWholeGPUs(t *testing.T) {
	halves := job("halves", "a", high, 0.5, "", "", "", "")
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 2}),
		Queues: oneQueue(4),
		Jobs: []*jobs_fake.TestJobBasic{
			job("victim-a", "a", low, 1, "node0"), job("victim-b", "a", low, 1, "node0"), halves,
		},
	})
	groups := map[string]bool{}
	for range 3 {
		ssn := c.cycle()
		for _, task := range ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("", "halves")].GetAllPodsMap() {
			groups[task.GPUGroupIDs()[0]] = true
		}
	}
	require.Len(t, c.requests, 4, "two GPUs hold the gang")
	require.Len(t, groups, 6, "the two new GPU groups get new IDs in every cycle")
	require.Equal(t, 4, c.saves, "but the placements are not saved again")
	c.finish("victim-a-0", "victim-b-0")
	c.cycle()
	used := map[string]int{}
	for _, task := range halves.Tasks {
		require.Equal(t, pod_status.Running, task.State)
		used[task.GPUGroups[0]]++
	}
	require.Len(t, used, 2)
	for _, users := range used {
		require.Equal(t, 2, users)
	}
}

func TestPodWithSeveralSharedGPUs(t *testing.T) {
	requester := job("requester", "a", high, 0.5, "")
	requester.RequiredMultiFractionDevicesPerTask = ptr.To(uint64(2))
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes:  nodes(map[string]int{"node0": 2}),
		Queues: oneQueue(4),
		Jobs: []*jobs_fake.TestJobBasic{
			onGroups(job("neighbor", "a", high, 0.5, "node0"), "gpu-a"), job("victim", "a", low, 1, "node0"), requester,
		},
	})
	for range 3 {
		ssn := c.cycle()
		groups := inSession(ssn, "requester", "requester-0").GPUGroupIDs()
		require.Len(t, groups, 2)
		require.Contains(t, groups, "gpu-a")
	}
	c.expect("waiting", states{"requester-0": "saved@node0", "victim-0": "terminating@node0"})
	require.Equal(t, 1, c.saves)
	c.finish("victim-0")
	c.cycle()
	c.expect("bound", states{"requester-0": "running@node0"})
	require.Contains(t, c.task("requester-0").GPUGroups, "gpu-a")
}

// Assumption (b): the received GPUs are not saved. They are computed again, and match what a pod gets today.
func TestReceivedGPUsAreRecomputed(t *testing.T) {
	mig := map[v1.ResourceName]int{"nvidia.com/mig-1g.10gb": 1}
	jobsOf := func(set func(j *jobs_fake.TestJobBasic)) []*jobs_fake.TestJobBasic {
		result := []*jobs_fake.TestJobBasic{job("victim", "a", low, 0, "node0"), job("requester", "a", high, 0, "")}
		for _, j := range result {
			set(j)
		}
		return result
	}
	gpuNode := nodes_fake.TestNodeBasic{GPUs: 1}
	for name, test := range map[string]struct {
		node nodes_fake.TestNodeBasic
		jobs []*jobs_fake.TestJobBasic
		want string
	}{
		"whole GPU": {gpuNode, jobsOf(func(j *jobs_fake.TestJobBasic) { j.RequiredGPUsPerTask = 1 }), "Regular 1 x 1.00"},
		"fraction":  {gpuNode, jobsOf(func(j *jobs_fake.TestJobBasic) { j.RequiredGPUsPerTask = 0.6 }), "Fraction 1 x 0.60"},
		"GPU memory": {gpuNode, []*jobs_fake.TestJobBasic{job("victim", "a", low, 1, "node0"),
			{Name: "requester", QueueName: "a", Priority: high, RequiredGpuMemory: 60,
				Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}}}, "Fraction 1 x 0.60"},
		"MIG": {nodes_fake.TestNodeBasic{GPUs: 1, MigStrategy: node_info.MigStrategyMixed, MigInstances: mig},
			jobsOf(func(j *jobs_fake.TestJobBasic) { j.Tasks[0].RequiredMigInstances = mig }), "MigInstance 0 x 0.00"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t, true, test_utils.TestTopologyBasic{
				Nodes: map[string]nodes_fake.TestNodeBasic{"node0": test.node}, Queues: oneQueue(8), Jobs: test.jobs})
			for range 2 {
				c.cycle()
			}
			c.expect("waiting", states{"requester-0": "saved@node0", "victim-0": "terminating@node0"})
			c.finish("victim-0")
			c.cycle()
			c.expect("bound", states{"requester-0": "running@node0"})
			require.Equal(t, test.want, c.received["requester-0"])

			// The same pod placed by allocate, without a saved placement.
			c.task("requester-0").State, c.task("requester-0").NodeName, c.task("requester-0").GPUGroups =
				pod_status.Pending, "", nil
			c.persistent = false
			c.cycle()
			require.Equal(t, test.want, c.received["requester-0"])
		})
	}
}

func draCluster(t testing.TB, devices int, jobs ...*jobs_fake.TestJobBasic) *cluster {
	featuregates.SetDynamicResourcesEnabledForTest(true)
	t.Cleanup(func() { featuregates.SetDynamicResourcesEnabledForTest(false) })
	topology := test_utils.TestTopologyBasic{
		Nodes:  map[string]nodes_fake.TestNodeBasic{"node0": {}},
		Queues: oneQueue(8),
		Jobs:   jobs,
		TestDRAObjects: dra_fake.TestDRAObjects{
			DeviceClasses: []string{"nvidia.com/gpu"},
			ResourceSlices: []*dra_fake.TestResourceSlice{
				{Name: "gpus", NodeName: "node0", DeviceClassName: "nvidia.com/gpu", Count: devices},
			},
		},
	}
	return newCluster(t, true, topology)
}

// addDRAJob adds a pod with a generated claim for one device, running on device if it is not empty.
func (c *cluster) addDRAJob(name string, priority int32, device string) {
	claim := dra_fake.NewTestResourceClaim(name+"-claim", "test", "a").GeneratedFor(name + "-0")
	node := ""
	if device != "" {
		node = "node0"
		claim.WithAllocation(node, device, name+"-0")
	}
	j := job(name, "a", priority, 0, node)
	j.Namespace = "test"
	j.Tasks[0].ResourceClaimTemplates = map[string]string{"gpu": claim.Name}
	c.topology.Jobs = append(c.topology.Jobs, j)
	c.topology.ResourceClaims = append(c.topology.ResourceClaims, claim)
}

func (c *cluster) device(name string) string {
	for _, claim := range c.topology.ResourceClaims {
		if claim.Name == name+"-claim" && claim.ClaimStatus != nil && claim.ClaimStatus.Allocation != nil {
			return claim.ClaimStatus.Allocation.Devices.Results[0].Device
		}
	}
	return ""
}

func TestDRAClaimsWaitForTheirDevices(t *testing.T) {
	c := draCluster(t, 2)
	c.addDRAJob("victim-a", low, "0")
	c.addDRAJob("victim-b", low, "1")
	c.addDRAJob("first", high, "")
	c.addDRAJob("second", high, "")
	for range 3 {
		ssn := c.cycle()
		require.ElementsMatch(t, []string{"0", "1"}, []string{heldDevice(ssn, "first"), heldDevice(ssn, "second")})
	}
	c.expect("waiting", states{"first-0": "saved@node0", "second-0": "saved@node0"})
	require.Equal(t, 2, c.saves)

	c.addDRAJob("other", low, "")
	c.finish("victim-a-0", "victim-b-0")
	c.cycle()
	c.expect("bound", states{"first-0": "running@node0", "second-0": "running@node0", "other-0": "pending"})
	require.ElementsMatch(t, []string{"0", "1"}, []string{c.device("first"), c.device("second")})
	require.Equal(t, 2, c.evictions)
}

// Only the node is saved, so the pod starts on any device of it that becomes free.
func TestDRAClaimTakesAnIdleDevice(t *testing.T) {
	c := draCluster(t, 2)
	c.addDRAJob("victim", low, "0")
	c.addDRAJob("neighbor", high, "1")
	c.addDRAJob("requester", high, "")
	ssn := c.cycle()
	require.Equal(t, "0", heldDevice(ssn, "requester"))
	c.finish("neighbor-0")
	c.cycle()
	c.expect("starts on the idle device", states{"requester-0": "running@node0", "victim-0": "terminating@node0"})
	require.Equal(t, "1", c.device("requester"))
	require.Empty(t, c.requests)
}

// The device the pod waits for is taken by a pod that does not go through KAI, while another device becomes free.
func TestDRAClaimWhoseDeviceIsLost(t *testing.T) {
	c := draCluster(t, 2)
	c.addDRAJob("neighbor", high, "0")
	c.addDRAJob("victim", low, "1")
	c.addDRAJob("requester", high, "")
	ssn := c.cycle()
	require.Equal(t, "1", heldDevice(ssn, "requester"))
	c.finish("victim-0")
	c.addDRAJob("static", high, "1")
	c.task("neighbor-0").State = pod_status.Releasing
	ssn = c.cycle()
	c.expect("the node still has room once the neighbor leaves", states{"requester-0": "saved@node0"})
	require.Equal(t, "0", heldDevice(ssn, "requester"))
	require.Equal(t, 1, c.saves)
	c.finish("neighbor-0")
	c.cycle()
	c.expect("bound", states{"requester-0": "running@node0"})
}

// GPUs requested as nvidia.com/gpu, on a node that only offers them through DRA.
func TestExtendedResourcesWaitForTheirDevices(t *testing.T) {
	victim, neighbor := job("victim", "a", low, 1, "node0"), job("neighbor", "a", high, 1, "node0")
	requester := job("requester", "a", high, 1, "")
	c := draCluster(t, 2, victim, neighbor, requester)
	c.topology.ExtendedResources = map[v1.ResourceName]string{"nvidia.com/gpu": "nvidia.com/gpu"}
	for i, name := range []string{"victim", "neighbor"} {
		claim := dra_fake.NewTestResourceClaim(name+"-claim", "", "a").GeneratedFor(name+"-0").
			WithAllocation("node0", strconv.Itoa(i), name+"-0")
		claim.ForExtendedResource = true
		c.topology.ResourceClaims = append(c.topology.ResourceClaims, claim)
	}
	for range 3 {
		ssn := c.cycle()
		extended := inSession(ssn, "requester", "requester-0").ExtendedResourceClaimAllocation()
		require.NotNil(t, extended)
		require.Equal(t, "0", extended.Allocation.Devices.Results[0].Device)
	}
	c.expect("waiting", states{"requester-0": "saved@node0", "victim-0": "terminating@node0"})
	require.Equal(t, 1, c.saves)

	c.finish("victim-0")
	c.topology.Jobs = append(c.topology.Jobs, job("other", "a", low, 1, ""))
	c.cycle()
	c.expect("bound", states{"requester-0": "running@node0", "other-0": "pending"})
	require.Equal(t, 1, c.evictions)
	claim := c.topology.ResourceClaims[len(c.topology.ResourceClaims)-1]
	require.Equal(t, "requester-0", claim.OwnerPodName)
	require.Equal(t, "0", claim.ClaimStatus.Allocation.Devices.Results[0].Device)
}

func TestNUMAZonesArePredictedAgain(t *testing.T) {
	cpu := func(amount string) map[v1.ResourceName]string {
		return map[v1.ResourceName]string{v1.ResourceCPU: amount}
	}
	numaJob := func(name string, priority int32, zone string) *jobs_fake.TestJobBasic {
		j := &jobs_fake.TestJobBasic{Name: name, QueueName: "a", Priority: priority, RequiredCPUsPerTask: 3,
			QOSClass: v1.PodQOSGuaranteed, Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}}
		if zone != "" {
			j.Tasks[0].State, j.Tasks[0].NodeName = pod_status.Running, "node0"
			j.Tasks[0].Annotations = nodes_fake.NumaObservedPlacementAnnotation(
				map[string]map[v1.ResourceName]string{zone: cpu("3")})
		}
		return j
	}
	c := newCluster(t, true, test_utils.TestTopologyBasic{
		Nodes: map[string]nodes_fake.TestNodeBasic{
			"node0": {CPUMillis: 1000, CPUMemory: 1e12, NumaTopology: nodes_fake.NewNumaTopology(
				node_info.TopologyPolicySingleNUMANode, node_info.TopologyScopePod,
				nodes_fake.NewNumaZoneWithAllocatable("zone-0", cpu("4"), cpu("1")),
				nodes_fake.NewNumaZoneWithAllocatable("zone-1", cpu("4"), cpu("1")),
			)},
		},
		Queues: []test_utils.TestQueueBasic{{Name: "a",
			DeservedCPUs: test_utils.CreateFloat64Pointer(1e5), DeservedMemory: test_utils.CreateFloat64Pointer(1e12)}},
		Jobs: []*jobs_fake.TestJobBasic{
			numaJob("victim", low-1, "zone-0"), numaJob("neighbor", low, "zone-1"), numaJob("requester", high, ""),
		},
	})
	ssn := c.cycle()
	c.expect("saved", states{"victim-0": "terminating@node0", "requester-0": "saved@node0"})
	require.Zero(t, inSession(ssn, "requester", "requester-0").NUMAPlacement.Zones[0].ZoneIndex)
	c.cycle()
	c.expect("waiting", states{"requester-0": "saved@node0"})

	c.finish("neighbor-0")
	c.cycle()
	c.expect("the other zone is free", states{"victim-0": "terminating@node0", "requester-0": "running@node0"})
}
