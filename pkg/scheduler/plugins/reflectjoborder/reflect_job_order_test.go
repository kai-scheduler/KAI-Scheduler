// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reflectjoborder

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/queue_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/priority"
)

func TestJobOrderPlugin_OnSessionOpen(t *testing.T) {
	ssn := &framework.Session{
		ClusterInfo: &api.ClusterInfo{PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
			"pg1": {UID: "pg1", Priority: 5, Queue: "q1"},
			"pg2": {UID: "pg2", Priority: 2, Queue: "q2"},
		}},
		Config: &conf.SchedulerConfiguration{
			QueueDepthPerAction: map[string]int{"Allocate": 10},
		},
	}
	plugin := &JobOrderPlugin{}
	plugin.OnSessionOpen(ssn)

	if plugin.ReflectJobOrder == nil {
		t.Fatalf("ReflectJobOrder should be initialized")
	}
}

// Test serveJobs returns correct JSON and status when ReflectJobOrder is set
func TestServeJobs_ReflectJobOrderReady(t *testing.T) {
	plugin := &JobOrderPlugin{
		ReflectJobOrder: &ReflectJobOrder{
			GlobalOrder: []JobOrder{{ID: "pg1", Priority: 10}},
			QueueOrder:  map[common_info.QueueID][]JobOrder{"q1": {{ID: "pg1", Priority: 10}}},
		},
	}
	req := httptest.NewRequest(http.MethodGet, "/get-job-order", nil)
	rr := httptest.NewRecorder()
	plugin.serveJobs(rr, req)
	if rr.Code != http.StatusOK {
		t.Errorf("Expected HTTP 200 OK, got %d", rr.Code)
	}
	var resp ReflectJobOrder
	if err := json.NewDecoder(bytes.NewReader(rr.Body.Bytes())).Decode(&resp); err != nil {
		t.Fatalf("Failed to decode serveJobs response: %v", err)
	}
	if len(resp.GlobalOrder) != 1 || resp.GlobalOrder[0].Priority != 10 {
		t.Errorf("Unexpected response json: %+v", resp)
	}
	if len(resp.QueueOrder) != 1 {
		t.Errorf("Expected 1 queue, got %d", len(resp.QueueOrder))
	}
}

// Test serveJobs returns 503 if ReflectJobOrder is nil
func TestServeJobs_ReflectJobOrderNotReady(t *testing.T) {
	plugin := &JobOrderPlugin{ReflectJobOrder: nil}
	req := httptest.NewRequest(http.MethodGet, "/get-job-order", nil)
	rr := httptest.NewRecorder()
	plugin.serveJobs(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Errorf("Expected HTTP 503, got %d", rr.Code)
	}
	if !bytes.Contains(rr.Body.Bytes(), []byte("Job order data not ready")) {
		t.Errorf("Expected error message in body, got: %s", rr.Body.String())
	}
}

// Test serveJobs handles encoding error gracefully
type brokenWriter struct{ http.ResponseWriter }

func (b *brokenWriter) Write(_ []byte) (int, error) { return 0, errEncode }

var errEncode = &encodeError{"forced encode error"}

type encodeError struct{ msg string }

func (e *encodeError) Error() string { return e.msg }

func TestServeJobs_EncodeError(t *testing.T) {
	plugin := &JobOrderPlugin{ReflectJobOrder: &ReflectJobOrder{}}
	req := httptest.NewRequest(http.MethodGet, "/get-job-order", nil)
	rr := httptest.NewRecorder()
	bw := &brokenWriter{rr}
	plugin.serveJobs(bw, req)
	// Should write 500 error
	if rr.Code != http.StatusInternalServerError {
		t.Errorf("Expected HTTP 500, got %d", rr.Code)
	}
}

func TestNameAndNew(t *testing.T) {
	plugin, ok := New(nil).(*JobOrderPlugin)
	if !ok {
		t.Fatalf("New should return *JobOrderPlugin")
	}
	if got := plugin.Name(); got != "joborder" {
		t.Errorf("Name() = %q, want %q", got, "joborder")
	}
	if plugin.ReflectJobOrder != nil {
		t.Errorf("ReflectJobOrder should be nil before OnSessionOpen")
	}
}

func TestOnSessionClose_DoesNotChangeOrder(t *testing.T) {
	plugin := &JobOrderPlugin{ReflectJobOrder: &ReflectJobOrder{
		GlobalOrder: []JobOrder{{ID: "pg1", Priority: 3}},
	}}
	before := plugin.ReflectJobOrder
	plugin.OnSessionClose(newJobOrderSession(nil, 10))
	if plugin.ReflectJobOrder != before || len(plugin.ReflectJobOrder.GlobalOrder) != 1 {
		t.Errorf("OnSessionClose should leave the reflected order untouched")
	}
}

func TestOnSessionOpen_OrdersPendingJobsByPriorityWithinQueue(t *testing.T) {
	jobs := map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
		"a-low":  readyPendingJob("a-low", "q1", 1),
		"a-high": readyPendingJob("a-high", "q1", 9),
		"a-mid":  readyPendingJob("a-mid", "q1", 5),
		"b-only": readyPendingJob("b-only", "q2", 7),
	}
	plugin := &JobOrderPlugin{}
	plugin.OnSessionOpen(newJobOrderSession(jobs, 10, "q1", "q2"))

	wantQ1 := []common_info.PodGroupID{"a-high", "a-mid", "a-low"}
	if got := ids(plugin.ReflectJobOrder.QueueOrder["q1"]); !equalIDs(got, wantQ1) {
		t.Errorf("queue q1 order = %v, want %v", got, wantQ1)
	}
	if got := ids(plugin.ReflectJobOrder.QueueOrder["q2"]); !equalIDs(got, []common_info.PodGroupID{"b-only"}) {
		t.Errorf("queue q2 order = %v, want [b-only]", got)
	}
	if n := len(plugin.ReflectJobOrder.GlobalOrder); n != 4 {
		t.Errorf("GlobalOrder has %d jobs, want 4", n)
	}
	if p := plugin.ReflectJobOrder.QueueOrder["q1"][0].Priority; p != 9 {
		t.Errorf("first q1 job priority = %d, want 9", p)
	}
}

func TestOnSessionOpen_ExcludesNonPendingUnreadyAndOrphanedJobs(t *testing.T) {
	running := readyPendingJob("running", "q1", 8)
	running.PodStatusIndex = map[pod_status.PodStatus]pod_info.PodsMap{
		pod_status.Running: {"running-pod": {UID: "running-pod"}},
	}
	unready := readyPendingJob("unready", "q1", 8)
	unready.RootSubGroupSet = nil
	orphaned := readyPendingJob("orphaned", "ghost-queue", 8)

	jobs := map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
		"pending":  readyPendingJob("pending", "q1", 2),
		"running":  running,
		"unready":  unready,
		"orphaned": orphaned,
	}
	plugin := &JobOrderPlugin{}
	plugin.OnSessionOpen(newJobOrderSession(jobs, 10, "q1"))

	want := []common_info.PodGroupID{"pending"}
	if got := ids(plugin.ReflectJobOrder.GlobalOrder); !equalIDs(got, want) {
		t.Errorf("GlobalOrder = %v, want %v", got, want)
	}
}

func TestOnSessionOpen_CapsEachQueueAtAllocateQueueDepth(t *testing.T) {
	jobs := map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
		"q1-1": readyPendingJob("q1-1", "q1", 3),
		"q1-2": readyPendingJob("q1-2", "q1", 2),
		"q1-3": readyPendingJob("q1-3", "q1", 1),
		"q2-1": readyPendingJob("q2-1", "q2", 3),
	}
	plugin := &JobOrderPlugin{}
	plugin.OnSessionOpen(newJobOrderSession(jobs, 2, "q1", "q2"))

	if n := len(plugin.ReflectJobOrder.QueueOrder["q1"]); n != 2 {
		t.Errorf("queue q1 has %d jobs, want 2 (Allocate queue depth)", n)
	}
	if n := len(plugin.ReflectJobOrder.QueueOrder["q2"]); n != 1 {
		t.Errorf("queue q2 has %d jobs, want 1", n)
	}
	if n := len(plugin.ReflectJobOrder.GlobalOrder); n != 3 {
		t.Errorf("GlobalOrder has %d jobs, want 3", n)
	}
}

func TestOnSessionOpen_ServedOrderMatchesComputedOrder(t *testing.T) {
	jobs := map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
		"x": readyPendingJob("x", "q1", 4),
		"y": readyPendingJob("y", "q1", 6),
	}
	plugin := &JobOrderPlugin{}
	plugin.OnSessionOpen(newJobOrderSession(jobs, 10, "q1"))

	rr := httptest.NewRecorder()
	plugin.serveJobs(rr, httptest.NewRequest(http.MethodGet, "/get-job-order", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("Expected HTTP 200 OK, got %d", rr.Code)
	}
	var served ReflectJobOrder
	if err := json.NewDecoder(rr.Body).Decode(&served); err != nil {
		t.Fatalf("Failed to decode response: %v", err)
	}
	if got, want := ids(served.GlobalOrder), ids(plugin.ReflectJobOrder.GlobalOrder); !equalIDs(got, want) {
		t.Errorf("served GlobalOrder = %v, want %v", got, want)
	}
	if got := ids(served.QueueOrder["q1"]); !equalIDs(got, []common_info.PodGroupID{"y", "x"}) {
		t.Errorf("served q1 order = %v, want [y x]", got)
	}
}

// newJobOrderSession builds the minimal session OnSessionOpen needs: the given
// jobs, the named queues (all root queues), priority ordering, and an Allocate depth.
func newJobOrderSession(jobs map[common_info.PodGroupID]*podgroup_info.PodGroupInfo, depth int, queueIDs ...common_info.QueueID) *framework.Session {
	queues := map[common_info.QueueID]*queue_info.QueueInfo{}
	for _, q := range queueIDs {
		queues[q] = &queue_info.QueueInfo{UID: q}
	}
	return &framework.Session{
		ClusterInfo: &api.ClusterInfo{Queues: queues, PodGroupInfos: jobs},
		JobOrderFns: []common_info.CompareFn{priority.JobOrderFn},
		Config: &conf.SchedulerConfiguration{
			QueueDepthPerAction: map[string]int{string(framework.Allocate): depth},
		},
	}
}

// readyPendingJob returns a PodGroup with one pending pod in a ready subgroup.
func readyPendingJob(uid common_info.PodGroupID, queue common_info.QueueID, priority int32) *podgroup_info.PodGroupInfo {
	podKey := common_info.PodID(string(uid) + "-pod")
	ps := subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 0, nil).
		WithPodInfos(pod_info.PodsMap{podKey: {UID: podKey}})
	root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	root.AddPodSet(ps)
	return &podgroup_info.PodGroupInfo{
		Name:     string(uid),
		UID:      uid,
		Priority: priority,
		Queue:    queue,
		PodStatusIndex: map[pod_status.PodStatus]pod_info.PodsMap{
			pod_status.Pending: {podKey: {UID: podKey}},
		},
		RootSubGroupSet: root,
		PodSets: map[string]*subgroup_info.PodSet{
			podgroup_info.DefaultSubGroup: ps,
		},
	}
}

func ids(jobs []JobOrder) []common_info.PodGroupID {
	out := make([]common_info.PodGroupID, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, j.ID)
	}
	return out
}

func equalIDs(a, b []common_info.PodGroupID) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
