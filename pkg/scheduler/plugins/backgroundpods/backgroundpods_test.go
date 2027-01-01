// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package backgroundpods_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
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
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	"github.com/kai-scheduler/api/constants"
)

const (
	backgroundLabel = "kai.scheduler/background"
	nodeName        = "node-0"
	otherNodeName   = "node-1"
	hostnameKey     = "kubernetes.io/hostname"
	zoneKey         = "topology.kubernetes.io/zone"
	zoneName        = "zone-0"
)

var maintenanceLabels = map[string]string{"tier": "maintenance"}

// buildSession assembles a single 8-GPU node holding the given jobs, and labels every pod whose
// job name starts with "background" so the plugin's default selector matches it.
func buildSession(t *testing.T, jobs []*jobs_fake.TestJobBasic) *framework.Session {
	t.Helper()
	return buildSessionOnNodes(t, jobs, map[string]nodes_fake.TestNodeBasic{
		nodeName: nodeInZone(nodeName),
	})
}

// nodeInZone is an 8-GPU node labelled for both hostname and zone topology keys.
func nodeInZone(name string) nodes_fake.TestNodeBasic {
	return nodes_fake.TestNodeBasic{
		GPUs:   8,
		Labels: map[string]string{hostnameKey: name, zoneKey: zoneName},
	}
}

func buildSessionOnNodes(
	t *testing.T, jobs []*jobs_fake.TestJobBasic, nodes map[string]nodes_fake.TestNodeBasic,
) *framework.Session {
	t.Helper()
	test_utils.InitTestingInfrastructure()

	topology := test_utils.TestTopologyBasic{
		Name:  t.Name(),
		Jobs:  jobs,
		Nodes: nodes,
		Queues: []test_utils.TestQueueBasic{
			{Name: "queue", DeservedGPUs: 8, GPUOverQuotaWeight: 1},
		},
		Mocks: &test_utils.TestMock{
			CacheRequirements: &test_utils.CacheMocking{NumberOfCacheEvictions: 10},
		},
	}

	ssn := test_utils.BuildSession(topology, gomock.NewController(t))

	for _, node := range ssn.ClusterInfo.Nodes {
		for _, podInfo := range node.PodInfos {
			if isBackgroundJob(podInfo.Pod.Annotations[constants.PodGroupAnnotationForPod]) {
				if podInfo.Pod.Labels == nil {
					podInfo.Pod.Labels = map[string]string{}
				}
				podInfo.Pod.Labels[backgroundLabel] = "true"
			}
		}
	}

	return ssn
}

func isBackgroundJob(jobID string) bool {
	return len(jobID) >= len("background") && jobID[:len("background")] == "background"
}

func backgroundJob(name string, gpus float64) *jobs_fake.TestJobBasic {
	return &jobs_fake.TestJobBasic{
		Name:                name,
		Namespace:           "default",
		QueueName:           "queue",
		RequiredGPUsPerTask: gpus,
		Tasks: []*tasks_fake.TestTaskBasic{
			{Name: name + "-0", State: pod_status.Running, NodeName: nodeName},
		},
	}
}

func userJob(name string, gpus float64, state pod_status.PodStatus) *jobs_fake.TestJobBasic {
	return &jobs_fake.TestJobBasic{
		Name:                name,
		Namespace:           "default",
		QueueName:           "queue",
		RequiredGPUsPerTask: gpus,
		Tasks: []*tasks_fake.TestTaskBasic{
			{Name: name + "-0", State: state, NodeName: nodeName},
		},
	}
}

// labelledBackgroundJob is a background job whose pod carries labels another pod can select on.
func labelledBackgroundJob(name string, gpus float64, podLabels map[string]string) *jobs_fake.TestJobBasic {
	job := backgroundJob(name, gpus)
	job.Tasks[0].PodAffinityLabels = podLabels
	return job
}

// pendingUserJob is a job that has not been placed yet, so allocating it during the session is an
// arrival on the node rather than something that was already there when the session opened.
func pendingUserJob(name string, gpus float64, antiAffineTo map[string]string) *jobs_fake.TestJobBasic {
	return pendingUserJobAt(name, gpus, antiAffineTo, hostnameKey)
}

func pendingUserJobAt(
	name string, gpus float64, antiAffineTo map[string]string, topologyKey string,
) *jobs_fake.TestJobBasic {
	job := userJob(name, gpus, pod_status.Pending)
	job.Tasks[0].NodeName = ""
	if antiAffineTo != nil {
		job.Tasks[0].PodAntiAffinitySelector = antiAffineTo
		job.Tasks[0].PodAntiAffinityTopologyKey = topologyKey
	}
	return job
}

// allocateOnNode places a pending task on the node the way an action would, so it lands in the
// node's pod list and inter-pod affinity index.
func allocateOnNode(t *testing.T, ssn *framework.Session, taskName, node string) {
	t.Helper()
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		for _, podInfo := range job.GetAllPodsMap() {
			if podInfo.Name != taskName {
				continue
			}
			require.NoError(t, ssn.Statement().Allocate(podInfo, node))
			return
		}
	}
	t.Fatalf("task %q not found in session", taskName)
}

func newPlugin() framework.Plugin {
	return backgroundpods.New(framework.PluginArguments{})
}

func podByName(t *testing.T, ssn *framework.Session, name string) *pod_info.PodInfo {
	t.Helper()
	for _, node := range ssn.ClusterInfo.Nodes {
		for _, podInfo := range node.PodInfos {
			if podInfo.Name == name {
				return podInfo
			}
		}
	}
	t.Fatalf("pod %q not found on any node", name)
	return nil
}

// TestVirtualEvictionReleasesCapacity checks that opening a session moves background capacity into
// the node's releasing vector, leaving idle untouched but the node fully available.
func TestVirtualEvictionReleasesCapacity(t *testing.T) {
	ssn := buildSession(t, []*jobs_fake.TestJobBasic{
		backgroundJob("background-job", 1),
	})
	node := ssn.ClusterInfo.Nodes[nodeName]

	require.Equal(t, 7.0, node.IdleVector.Get(resource_info.GPUIndex))
	require.Equal(t, 0.0, node.ReleasingVector.Get(resource_info.GPUIndex))

	newPlugin().OnSessionOpen(ssn)

	require.Equal(t, 7.0, node.IdleVector.Get(resource_info.GPUIndex),
		"idle should not change: the pod has not actually gone anywhere")
	require.Equal(t, 1.0, node.ReleasingVector.Get(resource_info.GPUIndex))
	require.Equal(t, 8.0, node.NonAllocatedResource("nvidia.com/gpu"),
		"the whole node should look available to the session")
	require.Equal(t, pod_status.Releasing, podByName(t, ssn, "background-job-0").Status)
}

// TestBackgroundPodRestoredWhenNodeHasRoom checks the common case: the session placed a workload
// that does not need the background pod's capacity, so it gets its place back.
func TestBackgroundPodRestoredWhenNodeHasRoom(t *testing.T) {
	ssn := buildSession(t, []*jobs_fake.TestJobBasic{
		backgroundJob("background-job", 1),
		userJob("user-job", 2, pod_status.Running),
	})
	node := ssn.ClusterInfo.Nodes[nodeName]

	plugin := newPlugin()
	plugin.OnSessionOpen(ssn)
	plugin.OnSessionClose(ssn)

	require.Equal(t, pod_status.Running, podByName(t, ssn, "background-job-0").Status,
		"background pod should be restored, not evicted")
	require.Equal(t, 5.0, node.IdleVector.Get(resource_info.GPUIndex))
	require.Equal(t, 0.0, node.ReleasingVector.Get(resource_info.GPUIndex))
}

// TestBackgroundPodEvictedWhenDisplaced checks that a background pod whose capacity was taken by a
// pipelined workload is evicted for real.
func TestBackgroundPodEvictedWhenDisplaced(t *testing.T) {
	ssn := buildSession(t, []*jobs_fake.TestJobBasic{
		backgroundJob("background-job", 1),
		userJob("user-job", 8, pod_status.Pipelined),
	})

	plugin := newPlugin()
	plugin.OnSessionOpen(ssn)

	node := ssn.ClusterInfo.Nodes[nodeName]
	require.Equal(t, 0.0, node.NonAllocatedResource("nvidia.com/gpu"),
		"the pipelined pod should have claimed everything the background pod was holding")

	plugin.OnSessionClose(ssn)

	require.Equal(t, pod_status.Releasing, podByName(t, ssn, "background-job-0").Status,
		"background pod should stay evicted")
}

// TestOnlyDisplacedBackgroundPodsAreEvicted checks that displacement is limited to what the
// workload actually needed: a 7-GPU pod on an 8-GPU node with two background pods costs one of
// them, not both.
func TestOnlyDisplacedBackgroundPodsAreEvicted(t *testing.T) {
	ssn := buildSession(t, []*jobs_fake.TestJobBasic{
		backgroundJob("background-a", 1),
		backgroundJob("background-b", 1),
		userJob("user-job", 7, pod_status.Pipelined),
	})

	plugin := newPlugin()
	plugin.OnSessionOpen(ssn)
	plugin.OnSessionClose(ssn)

	first := podByName(t, ssn, "background-a-0")
	second := podByName(t, ssn, "background-b-0")

	require.Equal(t, pod_status.Running, first.Status,
		"the first background pod in sort order should keep its place")
	require.Equal(t, pod_status.Releasing, second.Status,
		"only the second should be displaced")
}

// TestBackgroundPodEvictedWhenRestoreBreaksAntiAffinity covers the case the capacity check alone
// misses. The workload has a required anti-affinity against the background pod, fits in the node's
// idle capacity, and is allocated while the background pod is out of the node's affinity index, so
// nothing rejects it. Restoring the background pod would leave the two co-located, which kubelet
// does not enforce, so it must be evicted instead.
func TestBackgroundPodEvictedWhenRestoreBreaksAntiAffinity(t *testing.T) {
	ssn := buildSession(t, []*jobs_fake.TestJobBasic{
		labelledBackgroundJob("background-job", 1, maintenanceLabels),
		pendingUserJob("user-job", 2, maintenanceLabels),
	})

	plugin := newPlugin()
	plugin.OnSessionOpen(ssn)
	allocateOnNode(t, ssn, "user-job-0", nodeName)
	plugin.OnSessionClose(ssn)

	require.Equal(t, pod_status.Releasing, podByName(t, ssn, "background-job-0").Status,
		"restoring the background pod would violate the workload's required anti-affinity")
}

// TestBackgroundPodRestoredWhenArrivalHasNoConflict is the control for the test above: the same
// arrival without the anti-affinity term leaves the background pod in place.
func TestBackgroundPodRestoredWhenArrivalHasNoConflict(t *testing.T) {
	ssn := buildSession(t, []*jobs_fake.TestJobBasic{
		labelledBackgroundJob("background-job", 1, maintenanceLabels),
		pendingUserJob("user-job", 2, nil),
	})

	plugin := newPlugin()
	plugin.OnSessionOpen(ssn)
	allocateOnNode(t, ssn, "user-job-0", nodeName)
	plugin.OnSessionClose(ssn)

	require.Equal(t, pod_status.Running, podByName(t, ssn, "background-job-0").Status,
		"nothing on the node conflicts, so the background pod keeps its place")
}

// TestBackgroundPodEvictedWhenArrivalIsOnAnotherNode covers an anti-affinity term whose topology
// key is wider than the hostname. The workload lands on a different node in the same zone, so the
// background pod's own node receives nothing, yet restoring it violates the term.
func TestBackgroundPodEvictedWhenArrivalIsOnAnotherNode(t *testing.T) {
	ssn := buildSessionOnNodes(t,
		[]*jobs_fake.TestJobBasic{
			labelledBackgroundJob("background-job", 1, maintenanceLabels),
			pendingUserJobAt("user-job", 2, maintenanceLabels, zoneKey),
		},
		map[string]nodes_fake.TestNodeBasic{
			nodeName:      nodeInZone(nodeName),
			otherNodeName: nodeInZone(otherNodeName),
		})

	plugin := newPlugin()
	plugin.OnSessionOpen(ssn)
	allocateOnNode(t, ssn, "user-job-0", otherNodeName)
	plugin.OnSessionClose(ssn)

	require.Equal(t, pod_status.Releasing, podByName(t, ssn, "background-job-0").Status,
		"the zone-level anti-affinity is violated by restoring, even though the node itself was untouched")
}

// TestUnlabelledPodsAreIgnored checks that the plugin does not touch pods the selector misses.
func TestUnlabelledPodsAreIgnored(t *testing.T) {
	ssn := buildSession(t, []*jobs_fake.TestJobBasic{
		userJob("user-job", 1, pod_status.Running),
	})
	node := ssn.ClusterInfo.Nodes[nodeName]

	plugin := newPlugin()
	plugin.OnSessionOpen(ssn)

	require.Equal(t, 0.0, node.ReleasingVector.Get(resource_info.GPUIndex))
	require.Equal(t, pod_status.Running, podByName(t, ssn, "user-job-0").Status)

	plugin.OnSessionClose(ssn)
	require.Equal(t, pod_status.Running, podByName(t, ssn, "user-job-0").Status)
}

// TestCustomSelector checks that the label selector is configurable.
func TestCustomSelector(t *testing.T) {
	ssn := buildSession(t, []*jobs_fake.TestJobBasic{
		backgroundJob("background-job", 1),
	})
	node := ssn.ClusterInfo.Nodes[nodeName]

	plugin := backgroundpods.New(framework.PluginArguments{"labelSelector": "some.other/label=yes"})
	plugin.OnSessionOpen(ssn)

	require.Equal(t, 0.0, node.ReleasingVector.Get(resource_info.GPUIndex),
		"a selector that matches nothing should evict nothing")
}

// TestIdleBackgroundPodIsLeftAloneInAnyPluginOrder runs whole sessions in which nothing needs the background pod's
// capacity. The numa plugin has to be live at both ends: it must see the virtual eviction, or it still counts the pod
// and finds no zone for it, and it must not be closed yet when the pod is restored.
func TestIdleBackgroundPodIsLeftAloneInAnyPluginOrder(t *testing.T) {
	framework.RegisterPluginBuilder(backgroundpods.Name, backgroundpods.New)
	framework.RegisterPluginBuilder("numa", numa.New)

	for _, order := range [][]string{{backgroundpods.Name, "numa"}, {"numa", backgroundpods.Name}} {
		t.Run(strings.Join(order, " before "), func(t *testing.T) {
			// Each NUMA zone has 4 GPUs, 3 of them in use.
			ssn := buildSession(t, []*jobs_fake.TestJobBasic{
				backgroundJob("background-job", 3),
				userJob("user-job", 3, pod_status.Running),
			})
			observePlacement(podByName(t, ssn, "background-job-0"), "node-0")
			observePlacement(podByName(t, ssn, "user-job-0"), "node-1")
			gpus := map[v1.ResourceName]string{constants.NvidiaGpuResource: "4"}
			ssn.ClusterInfo.Nodes[nodeName].NumaTopology = nodes_fake.NewNumaTopologyWithMap(
				node_info.TopologyPolicyRestricted, node_info.TopologyScopePod, ssn.ClusterInfo.ResourceVectorMap,
				nodes_fake.NewNumaZone("node-0", gpus), nodes_fake.NewNumaZone("node-1", gpus))

			schedulerCache := cache.NewMockCache(gomock.NewController(t)) // fails the test on an eviction
			schedulerCache.EXPECT().Snapshot().Return(ssn.ClusterInfo, nil)
			schedulerCache.EXPECT().RecordJobStatusEvent(gomock.Any(), gomock.Any()).AnyTimes()
			schedulerCache.EXPECT().WaitForWorkers(gomock.Any())

			config := &conf.SchedulerConfiguration{Actions: "allocate", Tiers: []conf.Tier{{
				Plugins: []conf.PluginOption{{Name: order[0]}, {Name: order[1]}},
			}}}
			opened, err := framework.OpenSession(schedulerCache, config, &conf.SchedulerParams{}, "id", http.NewServeMux())
			require.NoError(t, err)

			background := podByName(t, opened, "background-job-0")
			require.Equal(t, pod_status.Releasing, background.Status)
			framework.CloseSession(opened)
		})
	}
}

// TestReportedJobOrderLeavesOutBackgroundPods checks that reflectjoborder, with its default priority below this
// plugin's, still reports the order allocate uses: a background pod doesn't push its queue back.
func TestReportedJobOrderLeavesOutBackgroundPods(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	jobs := []*jobs_fake.TestJobBasic{
		backgroundJob("background-job", 3),
		userJob("running-b", 1, pod_status.Running),
		pendingUserJob("pending-a", 1, nil),
		pendingUserJob("pending-b", 1, nil),
	}
	for i, queue := range []string{"queue-a", "queue-b", "queue-a", "queue-b"} {
		jobs[i].QueueName = queue
	}
	ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
		Name: t.Name(), Jobs: jobs,
		Nodes: map[string]nodes_fake.TestNodeBasic{nodeName: nodeInZone(nodeName)},
		Queues: []test_utils.TestQueueBasic{
			{Name: "queue-a", DeservedGPUs: 4, GPUOverQuotaWeight: 1},
			{Name: "queue-b", DeservedGPUs: 4, GPUOverQuotaWeight: 1},
		},
	}, gomock.NewController(t))
	podByName(t, ssn, "background-job-0").Pod.Labels = map[string]string{backgroundLabel: "true"}

	schedulerCache := cache.NewMockCache(gomock.NewController(t))
	schedulerCache.EXPECT().Snapshot().Return(ssn.ClusterInfo, nil)
	reflected := reflectjoborder.New(nil).(*reflectjoborder.JobOrderPlugin)
	framework.RegisterPluginBuilder("reflectjoborder", func(framework.PluginArguments) framework.Plugin { return reflected })

	config := &conf.SchedulerConfiguration{Tiers: []conf.Tier{{
		Plugins: []conf.PluginOption{{Name: "proportion"}, {Name: backgroundpods.Name}, {Name: "reflectjoborder"}},
	}}}
	_, err := framework.OpenSession(schedulerCache, config, &conf.SchedulerParams{}, "id", http.NewServeMux())
	require.NoError(t, err)

	order := reflected.ReflectJobOrder.GlobalOrder
	require.Len(t, order, 2)
	require.Contains(t, string(order[0].ID), "pending-a")
}

func observePlacement(pod *pod_info.PodInfo, zone string) {
	pod.Pod.Annotations[constants.NumaPlacementObserved] =
		`[{"zone":"` + zone + `","amount":{"nvidia.com/gpu":"3"}}]`
}
