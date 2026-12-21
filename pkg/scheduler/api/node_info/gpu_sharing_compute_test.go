// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package node_info

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	. "go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_affinity"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	commonconstants "github.com/kai-scheduler/api/constants"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
	"github.com/kai-scheduler/api/utilities/resources"
)

const (
	testChunks  = 8
	smSharing   = schedulingv1alpha2.GPUComputeSharingModeSMSharing
	timeSlicing = schedulingv1alpha2.GPUComputeSharingModeTimeSlicing
)

type computeTestPod struct {
	name    string
	status  pod_status.PodStatus
	mode    schedulingv1alpha2.GPUComputeSharingMode
	request int64
	// limit is carried to prove it is never charged.
	limit *int64
	group string
	// memory is the memory fraction in percent of the GPU.
	memory int64
}

func (p computeTestPod) build(t *testing.T) *pod_info.PodInfo {
	annotations := map[string]string{
		commonconstants.PodGroupAnnotationForPod: common_info.FakePogGroupId,
		commonconstants.GpuFraction:              strconv.FormatFloat(float64(p.memory)/100, 'f', -1, 64),
	}
	if p.mode != "" {
		annotations[resources.CalcGpuComputeSharingModeAnnotationForContainer("main")] = string(p.mode)
	}
	pod := common_info.BuildPod("ns", p.name, "n1", v1.PodRunning, common_info.BuildResourceList("1000m", "1G"),
		[]metav1.OwnerReference{}, map[string]string{}, annotations)
	task := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap())
	task.Status = p.status
	if p.request > 0 {
		task.GpuCompute = &resources.GPUCompute{Mode: p.mode, Request: p.request, Limit: p.limit}
	}
	task.FractionalGpuGroups = []schedulingv1alpha2.FractionalGpuGroup{{ID: p.group, ComputeSharingMode: p.mode}}
	task.SetGPUGroupIDs([]string{p.group})
	return task
}

func newComputeTestNode(t *testing.T, chunks string) *NodeInfo {
	controller := NewController(t)
	affinity := pod_affinity.NewMockNodePodAffinityInfo(controller)
	affinity.EXPECT().AddPod(Any()).AnyTimes()
	affinity.EXPECT().RemovePod(Any()).AnyTimes()

	node := common_info.BuildNode("n1", common_info.BuildResourceListWithGPUAndPods("8000m", "10G", "1", "110"))
	node.Labels[commonconstants.NvidiaGpuComputeChunks] = chunks
	return NewNodeInfo(node, affinity, resource_info.NewResourceVectorMap())
}

type ledger struct{ used, releasing, allocated map[string]int64 }

func ledgerOf(ni *NodeInfo) ledger {
	return ledger{ni.UsedSharedGPUsCompute, ni.ReleasingSharedGPUsCompute, ni.AllocatedSharedGPUsCompute}
}

func TestComputeLedgerLifecycle(t *testing.T) {
	limit := func(v int64) *int64 { return &v }
	tests := []struct {
		name     string
		chunks   string
		pods     []computeTestPod
		expected ledger
	}{
		{
			name:   "running pods charge the request only, in chunks",
			chunks: "8",
			pods: []computeTestPod{
				{name: "fixed", status: pod_status.Running, request: 2, limit: limit(2), group: "g", memory: 20},
				{name: "burst", status: pod_status.Running, request: 3, limit: limit(8), group: "g", memory: 20},
				{name: "unbounded", status: pod_status.Running, request: 1, group: "g", memory: 20},
				{name: "memory-only", status: pod_status.Running, group: "g", memory: 20},
			},
			expected: ledger{
				used: map[string]int64{"g": 6}, releasing: map[string]int64{}, allocated: map[string]int64{"g": 6},
			},
		},
		{
			name:   "running pods charge the request, in shares",
			chunks: "",
			pods: []computeTestPod{
				{name: "a", status: pod_status.Running, mode: timeSlicing, request: 29, group: "g", memory: 20},
				{name: "b", status: pod_status.Running, mode: timeSlicing, request: 40, group: "g", memory: 20},
				{name: "memory-only", status: pod_status.Running, mode: timeSlicing, group: "g", memory: 20},
			},
			expected: ledger{
				used: map[string]int64{"g": 69}, releasing: map[string]int64{}, allocated: map[string]int64{"g": 69},
			},
		},
		{
			name:   "releasing pod counts as used, allocated and releasing",
			chunks: "8",
			pods: []computeTestPod{
				{name: "running", status: pod_status.Running, request: 2, group: "g", memory: 20},
				{name: "releasing", status: pod_status.Releasing, request: 4, group: "g", memory: 20},
			},
			expected: ledger{
				used: map[string]int64{"g": 6}, releasing: map[string]int64{"g": 4}, allocated: map[string]int64{"g": 6},
			},
		},
		{
			name:   "pipelined pod consumes releasing compute",
			chunks: "8",
			pods: []computeTestPod{
				{name: "releasing", status: pod_status.Releasing, request: 4, group: "g", memory: 20},
				{name: "pipelined", status: pod_status.Pipelined, request: 3, group: "g", memory: 20},
			},
			expected: ledger{
				used: map[string]int64{"g": 7}, releasing: map[string]int64{"g": 1}, allocated: map[string]int64{"g": 4},
			},
		},
		{
			name:   "pipelined pod onto a memory-only releasing pod leaves negative releasing compute",
			chunks: "",
			pods: []computeTestPod{
				{name: "releasing", status: pod_status.Releasing, mode: timeSlicing, group: "g", memory: 20},
				{name: "pipelined", status: pod_status.Pipelined, mode: timeSlicing, request: 30, group: "g", memory: 20},
			},
			expected: ledger{
				used: map[string]int64{"g": 30}, releasing: map[string]int64{"g": -30}, allocated: map[string]int64{},
			},
		},
		{
			name:   "groups are independent",
			chunks: "8",
			pods: []computeTestPod{
				{name: "a", status: pod_status.Running, request: 5, group: "g1", memory: 20},
				{name: "b", status: pod_status.Running, request: 7, group: "g2", memory: 20},
			},
			expected: ledger{
				used:      map[string]int64{"g1": 5, "g2": 7},
				releasing: map[string]int64{},
				allocated: map[string]int64{"g1": 5, "g2": 7},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ni := newComputeTestNode(t, tt.chunks)
			var added []*pod_info.PodInfo
			for _, p := range tt.pods {
				task := p.build(t)
				assert.NoError(t, ni.AddTask(task))
				added = append(added, task)
			}
			assert.Equal(t, tt.expected, ledgerOf(ni), "after add")

			clone := ni.GpuSharingNodeInfo.Clone()
			assert.Equal(t, tt.expected, ledger{clone.UsedSharedGPUsCompute, clone.ReleasingSharedGPUsCompute, clone.AllocatedSharedGPUsCompute})

			// Rollback removes in reverse order and must leave no trace, including no zero-valued keys.
			for i := len(added) - 1; i >= 0; i-- {
				assert.NoError(t, ni.RemoveTask(added[i]))
			}
			empty := ledger{map[string]int64{}, map[string]int64{}, map[string]int64{}}
			assert.Equal(t, empty, ledgerOf(ni), "after remove")
		})
	}
}

func TestComputeFitOnGpuGroup(t *testing.T) {
	const group = "g"
	existing := func(status pod_status.PodStatus, request int64) computeTestPod {
		return computeTestPod{name: "existing", status: status, mode: smSharing, request: request, group: group, memory: 20}
	}
	tests := []struct {
		name       string
		chunks     string
		existing   []computeTestPod
		task       computeTestPod
		fits       bool
		enoughIdle bool
	}{
		{
			name: "exactly the remaining chunks", chunks: "8",
			existing:   []computeTestPod{existing(pod_status.Running, 6)},
			task:       computeTestPod{name: "t", mode: smSharing, request: 2, group: group, memory: 20},
			fits:       true,
			enoughIdle: true,
		},
		{
			name: "one chunk too many", chunks: "8",
			existing: []computeTestPod{existing(pod_status.Running, 6)},
			task:     computeTestPod{name: "t", mode: smSharing, request: 3, group: group, memory: 20},
		},
		{
			name: "memory-only pod fits a full GPU", chunks: "8",
			existing:   []computeTestPod{existing(pod_status.Running, 8)},
			task:       computeTestPod{name: "t", mode: smSharing, group: group, memory: 20},
			fits:       true,
			enoughIdle: true,
		},
		{
			name: "releasing compute counts for placement only", chunks: "8",
			existing: []computeTestPod{existing(pod_status.Releasing, 6), {name: "other", status: pod_status.Running, mode: smSharing, request: 2, group: group, memory: 20}},
			task:     computeTestPod{name: "t", mode: smSharing, request: 6, group: group, memory: 20},
			fits:     true,
		},
		{
			name: "shares: exactly 100 percent", chunks: "",
			existing:   []computeTestPod{{name: "existing", status: pod_status.Running, mode: timeSlicing, request: 71, group: group, memory: 20}},
			task:       computeTestPod{name: "t", mode: timeSlicing, request: 29, group: group, memory: 20},
			fits:       true,
			enoughIdle: true,
		},
		{
			name: "shares: one percent too many", chunks: "",
			existing: []computeTestPod{{name: "existing", status: pod_status.Running, mode: timeSlicing, request: 71, group: group, memory: 20}},
			task:     computeTestPod{name: "t", mode: timeSlicing, request: 30, group: group, memory: 20},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ni := newComputeTestNode(t, tt.chunks)
			for _, p := range tt.existing {
				assert.NoError(t, ni.AddTask(p.build(t)))
			}
			task := tt.task.build(t)
			assert.Equal(t, tt.fits, ni.IsTaskFitOnGpuGroup(task, group), "IsTaskFitOnGpuGroup")
			assert.Equal(t, tt.enoughIdle, ni.EnoughIdleResourcesOnGpu(task, group), "EnoughIdleResourcesOnGpu")
		})
	}
}

func TestComputeRequestAboveGpuCapacity(t *testing.T) {
	ni := newComputeTestNode(t, "4")
	task := computeTestPod{name: "t", mode: smSharing, request: 5, group: "g", memory: 20}.build(t)
	assert.False(t, ni.IsComputeWithinGpuCapacity(task))
	assert.False(t, ni.IsTaskAllocatable(task), "an idle whole GPU must not take a request above the chunk count")

	task.GpuCompute.Request = 4
	assert.True(t, ni.IsComputeWithinGpuCapacity(task))
	assert.True(t, ni.IsTaskAllocatable(task))
}

func TestComputeFitError(t *testing.T) {
	tests := []struct {
		name     string
		chunks   string
		existing computeTestPod
		task     computeTestPod
		expected string
	}{
		{
			name: "sm-sharing reports chunks", chunks: "8",
			existing: computeTestPod{name: "e", status: pod_status.Running, mode: smSharing, request: 7, group: "g", memory: 20},
			task:     computeTestPod{name: "t", mode: smSharing, request: 2, group: "g", memory: 20},
			expected: "node n1 has no GPU with 2 free compute chunks",
		},
		{
			name: "request above the chunk count is a pending reason", chunks: "4",
			existing: computeTestPod{name: "e", status: pod_status.Running, mode: smSharing, request: 1, group: "g", memory: 20},
			task:     computeTestPod{name: "t", mode: smSharing, request: 5, group: "g", memory: 20},
			expected: "node n1 has no GPU with 5 free compute chunks",
		},
		{
			name: "time-slicing reports percent", chunks: "",
			existing: computeTestPod{name: "e", status: pod_status.Running, mode: timeSlicing, request: 80, group: "g", memory: 20},
			task:     computeTestPod{name: "t", mode: timeSlicing, request: 25, group: "g", memory: 20},
			expected: "node n1 has no GPU with 25% free compute",
		},
		{
			name: "memory shortage is not blamed on compute", chunks: "8",
			existing: computeTestPod{name: "e", status: pod_status.Running, mode: smSharing, request: 1, group: "g", memory: 90},
			task:     computeTestPod{name: "t", mode: smSharing, request: 2, group: "g", memory: 20},
			expected: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ni := newComputeTestNode(t, tt.chunks)
			assert.NoError(t, ni.AddTask(tt.existing.build(t)))
			task := tt.task.build(t)
			assert.False(t, ni.IsTaskAllocatable(task))
			fitErr := ni.FittingError(task, false)
			if tt.expected == "" {
				assert.NotContains(t, fitErr.Error(), "free compute")
				return
			}
			assert.Contains(t, fitErr.Error(), tt.expected)
		})
	}
}

func TestComputeFitErrorOnlyWhenComputeIsShort(t *testing.T) {
	ni := newComputeTestNode(t, "8")
	task := computeTestPod{name: "t", mode: smSharing, request: 2, group: "g", memory: 20}.build(t)
	assert.Empty(t, ni.computeFitErrorReason(task), "an idle GPU has the compute; another check failed")

	task.GpuRequirement = *resource_info.NewGpuResourceRequirementWithGpus(0, 2*ni.MemoryOfEveryGpuOnNode+1)
	assert.False(t, ni.IsTaskAllocatable(task))
	assert.NotContains(t, ni.FittingError(task, false).Error(), "free compute",
		"memory above one GPU is not blamed on compute")
}

func TestComputeLedgerMultiDevice(t *testing.T) {
	ni := newComputeTestNode(t, "8")
	task := computeTestPod{name: "t", status: pod_status.Running, mode: smSharing, request: 3, group: "g1", memory: 20}.build(t)
	task.FractionalGpuGroups = []schedulingv1alpha2.FractionalGpuGroup{
		{ID: "g1", ComputeSharingMode: smSharing}, {ID: "g2", ComputeSharingMode: smSharing}}
	task.SetGPUGroupIDs([]string{"g1", "g2"})

	assert.NoError(t, ni.AddTask(task))
	assert.Equal(t, map[string]int64{"g1": 3, "g2": 3}, ni.AllocatedSharedGPUsCompute, "each device is charged the request")
	assert.NoError(t, ni.RemoveTask(task))
	assert.Empty(t, ni.AllocatedSharedGPUsCompute)
	assert.Empty(t, ni.UsedSharedGPUsCompute)
}

func TestComputeGpuGroupSharingMode(t *testing.T) {
	ni := newComputeTestNode(t, "8")
	assert.NoError(t, ni.AddTask(computeTestPod{name: "a", status: pod_status.Running, mode: smSharing, request: 2, group: "g", memory: 20}.build(t)))

	mode, found := ni.GpuGroupComputeSharingMode("g")
	assert.True(t, found)
	assert.Equal(t, smSharing, mode)

	_, found = ni.GpuGroupComputeSharingMode("missing")
	assert.False(t, found)
}
