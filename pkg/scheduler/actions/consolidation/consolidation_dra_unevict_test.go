// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package consolidation_test

import (
	"fmt"
	"testing"
	"time"

	. "go.uber.org/mock/gomock"

	featuregates "github.com/kai-scheduler/KAI-scheduler/pkg/common/feature_gates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/dra_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

// One queue of single-GPU DRA jobs pinned to two full 8-device nodes, one free 8-device node that
// they cannot use, CPU jobs on it, and one GPU job terminating on node0, onto whose device allocate
// pipelines a pending job. No placement gives a pending job a device on node0 or node1, so
// consolidation must not evict any running job.
func TestConsolidationDRADoesNotEvictForNoDevice(t *testing.T) {
	const (
		sessions       = 30
		devicesPerNode = 8
		pendingGPUJobs = 16
		cpuJobs        = 10
		ns             = "test"
	)
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()
	featuregates.SetDynamicResourcesEnabledForTest(true)
	t.Cleanup(func() { featuregates.SetDynamicResourcesEnabledForTest(false) })

	pinned := []string{"node0", "node1"}
	nodes := append(pinned, "node2")
	var jobs []*jobs_fake.TestJobBasic
	var claims []*dra_fake.TestResourceClaim
	gpuJob := func(name string, state pod_status.PodStatus, node, device string) {
		pod, claim := name+"-0", name+"-gpu"
		jobs = append(jobs, &jobs_fake.TestJobBasic{
			Name: name, Namespace: ns, Priority: constants.PriorityTrainNumber, QueueName: "q",
			Tasks: []*tasks_fake.TestTaskBasic{{
				State: state, NodeName: node, NodeAffinityNames: pinned, ResourceClaimNames: []string{claim},
			}},
		})
		c := dra_fake.NewTestResourceClaim(claim, ns, "q").GeneratedFor(pod)
		if node != "" {
			c = c.WithAllocation(node, device, pod)
		}
		claims = append(claims, c)
	}
	for n, node := range pinned {
		for d := 0; d < devicesPerNode; d++ {
			state := pod_status.Running
			if n == 0 && d == 0 {
				state = pod_status.Releasing
			}
			gpuJob(fmt.Sprintf("gpu-%s-%d", node, d), state, node, fmt.Sprint(d))
		}
	}
	for i := 0; i < pendingGPUJobs; i++ {
		gpuJob(fmt.Sprintf("gpu-pending-%02d", i), pod_status.Pending, "", "")
	}
	for i := 0; i < cpuJobs; i++ {
		jobs = append(jobs, &jobs_fake.TestJobBasic{
			Name: fmt.Sprintf("cpu-%d", i), Namespace: ns, RequiredCPUsPerTask: 0.01,
			Priority: constants.PriorityTrainNumber, QueueName: "q",
			Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node2"}},
		})
	}
	draObjects := dra_fake.TestDRAObjects{DeviceClasses: []string{"nvidia.com/gpu"}, ResourceClaims: claims}
	nodeMap := map[string]nodes_fake.TestNodeBasic{}
	for _, node := range nodes {
		draObjects.ResourceSlices = append(draObjects.ResourceSlices, &dra_fake.TestResourceSlice{
			Name: node + "-gpu", DeviceClassName: "nvidia.com/gpu", NodeName: node, Count: devicesPerNode,
		})
		nodeMap[node] = nodes_fake.TestNodeBasic{GPUs: devicesPerNode}
	}
	topology := test_utils.TestTopologyBasic{
		Name:           "consolidation evicts same-queue jobs although no pending job gets a device",
		Jobs:           jobs,
		Nodes:          nodeMap,
		Queues:         []test_utils.TestQueueBasic{{Name: "q", DeservedGPUs: 3 * devicesPerNode}},
		TestDRAObjects: draObjects,
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
			NumberOfCacheEvictions: 1000, NumberOfPipelineActions: 1000,
		}},
	}

	evictingSessions := 0
	for s := 0; s < sessions; s++ {
		ssn := test_utils.BuildSession(topology, controller)
		// The DRA manager cache is populated asynchronously.
		time.Sleep(time.Millisecond)
		ssn.OverrideMaxNumberConsolidationPreemptees(16) // the scheduler's default
		allocate.New().Execute(ssn)
		consolidation.New().Execute(ssn)

		var evicted []string
		for _, job := range jobs {
			if job.Tasks[0].State != pod_status.Running {
				continue
			}
			task := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID(job.Namespace, job.Name)].
				GetAllPodsMap()[common_info.PodID(job.Name+"-0")]
			if task.Status != pod_status.Running {
				evicted = append(evicted, fmt.Sprintf("%s %s->%s", job.Name, job.Tasks[0].NodeName, task.NodeName))
			}
		}
		if len(evicted) > 0 {
			evictingSessions++
			t.Logf("session %d evicted %d running jobs: %v", s, len(evicted), evicted)
		}
	}
	if evictingSessions > 0 {
		t.Errorf("%d of %d sessions evicted running jobs that no pending job can use", evictingSessions, sessions)
	}
}
