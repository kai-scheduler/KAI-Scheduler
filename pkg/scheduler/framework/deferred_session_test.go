// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

type deferredTestCache struct {
	cache.Cache
	mu                                       sync.Mutex
	creates                                  []*schedulingv1alpha2.BindRequest
	deletes                                  []*v1.Pod
	published, finalized, evicted, pipelined int
	prebound                                 []common_info.PodID
	createErr                                error
	createHook                               func(context.Context) error
	publishHook                              func(*schedulingv1alpha2.BindRequest) error
	existing                                 *schedulingv1alpha2.BindRequest
	gets                                     int
	evictionEvents                           []deferredEvictionEvent
}

type deferredEvictionEvent struct {
	job    common_info.PodGroupID
	action string
}

func (c *deferredTestCache) RecordPodGroupEvictionEvent(job *podgroup_info.PodGroupInfo, action string) {
	c.evictionEvents = append(c.evictionEvents, deferredEvictionEvent{job.UID, action})
}

func (c *deferredTestCache) PreBind(pod *v1.Pod) {
	c.prebound = append(c.prebound, common_info.PodID(pod.UID))
}

func (c *deferredTestCache) PrepareBindRequest(task *pod_info.PodInfo, hostname string, annotations map[string]string,
	numa cache.NUMAPrediction) *schedulingv1alpha2.BindRequest {
	return &schedulingv1alpha2.BindRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "bind-" + string(task.Pod.UID), Namespace: task.Namespace,
			OwnerReferences: []metav1.OwnerReference{{Kind: "Pod", Name: task.Name, UID: task.Pod.UID}}},
		Spec: schedulingv1alpha2.BindRequestSpec{PodName: task.Name, SelectedNode: hostname,
			PredictedNUMAZones: numa.Zones, PredictedNUMAMemoryGroups: numa.MemoryGroups},
	}
}

func (c *deferredTestCache) CreateBindRequest(ctx context.Context, br *schedulingv1alpha2.BindRequest) (*schedulingv1alpha2.BindRequest, error) {
	c.mu.Lock()
	c.creates = append(c.creates, br.DeepCopy())
	c.mu.Unlock()
	if c.createHook != nil {
		if err := c.createHook(ctx); err != nil {
			return nil, err
		}
	}
	return br.DeepCopy(), c.createErr
}

func (c *deferredTestCache) PublishBindRequest(br *schedulingv1alpha2.BindRequest) error {
	if c.publishHook != nil {
		if err := c.publishHook(br); err != nil {
			return err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.published++
	return nil
}

func (c *deferredTestCache) GetBindRequest(ctx context.Context, namespace, name string) (*schedulingv1alpha2.BindRequest, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gets++
	return c.existing.DeepCopy(), nil
}

func (c *deferredTestCache) FinalizeBindRequest(task *pod_info.PodInfo, hostname string, err error) error {
	c.finalized++
	return nil
}

func (c *deferredTestCache) DeletePod(ctx context.Context, pod *v1.Pod) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deletes = append(c.deletes, pod.DeepCopy())
	return nil
}

func (c *deferredTestCache) FinalizeEviction(pod *v1.Pod, job *podgroup_info.PodGroupInfo,
	metadata eviction_info.EvictionMetadata, message string) error {
	c.evicted++
	return nil
}

func (c *deferredTestCache) TaskPipelined(task *pod_info.PodInfo, message string) { c.pipelined++ }

func deferredTestSession(status pod_status.PodStatus) (*Session, *pod_info.PodInfo, *node_info.NodeInfo, *deferredTestCache) {
	return deferredTestSessionWithTasks(status, 1)
}

func deferredTestSessionWithTasks(status pod_status.PodStatus, count int) (*Session, *pod_info.PodInfo, *node_info.NodeInfo, *deferredTestCache) {
	nodeName := ""
	if status == pod_status.Running {
		nodeName = "node0"
	}
	tasks := make([]*tasks_fake.TestTaskBasic, count)
	for i := range tasks {
		tasks[i] = &tasks_fake.TestTaskBasic{State: status, NodeName: nodeName}
	}
	jobs := []*jobs_fake.TestJobBasic{{Name: "job0", RequiredGPUsPerTask: 1, QueueName: "queue0", Tasks: tasks}}
	vectorMap := resource_info.NewResourceVectorMap()
	jobMap, taskMap, _ := jobs_fake.BuildJobsAndTasksMaps(jobs, vectorMap)
	nodes := nodes_fake.BuildNodesInfoMap(map[string]nodes_fake.TestNodeBasic{
		"node0": {GPUs: max(2, count)}, "node1": {GPUs: 2}}, taskMap, nil, vectorMap)
	c := &deferredTestCache{}
	ssn := &Session{ClusterInfo: &api.ClusterInfo{PodGroupInfos: jobMap, Nodes: nodes}, Cache: c}
	ssn.initActionJournal()
	return ssn, jobMap["job0"].GetAllPodsMap()["job0-0"], nodes["node0"], c
}

func deferredTestStatement(ssn *Session) *Statement {
	return &Statement{ssn: ssn, sessionID: "deferred-test"}
}

func TestDeferredSessionEvictionBatchBoundaries(t *testing.T) {
	for _, separate := range []bool{false, true} {
		t.Run(map[bool]string{false: "same statement", true: "separate statements"}[separate], func(t *testing.T) {
			ssn, _, _, c := deferredTestSessionWithTasks(pod_status.Running, 2)
			stmt := deferredTestStatement(ssn)
			for _, task := range ssn.ClusterInfo.PodGroupInfos["job0"].GetAllPodsMap() {
				require.NoError(t, stmt.Evict(task, "reclaim", eviction_info.EvictionMetadata{Action: "reclaim"}))
				if separate {
					require.NoError(t, stmt.Commit())
				}
			}
			if !separate {
				require.NoError(t, stmt.Commit())
			}
			assert.Empty(t, c.evictionEvents)
			require.NoError(t, ssn.FlushActions(context.Background()))
			assert.Equal(t, 2, c.evicted)
			expected := 1
			if separate {
				expected = 2
			}
			assert.Len(t, c.evictionEvents, expected)
			for _, event := range c.evictionEvents {
				assert.Equal(t, deferredEvictionEvent{"job0", "reclaim"}, event)
			}
			require.NoError(t, ssn.FlushActions(context.Background()))
			assert.Len(t, c.evictionEvents, expected)
		})
	}
}

func TestDeferredSessionEvictionBatchRestoration(t *testing.T) {
	for _, mode := range []string{"rollback", "unevict", "replacement"} {
		t.Run(mode, func(t *testing.T) {
			ssn, task, _, c := deferredTestSessionWithTasks(pod_status.Running, 2)
			first := deferredTestStatement(ssn)
			for _, victim := range ssn.ClusterInfo.PodGroupInfos["job0"].GetAllPodsMap() {
				require.NoError(t, first.Evict(victim, "reclaim", eviction_info.EvictionMetadata{Action: "reclaim"}))
			}
			require.NoError(t, first.Commit())
			original := ssn.actionJournal.effects[task.UID]
			restore := deferredTestStatement(ssn)
			require.NoError(t, restore.Unevict(task))
			if mode == "rollback" {
				require.NoError(t, restore.Rollback(0))
				require.NoError(t, restore.Commit())
				assert.Same(t, original, ssn.actionJournal.effects[task.UID])
			} else {
				require.NoError(t, restore.Commit())
				if mode == "replacement" {
					replacement := deferredTestStatement(ssn)
					require.NoError(t, replacement.Evict(task, "reclaim", eviction_info.EvictionMetadata{Action: "reclaim"}))
					require.NoError(t, replacement.Commit())
					assert.NotEqual(t, original.batch, ssn.actionJournal.effects[task.UID].batch)
				}
			}
			require.NoError(t, ssn.FlushActions(context.Background()))
			expectedPods, expectedBatches := 2, 1
			if mode == "unevict" {
				expectedPods = 1
			} else if mode == "replacement" {
				expectedBatches = 2
			}
			assert.Equal(t, expectedPods, c.evicted)
			assert.Len(t, c.evictionEvents, expectedBatches)
		})
	}
}

func TestDeferredSessionCancelsPendingPlacement(t *testing.T) {
	for _, pipeline := range []bool{false, true} {
		t.Run(map[bool]string{false: "allocation", true: "pipeline"}[pipeline], func(t *testing.T) {
			ssn, task, node, c := deferredTestSession(pod_status.Pending)
			allocated, deallocated := 0, 0
			ssn.eventHandlers = append(ssn.eventHandlers, &EventHandler{
				AllocateFunc: func(*Event) { allocated++ }, DeallocateFunc: func(*Event) { deallocated++ },
			})
			stmt := deferredTestStatement(ssn)
			if pipeline {
				require.NoError(t, stmt.Pipeline(task, "node0", false))
			} else {
				require.NoError(t, stmt.Allocate(task, "node0"))
			}
			require.NoError(t, stmt.Commit())
			assert.Empty(t, c.creates)
			assert.Zero(t, c.finalized)
			victim := deferredTestStatement(ssn)
			require.NoError(t, victim.Evict(task, "reclaim", eviction_info.EvictionMetadata{Action: "reclaim"}))
			require.NoError(t, victim.Commit())
			assert.Equal(t, float64(2), node.IdleVector.Get(resource_info.GPUIndex))
			assert.Zero(t, node.ReleasingVector.Get(resource_info.GPUIndex))
			require.NoError(t, ssn.FlushActions(context.Background()))
			assert.Empty(t, c.creates)
			assert.Empty(t, c.deletes)
			assert.Zero(t, c.finalized)
			assert.Zero(t, c.evicted)
			assert.Empty(t, c.evictionEvents)
			assert.Zero(t, c.pipelined)
			assert.Equal(t, pod_status.Pending, task.Status)
			assert.Empty(t, task.NodeName)
			assert.Equal(t, allocated, deallocated, "normalization must not deallocate a second time")
		})
	}
}

func TestDeferredSessionOnlyCreatesFinalPlacement(t *testing.T) {
	ssn, task, _, c := deferredTestSession(pod_status.Pending)
	first := deferredTestStatement(ssn)
	require.NoError(t, first.Allocate(task, "node0"))
	require.NoError(t, first.Commit())
	evict := deferredTestStatement(ssn)
	require.NoError(t, evict.Evict(task, "reclaim", eviction_info.EvictionMetadata{}))
	require.NoError(t, evict.Commit())
	last := deferredTestStatement(ssn)
	require.NoError(t, last.Allocate(task, "node1"))
	require.NoError(t, last.Commit())
	require.NoError(t, ssn.FlushActions(context.Background()))
	require.Len(t, c.creates, 1)
	assert.Equal(t, "node1", c.creates[0].Spec.SelectedNode)
	assert.Empty(t, c.deletes)
	assert.Equal(t, 1, c.published)
	assert.Equal(t, 1, c.finalized)
}

func TestDeferredSessionRunningEvictionPreservesUID(t *testing.T) {
	ssn, task, _, c := deferredTestSession(pod_status.Running)
	stmt := deferredTestStatement(ssn)
	require.NoError(t, stmt.Evict(task, "reclaim", eviction_info.EvictionMetadata{}))
	require.NoError(t, stmt.Commit())
	assert.Empty(t, c.deletes)
	require.NoError(t, ssn.FlushActions(context.Background()))
	require.Len(t, c.deletes, 1)
	assert.Equal(t, task.Pod.UID, c.deletes[0].UID)
	assert.Equal(t, 1, c.evicted)
}

func TestDeferredSessionExistingBindRequestEvictionIsNotCanceled(t *testing.T) {
	ssn, task, _, c := deferredTestSession(pod_status.Pending)
	task.BindRequest = bindrequest_info.NewBindRequestInfo(c.PrepareBindRequest(task, "node0", nil, cache.NUMAPrediction{}))
	ssn.ClusterInfo.BindRequests = bindrequest_info.BindRequestMap{
		bindrequest_info.NewKeyFromPod(task.Pod): task.BindRequest,
	}
	ssn.actionJournal = nil
	ssn.initActionJournal()
	stmt := deferredTestStatement(ssn)
	require.NoError(t, stmt.Allocate(task, "node0"))
	require.NoError(t, stmt.Commit())
	evict := deferredTestStatement(ssn)
	require.NoError(t, evict.Evict(task, "reclaim", eviction_info.EvictionMetadata{}))
	require.NoError(t, evict.Commit())
	require.NoError(t, ssn.FlushActions(context.Background()))
	assert.Empty(t, c.creates)
	require.Len(t, c.deletes, 1)
	assert.Equal(t, task.Pod.UID, c.deletes[0].UID)
	assert.Equal(t, 1, c.evicted)
}

func TestDeferredSessionRestoresRunningPlacementWithoutDelete(t *testing.T) {
	ssn, task, node, c := deferredTestSession(pod_status.Running)
	initialIdle := node.IdleVector.Clone()
	initialUsed := node.UsedVector.Clone()
	stmt := deferredTestStatement(ssn)
	require.NoError(t, stmt.Evict(task, "reclaim", eviction_info.EvictionMetadata{}))
	require.NoError(t, stmt.Commit())
	restore := deferredTestStatement(ssn)
	require.NoError(t, restore.Pipeline(task, "node0", true))
	require.NoError(t, restore.Commit())
	require.NoError(t, ssn.FlushActions(context.Background()))
	assert.Empty(t, c.creates)
	assert.Empty(t, c.deletes)
	assert.Zero(t, c.evicted)
	assert.Zero(t, c.pipelined)
	assert.Equal(t, pod_status.Running, task.Status)
	assert.Equal(t, initialIdle, node.IdleVector)
	assert.Equal(t, initialUsed, node.UsedVector)
}

func TestDeferredSessionRestoresRunningNUMAPlacementSeededAfterJournalOpen(t *testing.T) {
	ssn, task, _, c := deferredTestSession(pod_status.Running)
	require.True(t, task.NUMAPlacement.IsEmpty())
	seeded := pod_info.NUMAPlacement{Zones: []pod_info.ZonePlacement{{ZoneIndex: 0}}}
	ssn.CapturePlacementBaseline(task)
	seeded.MemoryGroups = []pod_info.MemoryGroupPlacement{{Mask: 1}}
	task.NUMAPlacement = seeded.Clone()
	ssn.SetOpeningNUMAPlacement(task)
	evict := deferredTestStatement(ssn)
	require.NoError(t, evict.Evict(task, "reclaim", eviction_info.EvictionMetadata{}))
	require.NoError(t, evict.Commit())
	restore := deferredTestStatement(ssn)
	require.NoError(t, restore.Pipeline(task, "node0", true))
	require.NoError(t, restore.Commit())
	require.NoError(t, ssn.FlushActions(context.Background()))
	assert.Equal(t, pod_status.Running, task.Status)
	assert.Equal(t, "node0", task.NodeName)
	assert.True(t, seeded.Equal(task.NUMAPlacement))
	assert.Empty(t, c.creates)
	assert.Empty(t, c.deletes)
	assert.Zero(t, c.pipelined)
	assert.Zero(t, c.evicted)
}

func TestDeferredSessionActiveVictimRelocationKeepsOriginalEviction(t *testing.T) {
	for _, sameStatement := range []bool{false, true} {
		t.Run(map[bool]string{false: "later statement", true: "same statement"}[sameStatement], func(t *testing.T) {
			ssn, task, _, c := deferredTestSession(pod_status.Running)
			originalPod := task.Pod.DeepCopy()
			stmt := deferredTestStatement(ssn)
			require.NoError(t, stmt.Evict(task, "original eviction", eviction_info.EvictionMetadata{Action: "reclaim"}))
			if !sameStatement {
				require.NoError(t, stmt.Commit())
				stmt = deferredTestStatement(ssn)
			}
			require.NoError(t, stmt.Pipeline(task, "node1", false))
			require.NoError(t, stmt.Commit())
			assert.Equal(t, pod_status.Pipelined, task.Status)
			assert.Equal(t, "node1", task.NodeName)
			require.NoError(t, ssn.FlushActions(context.Background()))
			assert.Empty(t, c.creates, "virtual relocation cannot create a new BindRequest for an active UID")
			require.Len(t, c.deletes, 1)
			assert.Equal(t, originalPod.UID, c.deletes[0].UID)
			assert.Equal(t, originalPod.Spec.NodeName, c.deletes[0].Spec.NodeName)
			assert.Equal(t, "node0", c.deletes[0].Spec.NodeName)
			assert.Equal(t, 1, c.evicted)
			assert.Zero(t, c.pipelined, "simulation-only restoration must not emit a pipeline Event")
		})
	}
}

func TestDeferredSessionRealEvictionCapacityRequiresPipeline(t *testing.T) {
	vectorMap := resource_info.NewResourceVectorMap()
	jobs := []*jobs_fake.TestJobBasic{{Name: "job0", RequiredGPUsPerTask: 1, QueueName: "queue0",
		Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node0"}, {State: pod_status.Pending}}}}
	jobMap, taskMap, _ := jobs_fake.BuildJobsAndTasksMaps(jobs, vectorMap)
	nodes := nodes_fake.BuildNodesInfoMap(map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 1}}, taskMap, nil, vectorMap)
	c := &deferredTestCache{}
	ssn := &Session{ClusterInfo: &api.ClusterInfo{PodGroupInfos: jobMap, Nodes: nodes}, Cache: c}
	ssn.initActionJournal()
	victim := jobMap["job0"].GetAllPodsMap()["job0-0"]
	dependent := jobMap["job0"].GetAllPodsMap()["job0-1"]
	stmt := deferredTestStatement(ssn)
	require.NoError(t, stmt.Evict(victim, "reclaim", eviction_info.EvictionMetadata{}))
	require.NoError(t, stmt.Commit())
	placement := deferredTestStatement(ssn)
	assert.False(t, nodes["node0"].IsTaskAllocatable(dependent), "accepted Delete is not yet physical capacity")
	assert.True(t, nodes["node0"].IsTaskAllocatableOnReleasingOrIdle(dependent))
	assert.Equal(t, pod_status.Pending, dependent.Status)
	assert.Empty(t, dependent.NodeName)
	assert.Empty(t, placement.operations)
	require.NoError(t, placement.Pipeline(dependent, "node0", false))
	require.NoError(t, placement.Commit())
	require.NoError(t, ssn.FlushActions(context.Background()))
	assert.Empty(t, c.creates)
	require.Len(t, c.deletes, 1)
	assert.Equal(t, victim.Pod.UID, c.deletes[0].UID)
	assert.Equal(t, 1, c.pipelined)
	assert.Equal(t, pod_status.Pipelined, dependent.Status)
}

func TestDeferredSessionActiveVictimGPUChangeKeepsEviction(t *testing.T) {
	for _, sameStatement := range []bool{false, true} {
		t.Run(map[bool]string{false: "later statement", true: "same statement"}[sameStatement], func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			jobs := []*jobs_fake.TestJobBasic{{Name: "job0", RequiredGPUsPerTask: 0.5, QueueName: "queue0",
				Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node0", GPUGroups: []string{"0"}}}}}
			jobMap, taskMap, _ := jobs_fake.BuildJobsAndTasksMaps(jobs, vectorMap)
			nodes := nodes_fake.BuildNodesInfoMap(map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 2}}, taskMap, nil, vectorMap)
			c := &deferredTestCache{}
			ssn := &Session{ClusterInfo: &api.ClusterInfo{PodGroupInfos: jobMap, Nodes: nodes}, Cache: c}
			ssn.initActionJournal()
			task := jobMap["job0"].GetAllPodsMap()["job0-0"]
			stmt := deferredTestStatement(ssn)
			require.NoError(t, stmt.Evict(task, "reclaim", eviction_info.EvictionMetadata{}))
			if !sameStatement {
				require.NoError(t, stmt.Commit())
				stmt = deferredTestStatement(ssn)
			}
			task.SetGPUGroupIDs([]string{"1"})
			require.NoError(t, stmt.Pipeline(task, "node0", false))
			require.NoError(t, stmt.Commit())
			assert.Equal(t, []string{"1"}, task.GPUGroupIDs())
			assert.Equal(t, pod_status.Pipelined, task.Status)
			require.NoError(t, ssn.FlushActions(context.Background()))
			assert.Empty(t, c.creates)
			require.Len(t, c.deletes, 1)
			assert.Equal(t, task.Pod.UID, c.deletes[0].UID)
			assert.Equal(t, "0", c.deletes[0].Labels[pod_info.GPUGroup], "Delete payload retains the original physical GPU placement")
			assert.Zero(t, c.pipelined)
		})
	}
}

func TestDeferredSessionCanceledPendingReallocationRollbackRestoresReleasing(t *testing.T) {
	ssn, task, node, c := deferredTestSession(pod_status.Pending)
	allocate := deferredTestStatement(ssn)
	require.NoError(t, allocate.Allocate(task, "node0"))
	require.NoError(t, allocate.Commit())
	evict := deferredTestStatement(ssn)
	require.NoError(t, evict.Evict(task, "reclaim", eviction_info.EvictionMetadata{}))
	require.NoError(t, evict.Commit())
	require.Equal(t, pod_status.Releasing, task.Status)
	previousNode, previousVirtual := task.NodeName, task.IsVirtualStatus
	reallocate := deferredTestStatement(ssn)
	checkpoint := reallocate.Checkpoint()
	require.NoError(t, reallocate.Allocate(task, "node1"))
	require.NoError(t, reallocate.Rollback(checkpoint))
	assert.Equal(t, pod_status.Releasing, task.Status)
	assert.Equal(t, previousNode, task.NodeName)
	assert.Equal(t, previousVirtual, task.IsVirtualStatus)
	assert.Equal(t, float64(2), node.IdleVector.Get(resource_info.GPUIndex))
	assert.Equal(t, float64(2), ssn.ClusterInfo.Nodes["node1"].IdleVector.Get(resource_info.GPUIndex))
	require.NoError(t, reallocate.Commit())
	require.NoError(t, ssn.FlushActions(context.Background()))
	assert.Equal(t, pod_status.Pending, task.Status)
	assert.Empty(t, c.creates)
	assert.Empty(t, c.deletes)
}

func TestDeferredSessionCanceledAllocationRestoresOpeningStartTimestamp(t *testing.T) {
	for _, previousStart := range []bool{false, true} {
		t.Run(map[bool]string{false: "unset opening timestamp", true: "existing opening timestamp"}[previousStart], func(t *testing.T) {
			ssn, task, _, _ := deferredTestSession(pod_status.Pending)
			job := ssn.ClusterInfo.PodGroupInfos["job0"]
			var openingTimestamp *time.Time
			if previousStart {
				opening := time.Unix(100, 0)
				openingTimestamp = &opening
			}
			job.LastStartTimestamp = openingTimestamp
			ssn.actionJournal = nil
			ssn.initActionJournal()
			allocate := deferredTestStatement(ssn)
			require.NoError(t, allocate.Allocate(task, "node0"))
			require.NoError(t, allocate.Commit())
			newStart := time.Unix(200, 0)
			job.LastStartTimestamp = &newStart
			evict := deferredTestStatement(ssn)
			require.NoError(t, evict.Evict(task, "reclaim", eviction_info.EvictionMetadata{}))
			require.NoError(t, evict.Commit())
			require.NoError(t, ssn.FlushActions(context.Background()))
			assert.Equal(t, openingTimestamp, job.LastStartTimestamp, "canceled allocation must not leak its job start timestamp")
			assert.Equal(t, pod_status.Pending, task.Status)
		})
	}
}

func TestDeferredSessionSurvivingAllocationRetainsNewStartTimestamp(t *testing.T) {
	ssn, canceled, _, c := deferredTestSessionWithTasks(pod_status.Pending, 2)
	job := ssn.ClusterInfo.PodGroupInfos["job0"]
	surviving := job.GetAllPodsMap()["job0-1"]
	allocate := deferredTestStatement(ssn)
	require.NoError(t, allocate.Allocate(canceled, "node0"))
	require.NoError(t, allocate.Allocate(surviving, "node0"))
	require.NoError(t, allocate.Commit())
	newStart := time.Unix(200, 0)
	job.LastStartTimestamp = &newStart
	evict := deferredTestStatement(ssn)
	require.NoError(t, evict.Evict(canceled, "reclaim", eviction_info.EvictionMetadata{}))
	require.NoError(t, evict.Commit())
	require.NoError(t, ssn.FlushActions(context.Background()))
	assert.Equal(t, &newStart, job.LastStartTimestamp)
	assert.Equal(t, pod_status.Pending, canceled.Status)
	assert.Equal(t, pod_status.Binding, surviving.Status)
	require.Len(t, c.creates, 1)
	assert.Equal(t, surviving.Name, c.creates[0].Spec.PodName)
}

func TestDeferredSessionAllocationReplacedByPipelineRestoresStartTimestamp(t *testing.T) {
	ssn, task, _, c := deferredTestSession(pod_status.Pending)
	job := ssn.ClusterInfo.PodGroupInfos["job0"]
	require.Nil(t, job.LastStartTimestamp)
	allocate := deferredTestStatement(ssn)
	require.NoError(t, allocate.Allocate(task, "node0"))
	require.NoError(t, allocate.Commit())
	newStart := time.Unix(200, 0)
	job.LastStartTimestamp = &newStart
	evict := deferredTestStatement(ssn)
	require.NoError(t, evict.Evict(task, "reclaim", eviction_info.EvictionMetadata{}))
	require.NoError(t, evict.Commit())
	pipeline := deferredTestStatement(ssn)
	require.NoError(t, pipeline.Pipeline(task, "node1", false))
	require.NoError(t, pipeline.Commit())
	require.NoError(t, ssn.FlushActions(context.Background()))
	assert.Nil(t, job.LastStartTimestamp, "a surviving pipeline must not retain a canceled allocation's start timestamp")
	assert.Equal(t, pod_status.Pipelined, task.Status)
	assert.Equal(t, "node1", task.NodeName)
	assert.Empty(t, c.creates)
	assert.Empty(t, c.deletes)
	assert.Equal(t, 1, c.pipelined)
}

func TestDeferredSessionRejectsDuplicateTransitions(t *testing.T) {
	for _, running := range []bool{false, true} {
		t.Run(map[bool]string{false: "allocate", true: "evict"}[running], func(t *testing.T) {
			status := pod_status.Pending
			if running {
				status = pod_status.Running
			}
			ssn, task, node, _ := deferredTestSession(status)
			stmt := deferredTestStatement(ssn)
			operation := func() error { return stmt.Allocate(task, "node0") }
			if running {
				operation = func() error { return stmt.Evict(task, "reclaim", eviction_info.EvictionMetadata{}) }
			}
			require.NoError(t, operation())
			idle := node.IdleVector.Clone()
			used := node.UsedVector.Clone()
			releasing := node.ReleasingVector.Clone()
			previousStatus := task.Status
			require.Error(t, operation())
			assert.Equal(t, idle, node.IdleVector)
			assert.Equal(t, used, node.UsedVector)
			assert.Equal(t, releasing, node.ReleasingVector)
			assert.Equal(t, previousStatus, task.Status)
			assert.Len(t, stmt.operations, 1)
		})
	}
}

func TestDeferredSessionTentativeOperationsNeverDispatch(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		t.Run(map[bool]string{false: "discard", true: "rollback"}[rollback], func(t *testing.T) {
			ssn, task, node, c := deferredTestSession(pod_status.Pending)
			stmt := deferredTestStatement(ssn)
			checkpoint := stmt.Checkpoint()
			require.NoError(t, stmt.Allocate(task, "node0"))
			if rollback {
				require.NoError(t, stmt.Rollback(checkpoint))
				require.NoError(t, stmt.Commit())
			} else {
				stmt.Discard()
			}
			require.NoError(t, ssn.FlushActions(context.Background()))
			assert.Empty(t, c.creates)
			assert.Empty(t, c.deletes)
			assert.Zero(t, c.finalized)
			assert.Equal(t, pod_status.Pending, task.Status)
			assert.Equal(t, float64(2), node.IdleVector.Get(resource_info.GPUIndex))
		})
	}
}

func TestDeferredSessionFailedCreateRetainsGangSlot(t *testing.T) {
	ssn, task, node, c := deferredTestSession(pod_status.Pending)
	c.createErr = errors.New("permanent create failure")
	stmt := deferredTestStatement(ssn)
	require.NoError(t, stmt.Allocate(task, "node0"))
	require.NoError(t, stmt.Commit())
	_ = ssn.FlushActions(context.Background())
	require.Len(t, c.creates, 1)
	assert.Equal(t, pod_status.Allocated, task.Status)
	assert.Equal(t, "node0", task.NodeName)
	assert.Equal(t, float64(1), node.UsedVector.Get(resource_info.GPUIndex))
	assert.Equal(t, float64(1), node.IdleVector.Get(resource_info.GPUIndex))
	assert.Zero(t, c.published)
}

func TestDeferredSessionCancellationBeforeFlushPreventsWrites(t *testing.T) {
	ssn, task, _, c := deferredTestSession(pod_status.Pending)
	stmt := deferredTestStatement(ssn)
	require.NoError(t, stmt.Allocate(task, "node0"))
	require.NoError(t, stmt.Commit())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, ssn.FlushActions(ctx), context.Canceled)
	assert.Empty(t, c.creates)
	assert.Empty(t, c.deletes)
	assert.Zero(t, c.finalized)
}

func TestDeferredSessionAlreadyExistsRequiresMatchingIntent(t *testing.T) {
	for _, test := range []struct {
		name     string
		change   func(*schedulingv1alpha2.BindRequest)
		reusable bool
	}{
		{name: "same placement", reusable: true},
		{name: "different node", change: func(br *schedulingv1alpha2.BindRequest) { br.Spec.SelectedNode = "node1" }},
		{name: "different Pod UID", change: func(br *schedulingv1alpha2.BindRequest) { br.OwnerReferences[0].UID = "replacement" }},
		{name: "different memory groups", change: func(br *schedulingv1alpha2.BindRequest) {
			br.Spec.PredictedNUMAMemoryGroups = []schedulingv1alpha2.NUMAMemoryGroupPlacement{{MemoryNodes: []string{"node-0"}}}
		}},
		{name: "deleting", change: func(br *schedulingv1alpha2.BindRequest) { now := metav1.Now(); br.DeletionTimestamp = &now }},
		{name: "exhausted", change: func(br *schedulingv1alpha2.BindRequest) { br.Status.Phase = schedulingv1alpha2.BindRequestPhaseFailed }},
		{name: "retries left", reusable: true, change: func(br *schedulingv1alpha2.BindRequest) {
			br.Status.Phase = schedulingv1alpha2.BindRequestPhaseFailed
			br.Status.FailedAttempts = 1
			limit := int32(2)
			br.Spec.BackoffLimit = &limit
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ssn, task, _, c := deferredTestSession(pod_status.Pending)
			stmt := deferredTestStatement(ssn)
			require.NoError(t, stmt.Allocate(task, "node0"))
			require.NoError(t, stmt.Commit())
			c.existing = c.PrepareBindRequest(task, "node0", nil, cache.NUMAPrediction{})
			if test.change != nil {
				test.change(c.existing)
			}
			c.createHook = func(context.Context) error {
				assert.Equal(t, []common_info.PodID{task.UID}, c.prebound)
				return nil
			}
			c.createErr = apierrors.NewAlreadyExists(schema.GroupResource{Resource: "bindrequests"}, c.existing.Name)
			err := ssn.FlushActions(context.Background())
			require.Len(t, c.creates, 1)
			assert.Equal(t, 1, c.gets)
			if test.reusable {
				require.NoError(t, err)
				assert.Equal(t, 1, c.published)
				assert.Equal(t, pod_status.Binding, task.Status)
			} else {
				require.Error(t, err)
				assert.Zero(t, c.published)
				assert.Equal(t, pod_status.Allocated, task.Status)
			}
		})
	}
}

func TestDeferredSessionBoundsWorkerConcurrency(t *testing.T) {
	ssn, _, _, c := deferredTestSessionWithTasks(pod_status.Pending, 4)
	ssn.ActionWorkerCount = 2
	stmt := deferredTestStatement(ssn)
	for _, task := range ssn.ClusterInfo.PodGroupInfos["job0"].GetAllPodsMap() {
		require.NoError(t, stmt.Allocate(task, "node0"))
	}
	require.NoError(t, stmt.Commit())
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	var workersMu sync.Mutex
	active, peak := 0, 0
	c.createHook = func(ctx context.Context) error {
		workersMu.Lock()
		active++
		peak = max(peak, active)
		workersMu.Unlock()
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		workersMu.Lock()
		active--
		workersMu.Unlock()
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- ssn.FlushActions(ctx) }()
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("parallel workers failed to start")
		}
	}
	workersMu.Lock()
	assert.Equal(t, 2, active, "independent Creates should run concurrently")
	workersMu.Unlock()
	close(release)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("flush failed to join workers")
	}
	assert.Equal(t, 2, peak)
	assert.Len(t, c.creates, 4)
	assert.Equal(t, 4, c.published)
	assert.Equal(t, 4, c.finalized)
}

func TestDeferredBaselineCapturedBeforePrePredicate(t *testing.T) {
	ssn, task, _, _ := deferredTestSession(pod_status.Pending)
	require.Empty(t, ssn.actionJournal.initial)
	ssn.AddPrePredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo) error {
		task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{UID: "new-claim"}
		return nil
	})
	require.NoError(t, ssn.PrePredicateFn(task, ssn.ClusterInfo.PodGroupInfos[task.Job]))
	require.NotNil(t, task.ExtendedResourceClaim)
	require.Nil(t, ssn.actionJournal.initial[task.UID].extendedClaim)

	stmt := ssn.Statement()
	require.NoError(t, stmt.Allocate(task, "node0"))
	require.NoError(t, stmt.Commit())
	stmt = ssn.Statement()
	require.NoError(t, stmt.Evict(task, "reclaim", eviction_info.EvictionMetadata{}))
	require.NoError(t, stmt.Commit())
	require.NoError(t, ssn.FlushActions(context.Background()))
	require.Nil(t, task.ExtendedResourceClaim)
}

func TestDeferredStartRequiresAllRemainingBindRequests(t *testing.T) {
	for _, failSecond := range []bool{false, true} {
		t.Run(map[bool]string{false: "both accepted", true: "partial failure"}[failSecond], func(t *testing.T) {
			ssn, first, _, c := deferredTestSessionWithTasks(pod_status.Pending, 2)
			job := ssn.ClusterInfo.PodGroupInfos[first.Job]
			second := job.GetAllPodsMap()["job0-1"]
			stmt := ssn.Statement()
			require.NoError(t, stmt.Allocate(first, "node0"))
			require.NoError(t, stmt.Allocate(second, "node0"))
			require.NoError(t, stmt.CommitAllocation(job, true))
			var secondCreate, secondPublish time.Time
			c.createHook = func(context.Context) error {
				if len(c.creates) == 2 {
					secondCreate = time.Now()
					if failSecond {
						return errors.New("second Create failed")
					}
				}
				return nil
			}
			c.publishHook = func(br *schedulingv1alpha2.BindRequest) error {
				if br.Spec.PodName == second.Name {
					secondPublish = time.Now()
				}
				return nil
			}

			err := ssn.FlushActions(context.Background())
			if failSecond {
				require.Error(t, err)
				require.Nil(t, job.LastStartTimestamp)
			} else {
				require.NoError(t, err)
				require.NotNil(t, job.LastStartTimestamp)
				require.False(t, job.LastStartTimestamp.Before(secondCreate))
				require.False(t, job.LastStartTimestamp.After(secondPublish))
			}
		})
	}
}
