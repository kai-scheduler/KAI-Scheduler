// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package allocate_test

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	. "go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"

	bindercommon "github.com/kai-scheduler/KAI-scheduler/pkg/binder/common"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins/hamicore"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins/state"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	schedulerconstants "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	kaifake "github.com/kai-scheduler/api/client/clientset/versioned/fake"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

// The scheduler can fit the raw requests on one device even when the limits
// the binder sets for them exceed its capacity. Check both arrival orders,
// with and without another device, and a neighboring request that still fits.
func TestAllocateGpuMemoryLimitsStayWithinTheDevice(t *testing.T) {
	const deviceMiB = 143771
	type placement int
	const (
		movesToTheFreeDevice placement = iota
		waits
		sharesTheDevice
	)
	for _, c := range []struct {
		name     string
		running  []int64 // gpu-memory (MiB) of the pods already running on device g0
		newcomer int64
		want     placement
	}{
		{name: "running pods counted at their limits, another device free", running: []int64{73728, 8192}, newcomer: 61821, want: movesToTheFreeDevice},
		{name: "running pods counted at their limits, no other device", running: []int64{73728, 8192}, newcomer: 61821, want: waits},
		{name: "other arrival order, another device free", running: []int64{61821, 8192}, newcomer: 73728, want: movesToTheFreeDevice},
		{name: "other arrival order, no other device", running: []int64{61821, 8192}, newcomer: 73728, want: waits},
		{name: "newcomer counted at its limit, another device free", running: []int64{73728, 8192}, newcomer: 60385, want: movesToTheFreeDevice},
		{name: "newcomer counted at its limit, no other device", running: []int64{73728, 8192}, newcomer: 60385, want: waits},
		{name: "newcomer whose limit fits shares the device", running: []int64{73728, 8192}, newcomer: 60383, want: sharesTheDevice},
	} {
		t.Run(c.name, func(t *testing.T) {
			asked := map[string]int64{"newcomer": c.newcomer}
			jobs := []*jobs_fake.TestJobBasic{{
				Name: "newcomer", RequiredGpuMemory: uint64(c.newcomer), Priority: schedulerconstants.PriorityTrainNumber,
				QueueName: "q", Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
			}}
			for i, mib := range c.running {
				name := fmt.Sprintf("running%d", i)
				asked[name] = mib
				jobs = append(jobs, &jobs_fake.TestJobBasic{
					Name: name, RequiredGpuMemory: uint64(mib), Priority: schedulerconstants.PriorityTrainNumber, QueueName: "q",
					Tasks: []*tasks_fake.TestTaskBasic{{NodeName: "node0", GPUGroups: []string{"g0"}, State: pod_status.Running}},
				})
			}
			if c.want != movesToTheFreeDevice {
				jobs = append(jobs, &jobs_fake.TestJobBasic{
					Name: "whole", RequiredGPUsPerTask: 1, Priority: schedulerconstants.PriorityTrainNumber, QueueName: "q",
					Tasks: []*tasks_fake.TestTaskBasic{{NodeName: "node0", State: pod_status.Running}},
				})
			}

			test_utils.InitTestingInfrastructure()
			controller := NewController(t)
			ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
				Name:  "gpu-memory limits, " + c.name,
				Jobs:  jobs,
				Nodes: map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 2, GPUMemory: deviceMiB}},
				// Room in the queue for every pod here, so that only the device decides.
				Queues: []test_utils.TestQueueBasic{{Name: "q", DeservedGPUs: 3}},
				Mocks:  &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{NumberOfCacheBinds: 1}},
			}, controller)
			addReservationPodToNodeForTest(ssn.ClusterInfo.Nodes["node0"], "g0", schedulingv1alpha2.GPUComputeSharingModeTimeSlicing)
			allocate.New().Execute(ssn)

			chain := newBinderChain(t)
			node := ssn.ClusterInfo.Nodes["node0"].Node
			limits, tenants := map[string]int64{}, map[string][]string{}
			for name, mib := range asked {
				task := taskOfJob(ssn, name)
				if task.Status == pod_status.Pending {
					continue
				}
				limit := chain.memoryLimitMiB(t, task, node)
				for _, group := range task.GPUGroupIDs() {
					limits[group] += limit
					tenants[group] = append(tenants[group], fmt.Sprintf("%s (asks %d, limit %d)", name, mib, limit))
				}
			}
			for group, sum := range limits {
				t.Logf("device %s: %v, limits %d MiB of %d", group, tenants[group], sum, deviceMiB)
				if sum > deviceMiB {
					t.Errorf("limits on device %s add up to %d MiB, more than the %d MiB device", group, sum, deviceMiB)
				}
			}

			newcomer := taskOfJob(ssn, "newcomer")
			placed, onG0 := newcomer.Status != pod_status.Pending, slices.Contains(newcomer.GPUGroupIDs(), "g0")
			switch {
			case c.want == movesToTheFreeDevice && (!placed || onG0):
				t.Errorf("newcomer should move to the free device, got status %v on %v", newcomer.Status, newcomer.GPUGroupIDs())
			case c.want == waits && placed:
				t.Errorf("newcomer should wait, got status %v on %v", newcomer.Status, newcomer.GPUGroupIDs())
			case c.want == sharesTheDevice && (!placed || !onG0):
				t.Errorf("newcomer should share device g0, got status %v on %v", newcomer.Status, newcomer.GPUGroupIDs())
			}
		})
	}
}

// binderChain replays scheduler decisions through the real scheduler cache Bind and the binder's
// hamicore PreBind, both backed by fake API clients.
type binderChain struct {
	kaiClient *kaifake.Clientset
	cache     cache.Cache
}

func newBinderChain(t *testing.T) *binderChain {
	t.Helper()
	kubeClient := kubefake.NewSimpleClientset()
	kaiClient := kaifake.NewSimpleClientset()
	schedulerCache, err := cache.New(&cache.SchedulerCacheParams{
		KubeClient:            kubeClient,
		KAISchedulerClient:    kaiClient,
		NodePoolParams:        &conf.SchedulingNodePoolParams{},
		FullHierarchyFairness: true,
		DiscoveryClient:       kubeClient.Discovery(),
	})
	if err != nil {
		t.Fatalf("scheduler cache: %v", err)
	}
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	schedulerCache.Run(stop)
	schedulerCache.WaitForCacheSync(stop)
	return &binderChain{kaiClient: kaiClient, cache: schedulerCache}
}

// Read the binder's CUDA_DEVICE_MEMORY_LIMIT for the actual scheduler BindRequest.
func (c *binderChain) memoryLimitMiB(t *testing.T, task *pod_info.PodInfo, node *v1.Node) int64 {
	t.Helper()
	ctx := context.Background()
	if err := c.cache.Bind(task, task.NodeName, nil, cache.NUMAPrediction{}); err != nil {
		t.Fatalf("bind %s: %v", task.Name, err)
	}
	bindRequest, err := c.kaiClient.SchedulingV1alpha2().BindRequests(task.Namespace).Get(
		ctx, task.Pod.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("BindRequest of %s: %v", task.Name, err)
	}

	binding := &state.BindingState{FractionalBindingData: &state.FractionalBindingData{}}
	if err := hamicore.New().PreBind(ctx, task.Pod, node, bindRequest, binding); err != nil {
		t.Fatalf("hamicore PreBind for %s: %v", task.Name, err)
	}
	value := binding.FractionalBindingData.EnvVars[bindercommon.CudaDeviceMemoryLimit]
	limitMiB, err := strconv.ParseInt(strings.TrimSuffix(value, "m"), 10, 64)
	if err != nil || !strings.HasSuffix(value, "m") {
		t.Fatalf("%s=%q for %s is not <MiB>m", bindercommon.CudaDeviceMemoryLimit, value, task.Name)
	}
	return limitMiB
}

// taskOfJob is the one task of a fake job after a session.
func taskOfJob(ssn *framework.Session, job string) *pod_info.PodInfo {
	return ssn.ClusterInfo.PodGroupInfos[common_info.PodGroupID(job)].GetAllPodsMap()[common_info.PodID(job+"-0")]
}
