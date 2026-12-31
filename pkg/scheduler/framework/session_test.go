// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"errors"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	scheduler_cache "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

const benchmarkBindRequestCount = 5000

func TestOrderedNodesByTaskSortsByScoreThenName(t *testing.T) {
	ssn := &Session{}
	assert.NoError(t, ssn.InitNodeScoringPool())
	scores := map[string]float64{"a": 1, "b": 2, "c": 1, "d": 0}
	ssn.AddNodeOrderFn(func(_ *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
		score, ok := scores[node.Name]
		if !ok {
			return 0, errors.New("no score")
		}
		return score, nil
	})

	var nodes []*node_info.NodeInfo
	for _, name := range []string{"d", "c", "failed", "b", "a"} {
		nodes = append(nodes, &node_info.NodeInfo{Name: name})
	}
	var ordered []string
	for _, node := range ssn.OrderedNodesByTask(nodes, &pod_info.PodInfo{}) {
		ordered = append(ordered, node.Name)
	}
	assert.Equal(t, []string{"b", "a", "c", "d"}, ordered)
}

func TestSessionClearDropsRetainedReferences(t *testing.T) {
	ssn := &Session{
		ClusterInfo: &api.ClusterInfo{
			BindRequests: bindrequest_info.BindRequestMap{
				bindrequest_info.NewKey("namespace", "pod"): &bindrequest_info.BindRequestInfo{},
			},
			FailedBindRequestsForShard: []*bindrequest_info.BindRequestInfo{{}},
		},
		Config:               &conf.SchedulerConfiguration{},
		plugins:              map[string]Plugin{"plugin": nil},
		eventHandlers:        []*EventHandler{{}},
		QueueChanges:         &QueueResourceChanges{changes: []common_info.QueueID{"queue"}},
		TaskOrderFns:         []common_info.CompareFn{nil},
		PrePredicateFns:      []api.PrePredicateFn{nil},
		BindRequestMutateFns: []api.BindRequestMutateFn{nil},
	}
	ssn.k8sResourceStateCache.Store("resource", "state")

	ssn.clear()

	assert.Nil(t, ssn.ClusterInfo)
	assert.Nil(t, ssn.Config)
	assert.Nil(t, ssn.plugins)
	assert.Nil(t, ssn.eventHandlers)
	assert.Nil(t, ssn.QueueChanges)
	assert.Nil(t, ssn.TaskOrderFns)
	assert.Nil(t, ssn.PrePredicateFns)
	assert.Nil(t, ssn.BindRequestMutateFns)
	_, found := ssn.k8sResourceStateCache.Load("resource")
	assert.False(t, found)
}

func TestCloseSessionReleasesSnapshotReferencesWhileSessionIsLive(t *testing.T) {
	finalized := make(chan struct{})
	cacheMock := scheduler_cache.NewMockCache(gomock.NewController(t))
	cacheMock.EXPECT().WaitForWorkers(gomock.Any()).Times(1)
	ssn := newSessionWithFinalizedBindRequest(t, cacheMock, finalized)

	closeSession(ssn)

	requireFinalized(t, finalized, ssn)
}

func TestCloseSessionSkipsStatusWritesWhenActionsAreEmpty(t *testing.T) {
	for _, actions := range []string{"", " , ", "   "} {
		cacheMock := scheduler_cache.NewMockCache(gomock.NewController(t))
		cacheMock.EXPECT().WaitForWorkers(gomock.Any()).Times(1)
		closeSession(sessionWithOneJob(cacheMock, &conf.SchedulerConfiguration{Actions: actions}))
	}
}

func TestCloseSessionRecordsStatusWhenActionsAreConfigured(t *testing.T) {
	for _, actions := range []string{"allocate", "allocate, , reclaim"} {
		cacheMock := scheduler_cache.NewMockCache(gomock.NewController(t))
		cacheMock.EXPECT().RecordJobStatusEvent(gomock.Any(), gomock.Any()).Return(nil).Times(1)
		cacheMock.EXPECT().WaitForWorkers(gomock.Any()).Times(1)
		closeSession(sessionWithOneJob(cacheMock, &conf.SchedulerConfiguration{Actions: actions}))
	}

	cacheMock := scheduler_cache.NewMockCache(gomock.NewController(t))
	cacheMock.EXPECT().RecordJobStatusEvent(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	cacheMock.EXPECT().WaitForWorkers(gomock.Any()).Times(1)
	closeSession(sessionWithOneJob(cacheMock, nil))
}

func sessionWithOneJob(cache scheduler_cache.Cache, schedulerConf *conf.SchedulerConfiguration) *Session {
	return &Session{
		Cache:  cache,
		Config: schedulerConf,
		ClusterInfo: &api.ClusterInfo{
			PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
				"job": {Name: "job"},
			},
		},
	}
}

func BenchmarkOpenCloseSessionWithLargeSnapshot(b *testing.B) {
	cacheMock := scheduler_cache.NewMockCache(gomock.NewController(b))
	cacheMock.EXPECT().Snapshot().AnyTimes().DoAndReturn(func() (*api.ClusterInfo, error) {
		return newClusterInfoWithBindRequests(benchmarkBindRequestCount), nil
	})
	cacheMock.EXPECT().WaitForWorkers(gomock.Any()).AnyTimes()

	runtime.GC()
	before := heapAlloc()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ssn, err := openSession(cacheMock, "benchmark", conf.SchedulerParams{}, nil)
		if err != nil {
			b.Fatal(err)
		}
		closeSession(ssn)
	}
	b.StopTimer()

	runtime.GC()
	after := heapAlloc()
	retained := int64(after) - int64(before)
	if retained < 0 {
		retained = 0
	}
	b.ReportMetric(benchmarkBindRequestCount, "bind_requests/op")
	b.ReportMetric(float64(retained)/float64(b.N), "retained_after_1_gc_B/op")
}

func newSessionWithFinalizedBindRequest(
	t *testing.T, cache scheduler_cache.Cache, finalized chan<- struct{},
) *Session {
	t.Helper()

	bindRequest := &schedulingv1alpha2.BindRequest{
		Spec: schedulingv1alpha2.BindRequestSpec{
			PodName: "pod",
		},
	}
	runtime.SetFinalizer(bindRequest, func(*schedulingv1alpha2.BindRequest) {
		close(finalized)
	})

	ssn := &Session{
		Cache: cache,
		ClusterInfo: &api.ClusterInfo{
			BindRequests: bindrequest_info.BindRequestMap{
				bindrequest_info.NewKey("namespace", "pod"): bindrequest_info.NewBindRequestInfo(bindRequest),
			},
			FailedBindRequestsForShard: []*bindrequest_info.BindRequestInfo{
				bindrequest_info.NewBindRequestInfo(bindRequest),
			},
		},
	}
	if err := ssn.InitNodeScoringPool(); err != nil {
		t.Fatalf("failed to initialize node scoring pool: %v", err)
	}
	return ssn
}

func requireFinalized(t *testing.T, finalized <-chan struct{}, keepAlive *Session) {
	t.Helper()

	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()

	for {
		runtime.GC()
		select {
		case <-finalized:
			runtime.KeepAlive(keepAlive)
			return
		case <-deadline.C:
			runtime.KeepAlive(keepAlive)
			t.Fatal("snapshot bind request was still reachable after closeSession")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func heapAlloc() uint64 {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return stats.HeapAlloc
}

func newClusterInfoWithBindRequests(count int) *api.ClusterInfo {
	clusterInfo := &api.ClusterInfo{
		BindRequests: make(bindrequest_info.BindRequestMap, count),
	}
	for i := 0; i < count; i++ {
		podName := "pod-" + strconv.Itoa(i)
		bindRequest := &schedulingv1alpha2.BindRequest{
			Spec: schedulingv1alpha2.BindRequestSpec{
				PodName: podName,
			},
		}
		clusterInfo.BindRequests[bindrequest_info.NewKey("namespace", podName)] =
			bindrequest_info.NewBindRequestInfo(bindRequest)
	}
	return clusterInfo
}
