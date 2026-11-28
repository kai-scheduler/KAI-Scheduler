// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package proportion

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/queue_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/cluster_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	k8splugins "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/plugins"
	rs "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/resource_share"
	commonconstants "github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func TestGetVictimResourcesPipelinedClassification(t *testing.T) {
	vm := resource_info.NewResourceVectorMap()
	makeTask := func(uid common_info.PodID, status pod_status.PodStatus, cpu, mem, gpu float64) *pod_info.PodInfo {
		vec := resource_info.NewResourceVectorWithValues(cpu, mem, gpu, vm)
		return &pod_info.PodInfo{
			UID:                    uid,
			Name:                   string(uid),
			Status:                 status,
			ResReqVector:           vec,
			AcceptedResourceVector: vec,
			VectorMap:              vm,
		}
	}

	t.Run("mixed core gang classifies using jobSimulationPipelinedTasks even after tasks become Releasing", func(t *testing.T) {
		plugin := &proportionPlugin{
			allowConsolidatingReclaim: true,
			jobSimulationPipelinedTasks: map[common_info.PodID]struct{}{
				"p-pipelined": {},
			},
		}

		// Both tasks are already Releasing when reclaimableFn runs during solver simulation.
		runningTask := makeTask("p-running", pod_status.Releasing, 2000, 4096, 4)
		pipelinedTask := makeTask("p-pipelined", pod_status.Releasing, 1000, 2048, 2)

		for _, tasks := range [][]*pod_info.PodInfo{
			{runningTask, pipelinedTask},
			{pipelinedTask, runningTask},
		} {
			victim := &api.VictimInfo{
				Job: &podgroup_info.PodGroupInfo{
					PodSets: map[string]*subgroup_info.PodSet{
						podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 2, nil),
					},
				},
				Tasks: tasks,
			}

			batches := plugin.getVictimResources(victim)
			require.Len(t, batches, 1)
			assert.True(t, batches[0].HasNonPipelined)
			assert.Equal(t, 3000.0, batches[0].Planned.Get(resource_info.CPUIndex))
			assert.Equal(t, 6144.0, batches[0].Planned.Get(resource_info.MemoryIndex))
			assert.Equal(t, 6.0, batches[0].Planned.Get(resource_info.GPUIndex))
			assert.Equal(t, 2000.0, batches[0].NonPipelined.Get(resource_info.CPUIndex))
			assert.Equal(t, 4096.0, batches[0].NonPipelined.Get(resource_info.MemoryIndex))
			assert.Equal(t, 4.0, batches[0].NonPipelined.Get(resource_info.GPUIndex))
		}
	})

	t.Run("mixed core gang with multiple non-pipelined tasks after a pipelined task [P1, N1, N2]", func(t *testing.T) {
		plugin := &proportionPlugin{
			allowConsolidatingReclaim: true,
			jobSimulationPipelinedTasks: map[common_info.PodID]struct{}{
				"p1": {},
			},
		}

		p1 := makeTask("p1", pod_status.Releasing, 1000, 1024, 1)
		n1 := makeTask("n1", pod_status.Releasing, 2000, 2048, 2)
		n2 := makeTask("n2", pod_status.Releasing, 3000, 4096, 4)

		victim := &api.VictimInfo{
			Job: &podgroup_info.PodGroupInfo{
				PodSets: map[string]*subgroup_info.PodSet{
					podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 3, nil),
				},
			},
			Tasks: []*pod_info.PodInfo{p1, n1, n2},
		}

		batches := plugin.getVictimResources(victim)
		require.Len(t, batches, 1)
		assert.True(t, batches[0].HasNonPipelined)
		assert.Equal(t, 6000.0, batches[0].Planned.Get(resource_info.CPUIndex))
		assert.Equal(t, 7168.0, batches[0].Planned.Get(resource_info.MemoryIndex))
		assert.Equal(t, 7.0, batches[0].Planned.Get(resource_info.GPUIndex))
		assert.Equal(t, 5000.0, batches[0].NonPipelined.Get(resource_info.CPUIndex))
		assert.Equal(t, 6144.0, batches[0].NonPipelined.Get(resource_info.MemoryIndex))
		assert.Equal(t, 6.0, batches[0].NonPipelined.Get(resource_info.GPUIndex))
	})

	t.Run("pipelined-only batch sets HasNonPipelined false and NonPipelined nil", func(t *testing.T) {
		plugin := &proportionPlugin{
			allowConsolidatingReclaim: true,
			jobSimulationPipelinedTasks: map[common_info.PodID]struct{}{
				"p1": {},
				"p2": {},
			},
		}
		victim := &api.VictimInfo{
			Job: &podgroup_info.PodGroupInfo{
				PodSets: map[string]*subgroup_info.PodSet{
					podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 2, nil),
				},
			},
			Tasks: []*pod_info.PodInfo{
				makeTask("p1", pod_status.Releasing, 1000, 1024, 2),
				makeTask("p2", pod_status.Releasing, 1000, 1024, 2),
			},
		}

		batches := plugin.getVictimResources(victim)
		require.Len(t, batches, 1)
		assert.False(t, batches[0].HasNonPipelined)
		assert.Nil(t, batches[0].NonPipelined)
		assert.Equal(t, 4.0, batches[0].Planned.Get(resource_info.GPUIndex))
	})

	t.Run("consolidating reclaim skips reallocated victims and classifies evicted victims", func(t *testing.T) {
		plugin := &proportionPlugin{
			allowConsolidatingReclaim: true,
			jobSimulationPipelinedTasks: map[common_info.PodID]struct{}{
				"evicted-pipelined": {},
			},
		}
		// reallocated-running was originally Running, evicted, then reallocated (now Status=Pipelined).
		// evicted-pipelined was originally Pipelined, evicted, and NOT reallocated (Status=Releasing).
		reallocatedRunning := makeTask("reallocated-running", pod_status.Pipelined, 1000, 1024, 4)
		evictedPipelined := makeTask("evicted-pipelined", pod_status.Releasing, 1000, 1024, 2)

		victim := &api.VictimInfo{
			Job: &podgroup_info.PodGroupInfo{
				PodSets: map[string]*subgroup_info.PodSet{
					podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 0, nil),
				},
			},
			Tasks: []*pod_info.PodInfo{reallocatedRunning, evictedPipelined},
		}

		batches := plugin.getVictimResources(victim)
		require.Len(t, batches, 1)
		assert.False(t, batches[0].HasNonPipelined)
		assert.Equal(t, 2.0, batches[0].Planned.Get(resource_info.GPUIndex))
	})

	t.Run("semi-preemptible job preserves pipelined classification across core and elastic tiers", func(t *testing.T) {
		plugin := &proportionPlugin{
			allowConsolidatingReclaim: true,
			taskOrderFunc: func(l, r interface{}) bool {
				return l.(*pod_info.PodInfo).UID < r.(*pod_info.PodInfo).UID
			},
			jobSimulationPipelinedTasks: map[common_info.PodID]struct{}{
				"t2": {},
				"t3": {},
			},
		}

		ps := subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 2, nil)
		t1 := makeTask("t1", pod_status.Running, 1000, 1024, 1)
		t2 := makeTask("t2", pod_status.Running, 1000, 1024, 1)
		t3 := makeTask("t3", pod_status.Running, 1000, 1024, 1)
		ps.AssignTask(t1)
		ps.AssignTask(t2)
		ps.AssignTask(t3)

		job := &podgroup_info.PodGroupInfo{
			UID:            "semi-job",
			Preemptibility: v2alpha2.SemiPreemptible,
			PodSets:        map[string]*subgroup_info.PodSet{podgroup_info.DefaultSubGroup: ps},
		}

		// Tasks remain active while splitVictimTasksByCoreSet identifies the core set, then transition to Releasing before getResources.
		elastic, core := plugin.splitVictimTasksByCoreSet([]*pod_info.PodInfo{t1, t2, t3}, job)
		require.Len(t, core, 2)
		require.Len(t, elastic, 1)

		t1.Status = pod_status.Releasing
		t2.Status = pod_status.Releasing
		t3.Status = pod_status.Releasing

		elasticBatch, ok := getResources(true, plugin.jobSimulationPipelinedTasks, elastic[0])
		require.True(t, ok)
		assert.False(t, elasticBatch.HasNonPipelined)
		assert.Equal(t, 1.0, elasticBatch.Planned.Get(resource_info.GPUIndex))

		coreBatch, ok := getResources(true, plugin.jobSimulationPipelinedTasks, core...)
		require.True(t, ok)
		assert.True(t, coreBatch.HasNonPipelined)
		assert.Equal(t, 2.0, coreBatch.Planned.Get(resource_info.GPUIndex))
		assert.Equal(t, 1.0, coreBatch.NonPipelined.Get(resource_info.GPUIndex))
	})
}

func TestOnJobSolutionStartFnPipelinedSnapshotLifecycle(t *testing.T) {
	plugin := &proportionPlugin{
		queues: map[common_info.QueueID]*rs.QueueAttributes{
			"q1": {UID: "q1", Name: "q1"},
		},
	}

	plugin.OnJobSolutionStartFn()
	assert.Nil(t, plugin.jobSimulationPipelinedTasks)

	// First snapshot with pipelined tasks initializes the simulation map.
	sampleUsage := pipelinedResourceQuantities{cpu: 1000, memory: 1024, gpu: 1}
	plugin.trackPipelinedTask("pod-1", sampleUsage)
	plugin.OnJobSolutionStartFn()
	require.Equal(t, map[common_info.PodID]struct{}{"pod-1": {}}, plugin.jobSimulationPipelinedTasks)
	assert.Empty(t, plugin.pipelinedDirtyUIDs)

	// Incremental mutations between consecutive OnJobSolutionStartFn calls sync cleanly in O(dirty).
	plugin.trackPipelinedTask("pod-2", sampleUsage)
	// Snapshot must still reflect pod-1 only until the next OnJobSolutionStartFn.
	assert.NotContains(t, plugin.jobSimulationPipelinedTasks, common_info.PodID("pod-2"))

	plugin.OnJobSolutionStartFn()
	require.Equal(t, map[common_info.PodID]struct{}{"pod-1": {}, "pod-2": {}}, plugin.jobSimulationPipelinedTasks)
	assert.Empty(t, plugin.pipelinedDirtyUIDs)

	// Removing pod-1 and adding pod-3 syncs both deletion and insertion.
	_, ok := plugin.untrackPipelinedTask("pod-1")
	require.True(t, ok)
	plugin.trackPipelinedTask("pod-3", sampleUsage)
	plugin.OnJobSolutionStartFn()
	require.Equal(t, map[common_info.PodID]struct{}{"pod-2": {}, "pod-3": {}}, plugin.jobSimulationPipelinedTasks)

	// Untracking all tasks resets jobSimulationPipelinedTasks to nil.
	_, _ = plugin.untrackPipelinedTask("pod-2")
	_, _ = plugin.untrackPipelinedTask("pod-3")
	plugin.OnJobSolutionStartFn()
	assert.Nil(t, plugin.jobSimulationPipelinedTasks)
	assert.Empty(t, plugin.pipelinedDirtyUIDs)

	// Oversized pipelinedDirtyUIDs backing slice is released after draining.
	plugin.trackPipelinedTask("pod-keep", sampleUsage)
	plugin.OnJobSolutionStartFn()
	for range 80 {
		plugin.trackPipelinedTask("pod-churn", sampleUsage)
		_, _ = plugin.untrackPipelinedTask("pod-churn")
	}
	require.Greater(t, cap(plugin.pipelinedDirtyUIDs), maxRetainedPipelinedDirtyCap)
	plugin.OnJobSolutionStartFn()
	assert.Nil(t, plugin.pipelinedDirtyUIDs)
	assert.Equal(t, map[common_info.PodID]struct{}{"pod-keep": {}}, plugin.jobSimulationPipelinedTasks)
}

func TestProportionPipelinedAccountingStatementLifecycleAndRollback(t *testing.T) {
	vm := resource_info.NewResourceVectorMap()
	buildNode := func(name string) *node_info.NodeInfo {
		k8sNode := &v1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name:   name,
				Labels: map[string]string{conf.GetConfig().GPUWorkerNodeLabelKey: "true"},
			},
			Status: v1.NodeStatus{
				Conditions: []v1.NodeCondition{{Type: v1.NodeReady, Status: v1.ConditionTrue}},
			},
		}
		alloc := resource_info.ResourceFromResourceList(
			common_info.BuildResourceListWithGPU("16000m", "32G", "8"),
		)
		podAffinityInfo := cluster_info.NewK8sNodePodAffinityInfo(k8sNode, cache.NewK8sClusterPodAffinityInfo())
		ni := node_info.NewNodeInfo(k8sNode, podAffinityInfo, vm)
		ni.AllocatableVector = alloc.ToVector(vm)
		ni.IdleVector = alloc.ToVector(vm)
		ni.UsedVector = resource_info.NewResourceVector(vm)
		ni.ReleasingVector = resource_info.NewResourceVector(vm)
		return ni
	}

	makePodTask := func(jobID common_info.PodGroupID, name string, status pod_status.PodStatus, nodeName string, cpu, mem, gpu float64) *pod_info.PodInfo {
		vec := resource_info.NewResourceVectorWithValues(cpu, mem, gpu, vm)
		pod := &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: "ns",
				UID:       types.UID(name),
			},
			Spec: v1.PodSpec{
				SchedulerName: schedulerName,
				NodeName:      nodeName,
			},
		}
		ti := &pod_info.PodInfo{
			UID:                    common_info.PodID(name),
			Name:                   name,
			Namespace:              "ns",
			Job:                    jobID,
			NodeName:               nodeName,
			Status:                 status,
			Pod:                    pod,
			ResReqVector:           vec.Clone(),
			AcceptedResourceVector: vec.Clone(),
			VectorMap:              vm,
			GpuRequirement:         *resource_info.NewGpuResourceRequirementWithGpus(gpu, 0),
		}
		return ti
	}

	makeJob := func(jobID common_info.PodGroupID, queueID common_info.QueueID, tasks ...*pod_info.PodInfo) *podgroup_info.PodGroupInfo {
		pg := podgroup_info.NewPodGroupInfoWithVectorMap(jobID, vm)
		pg.Name = string(jobID)
		pg.Namespace = "ns"
		pg.Queue = queueID
		pg.Preemptibility = v2alpha2.Preemptible
		for _, task := range tasks {
			pg.AddTaskInfo(task)
		}
		return pg
	}

	setupSession := func(t *testing.T, jobs ...*podgroup_info.PodGroupInfo) (*framework.Session, *proportionPlugin, *node_info.NodeInfo) {
		t.Helper()
		node0 := buildNode("node0")
		clusterInfo := api.NewClusterInfo()
		clusterInfo.ResourceVectorMap = vm
		clusterInfo.Nodes["node0"] = node0

		parentQ := &queue_info.QueueInfo{
			UID:         "parent",
			Name:        "parent",
			ChildQueues: []common_info.QueueID{"leaf"},
			Resources: queue_info.QueueQuota{
				GPU:    queue_info.ResourceQuota{Quota: 8, Limit: commonconstants.UnlimitedResourceQuantity},
				CPU:    queue_info.ResourceQuota{Quota: 16000, Limit: commonconstants.UnlimitedResourceQuantity},
				Memory: queue_info.ResourceQuota{Quota: 32000, Limit: commonconstants.UnlimitedResourceQuantity},
			},
		}
		leafQ := &queue_info.QueueInfo{
			UID:         "leaf",
			Name:        "leaf",
			ParentQueue: "parent",
			Resources: queue_info.QueueQuota{
				GPU:    queue_info.ResourceQuota{Quota: 8, Limit: commonconstants.UnlimitedResourceQuantity},
				CPU:    queue_info.ResourceQuota{Quota: 16000, Limit: commonconstants.UnlimitedResourceQuantity},
				Memory: queue_info.ResourceQuota{Quota: 32000, Limit: commonconstants.UnlimitedResourceQuantity},
			},
		}
		clusterInfo.Queues["parent"] = parentQ
		clusterInfo.Queues["leaf"] = leafQ

		for _, job := range jobs {
			clusterInfo.PodGroupInfos[job.UID] = job
			for _, task := range job.GetAllPodsMap() {
				if task.NodeName == "node0" {
					require.NoError(t, node0.AddTask(task))
					if task.Status == pod_status.Releasing {
						k8sNode := node0.PodAffinityInfo.(*cluster_info.K8sNodePodAffinityInfo).NodeInfo
						k8sNode.AddPod(task.Pod)
					}
				}
			}
		}

		ctrl := gomock.NewController(t)
		mockCache := cache.NewMockCache(ctrl)
		mockCache.EXPECT().Snapshot().Times(1).Return(clusterInfo, nil)
		mockCache.EXPECT().InternalK8sPlugins().AnyTimes().Return(&k8splugins.K8sPlugins{})
		mockCache.EXPECT().TaskPipelined(gomock.Any(), gomock.Any()).AnyTimes()
		mockCache.EXPECT().Evict(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
		mockCache.EXPECT().RecordPodGroupEvictionEvent(gomock.Any(), gomock.Any()).AnyTimes()

		ssn, err := framework.OpenSession(
			mockCache,
			&conf.SchedulerConfiguration{Tiers: []conf.Tier{}},
			&conf.SchedulerParams{SchedulerName: schedulerName},
			"test-session",
			nil,
		)
		require.NoError(t, err)

		pp := New(framework.PluginArguments{}).(*proportionPlugin)
		pp.OnSessionOpen(ssn)
		return ssn, pp, node0
	}

	assertQueueShares := func(t *testing.T, pp *proportionPlugin, wantAllocCPU, wantAllocMem, wantAllocGPU, wantPipeCPU, wantPipeMem, wantPipeGPU float64) {
		t.Helper()
		for _, qid := range []common_info.QueueID{"leaf", "parent"} {
			q := pp.queues[qid]
			assert.InDelta(t, wantAllocCPU, q.CPU.Allocated, 1e-9, "queue %s CPU.Allocated", qid)
			assert.InDelta(t, wantAllocMem, q.Memory.Allocated, 1e-9, "queue %s Memory.Allocated", qid)
			assert.InDelta(t, wantAllocGPU, q.GPU.Allocated, 1e-9, "queue %s GPU.Allocated", qid)
			assert.Equal(t, wantPipeCPU, q.CPU.Pipelined, "queue %s CPU.Pipelined", qid)
			assert.Equal(t, wantPipeMem, q.Memory.Pipelined, "queue %s Memory.Pipelined", qid)
			assert.Equal(t, wantPipeGPU, q.GPU.Pipelined, "queue %s GPU.Pipelined", qid)
		}
	}

	t.Run("Pipeline and unpipeline rollback including fractional GPU leaves exact zero drift on leaf and ancestor", func(t *testing.T) {
		t1 := makePodTask("job1", "pod-frac-1", pod_status.Pending, "", 1000, 1024, 0.1)
		t2 := makePodTask("job2", "pod-frac-2", pod_status.Pending, "", 2000, 2048, 0.2)
		ssn, pp, _ := setupSession(t, makeJob("job1", "leaf", t1), makeJob("job2", "leaf", t2))

		stmt := ssn.Statement()
		cp := stmt.Checkpoint()
		require.NoError(t, stmt.Pipeline(t1, "node0", false))
		require.NoError(t, stmt.Pipeline(t2, "node0", false))

		assert.InDelta(t, 0.3, pp.queues["leaf"].GPU.Pipelined, 1e-9)
		assert.InDelta(t, 0.3, pp.queues["parent"].GPU.Pipelined, 1e-9)
		assert.Equal(t, 3000.0, pp.queues["parent"].CPU.Pipelined)
		assert.Equal(t, 3072.0, pp.queues["parent"].Memory.Pipelined)
		assert.Len(t, pp.pipelinedTaskUsage, 2)

		require.NoError(t, stmt.Rollback(cp))
		assertQueueShares(t, pp, 0, 0, 0, 0, 0, 0)
		assert.Empty(t, pp.pipelinedTaskUsage)
	})

	t.Run("Evict and Unevict of committed pipelined pod restores exact Allocated, Pipelined, and tracked map", func(t *testing.T) {
		t1 := makePodTask("job1", "pod-pipe", pod_status.Pending, "", 1000, 2048, 4)
		ssn, pp, _ := setupSession(t, makeJob("job1", "leaf", t1))

		stmt1 := ssn.Statement()
		require.NoError(t, stmt1.Pipeline(t1, "node0", false))
		require.NoError(t, stmt1.Commit())
		assertQueueShares(t, pp, 1000, 2048, 4, 1000, 2048, 4)
		assert.Contains(t, pp.pipelinedTaskUsage, t1.UID)

		// Evict then rollback (calls unevict restoring previousStatus=Pipelined).
		stmt2 := ssn.Statement()
		require.NoError(t, stmt2.Evict(t1, "test-evict", eviction_info.EvictionMetadata{}))
		assertQueueShares(t, pp, 0, 0, 0, 0, 0, 0)
		assert.NotContains(t, pp.pipelinedTaskUsage, t1.UID)

		stmt2.Discard()
		assert.Equal(t, pod_status.Pipelined, t1.Status)
		assertQueueShares(t, pp, 1000, 2048, 4, 1000, 2048, 4)
		assert.Contains(t, pp.pipelinedTaskUsage, t1.UID)

		// Evict then Pipeline with canUndoEviction=true (delegates to Unevict).
		stmt3 := ssn.Statement()
		require.NoError(t, stmt3.Evict(t1, "test-evict-2", eviction_info.EvictionMetadata{}))
		assertQueueShares(t, pp, 0, 0, 0, 0, 0, 0)
		require.NoError(t, stmt3.Pipeline(t1, "node0", true))
		assert.Equal(t, pod_status.Pipelined, t1.Status)
		assertQueueShares(t, pp, 1000, 2048, 4, 1000, 2048, 4)
		assert.Contains(t, pp.pipelinedTaskUsage, t1.UID)
		stmt3.Discard()
		assertQueueShares(t, pp, 1000, 2048, 4, 1000, 2048, 4)
	})

	t.Run("ConvertAllAllocatedToPipelined moves usage into Pipelined and Discard rolls back cleanly", func(t *testing.T) {
		t1 := makePodTask("job1", "pod-alloc", pod_status.Pending, "", 2000, 4096, 2)
		job := makeJob("job1", "leaf", t1)
		ssn, pp, _ := setupSession(t, job)

		stmt := ssn.Statement()
		require.NoError(t, stmt.Allocate(t1, "node0"))
		assertQueueShares(t, pp, 2000, 4096, 2, 0, 0, 0)
		assert.Empty(t, pp.pipelinedTaskUsage)

		require.NoError(t, stmt.ConvertAllAllocatedToPipelined("job1"))
		assert.Len(t, job.PodStatusIndex[pod_status.Pipelined], 1)
		assertQueueShares(t, pp, 2000, 4096, 2, 2000, 4096, 2)
		assert.Contains(t, pp.pipelinedTaskUsage, t1.UID)

		stmt.Discard()
		assert.Len(t, job.PodStatusIndex[pod_status.Pending], 1)
		assert.Empty(t, job.PodStatusIndex[pod_status.Pipelined])
		assertQueueShares(t, pp, 0, 0, 0, 0, 0, 0)
		assert.Empty(t, pp.pipelinedTaskUsage)
	})

	t.Run("WithoutTerminatingPods scratch eviction and rollback never touches Pipelined", func(t *testing.T) {
		releasing := makePodTask("job-rel", "pod-releasing", pod_status.Releasing, "node0", 1000, 1024, 4)
		pending := makePodTask("job-pend", "pod-pending", pod_status.Pending, "", 1000, 1024, 4)
		ssn, pp, node0 := setupSession(t, makeJob("job-rel", "leaf", releasing), makeJob("job-pend", "leaf", pending))

		assertQueueShares(t, pp, 0, 0, 0, 0, 0, 0)
		ssn.WithoutTerminatingPods(pending, node0, func() {
			assert.Equal(t, 0.0, pp.queues["leaf"].GPU.Pipelined)
			assert.Equal(t, 0.0, pp.queues["parent"].GPU.Pipelined)
			assert.Empty(t, pp.pipelinedTaskUsage)
		})
		assertQueueShares(t, pp, 0, 0, 0, 0, 0, 0)
		assert.Empty(t, pp.pipelinedTaskUsage)
	})

	t.Run("pre-seeded Pipelined task at OnSessionOpen is tracked consistently in Allocated and Pipelined", func(t *testing.T) {
		prePipelined := makePodTask("job-pre", "pod-pre-pipe", pod_status.Pipelined, "node0", 1000, 2048, 2)
		ssn, pp, _ := setupSession(t, makeJob("job-pre", "leaf", prePipelined))

		assertQueueShares(t, pp, 1000, 2048, 2, 1000, 2048, 2)
		assert.Contains(t, pp.pipelinedTaskUsage, prePipelined.UID)

		stmt := ssn.Statement()
		require.NoError(t, stmt.Evict(prePipelined, "evict-pre", eviction_info.EvictionMetadata{}))
		assertQueueShares(t, pp, 0, 0, 0, 0, 0, 0)
		assert.Empty(t, pp.pipelinedTaskUsage)

		stmt.Discard()
		assertQueueShares(t, pp, 1000, 2048, 2, 1000, 2048, 2)
		assert.Contains(t, pp.pipelinedTaskUsage, prePipelined.UID)
	})

	t.Run("session-allocated pod relocated via Evict+Pipeline is not counted as Pipelined", func(t *testing.T) {
		running := makePodTask("job-run", "pod-running", pod_status.Running, "node0", 2000, 4096, 2)
		pending := makePodTask("job-pend", "pod-pending", pod_status.Pending, "", 1000, 2048, 2)
		ssn, pp, _ := setupSession(t, makeJob("job-run", "leaf", running), makeJob("job-pend", "leaf", pending))

		assert.Contains(t, pp.sessionAllocatedTasks, running.UID)
		assert.NotContains(t, pp.sessionAllocatedTasks, pending.UID)
		assertQueueShares(t, pp, 2000, 4096, 2, 0, 0, 0)

		// Consolidation relocates running via Evict + Pipeline, and pipelines pending.
		stmt := ssn.Statement()
		require.NoError(t, stmt.Evict(running, "consolidate-move", eviction_info.EvictionMetadata{}))
		require.NoError(t, stmt.Pipeline(running, "node0", false))
		require.NoError(t, stmt.Pipeline(pending, "node0", false))
		require.NoError(t, stmt.Commit())

		assert.Equal(t, pod_status.Pipelined, running.Status)
		assert.Equal(t, pod_status.Pipelined, pending.Status)
		assertQueueShares(t, pp, 3000, 6144, 4, 1000, 2048, 2)
		assert.NotContains(t, pp.pipelinedTaskUsage, running.UID)
		assert.Contains(t, pp.pipelinedTaskUsage, pending.UID)

		pp.OnJobSolutionStartFn()
		assert.NotContains(t, pp.jobSimulationPipelinedTasks, running.UID)
		assert.Contains(t, pp.jobSimulationPipelinedTasks, pending.UID)
	})

	t.Run("duplicate Pipelined and transition to non-Pipelined AllocateFunc keep Pipelined exact", func(t *testing.T) {
		task := makePodTask("job-dup", "pod-dup", pod_status.Pending, "", 1000, 2048, 2)
		ssn, pp, _ := setupSession(t, makeJob("job-dup", "leaf", task))
		allocHandler := pp.allocateHandlerFn(ssn)

		// First Pipelined AllocateFunc adds 2 GPUs.
		task.Status = pod_status.Pipelined
		allocHandler(&framework.Event{Task: task})
		assertQueueShares(t, pp, 1000, 2048, 2, 1000, 2048, 2)

		// Duplicate Pipelined AllocateFunc with updated resource vector applies delta only to Pipelined.
		updatedVec := resource_info.NewResourceVectorWithValues(2000, 4096, 3, vm)
		task.AcceptedResourceVector = updatedVec
		allocHandler(&framework.Event{Task: task})
		assert.Equal(t, 2000.0, pp.queues["leaf"].CPU.Pipelined)
		assert.Equal(t, 4096.0, pp.queues["leaf"].Memory.Pipelined)
		assert.Equal(t, 3.0, pp.queues["leaf"].GPU.Pipelined)
		assert.Equal(t, 3.0, pp.queues["parent"].GPU.Pipelined)

		// Transition to Allocated (non-pipelined) removes the task from Pipelined accounting.
		task.Status = pod_status.Allocated
		allocHandler(&framework.Event{Task: task})
		assert.Equal(t, 0.0, pp.queues["leaf"].CPU.Pipelined)
		assert.Equal(t, 0.0, pp.queues["leaf"].Memory.Pipelined)
		assert.Equal(t, 0.0, pp.queues["leaf"].GPU.Pipelined)
		assert.Equal(t, 0.0, pp.queues["parent"].GPU.Pipelined)
		assert.Empty(t, pp.pipelinedTaskUsage)
	})
}
