// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package bindings

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	api "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func testSession(t *testing.T) (*Server, *session, *api.BindRequest) {
	t.Helper()
	b := NewServer()
	t.Cleanup(b.queue.ShutDown)
	t.Cleanup(b.cleanup.ShutDown)
	s := &session{outbox: newOutbox(), stop: make(chan struct{})}
	b.sessions[""] = s
	r := &api.BindRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "bind", Namespace: "ns", UID: "request-1", Generation: 1, OwnerReferences: []metav1.OwnerReference{{Kind: "Pod", Name: "worker", UID: "pod"}}},
		Spec:       api.BindRequestSpec{PodName: "worker", SelectedNode: "node-1"},
	}
	return b, s, r
}

func TestReplayEnqueuesOnlyActionableDecisions(t *testing.T) {
	for _, tc := range []struct {
		name, phase string
		limit       *int32
		attempts    int32
		deleted     bool
		queued      int
	}{
		{"pending", api.BindRequestPhasePending, nil, 0, false, 1},
		{"succeeded", api.BindRequestPhaseSucceeded, nil, 0, false, 0},
		{"failed", api.BindRequestPhaseFailed, nil, 0, false, 0},
		{"exhausted", api.BindRequestPhaseFailed, ptr.To(int32(1)), 1, false, 0},
		{"retry", api.BindRequestPhaseFailed, ptr.To(int32(2)), 1, false, 1},
		{"deleted", api.BindRequestPhasePending, nil, 0, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, s, r := testSession(t)
			r.Status.Phase = tc.phase
			r.Status.FailedAttempts = tc.attempts
			r.Spec.BackoffLimit = tc.limit
			if tc.deleted {
				r.DeletionTimestamp = ptr.To(metav1.Now())
			}
			require.NoError(t, b.apply("", s, frame{Request: r}))
			require.Equal(t, tc.queued, b.queue.Len())
			require.Equal(t, r, b.Get("pod"))
		})
	}
}

func takeWork(t *testing.T, b *Server) types.UID {
	t.Helper()
	require.Equal(t, 1, b.queue.Len())
	uid, shutdown := b.queue.Get()
	require.False(t, shutdown)
	b.queue.Done(uid)
	return uid
}

func TestOnlyChangedDecisionsEnqueueWork(t *testing.T) {
	b, s, r := testSession(t)
	r.Spec.BackoffLimit = ptr.To(int32(3))
	r.Status = api.BindRequestStatus{Phase: api.BindRequestPhaseFailed, FailedAttempts: 1}
	require.NoError(t, b.apply("", s, frame{Request: r}))
	require.Equal(t, types.UID("pod"), takeWork(t, b))
	replay := r.DeepCopy()
	replay.Status.FailedAttempts++
	replay.Status.Reason = "another temporary binding failure"
	require.NoError(t, b.apply("", s, frame{Request: replay}))
	require.Zero(t, b.queue.Len())
	require.Equal(t, r.Status, b.Get("pod").Status, "scheduler cannot overwrite worker progress")
	replacement := r.DeepCopy()
	replacement.UID = "request-2"
	replacement.Generation++
	replacement.Spec.SelectedNode = "node-2"
	require.NoError(t, b.apply("", s, frame{Request: replacement}))
	require.Equal(t, types.UID("pod"), takeWork(t, b))
	terminal := replacement.DeepCopy()
	terminal.Generation++
	terminal.UID = "request-3"
	terminal.Status.Phase = api.BindRequestPhaseSucceeded
	require.NoError(t, b.apply("", s, frame{Request: terminal}))
	require.Zero(t, b.queue.Len())
	recreated := r.DeepCopy()
	recreated.OwnerReferences[0].UID = "new-pod"
	recreated.UID = "new-request"
	require.NoError(t, b.apply("", s, frame{Request: recreated}))
	require.Equal(t, types.UID("new-pod"), takeWork(t, b))
}

func TestWorkerPublishesOnlyChangedStatus(t *testing.T) {
	for _, phase := range []string{api.BindRequestPhaseSucceeded, api.BindRequestPhaseFailed} {
		t.Run(phase, func(t *testing.T) {
			b, s, r := testSession(t)
			require.NoError(t, b.apply("", s, frame{Request: r}))
			uid := takeWork(t, b)
			s.drain()
			calls := 0
			process := func(ctx context.Context, r *api.BindRequest) time.Duration {
				calls++
				r.Status.Phase = phase
				return 0
			}
			b.process(t.Context(), uid, process)
			require.Equal(t, phase, s.drain()[uid].Request.Status.Phase)
			b.process(t.Context(), uid, process)
			require.Empty(t, s.drain())
			require.Equal(t, 1, calls)
		})
	}
}

func TestReplacementDiscardsStaleWorkerOutcomes(t *testing.T) {
	for _, phase := range []string{api.BindRequestPhaseSucceeded, api.BindRequestPhaseFailed} {
		t.Run(phase, func(t *testing.T) {
			b, s, r := testSession(t)
			r.Spec.BackoffLimit = ptr.To(int32(3))
			r.Status = api.BindRequestStatus{Phase: api.BindRequestPhaseFailed, FailedAttempts: 1, Reason: "first binding failure"}
			require.NoError(t, b.apply("", s, frame{Request: r}))
			uid := takeWork(t, b)
			newer := r.DeepCopy()
			newer.UID = "replacement"
			newer.Generation++
			newer.Spec.SelectedNode = "node-2"
			b.process(t.Context(), uid, func(ctx context.Context, old *api.BindRequest) time.Duration {
				require.NoError(t, b.apply("", s, frame{Request: newer}))
				require.ErrorIs(t, ctx.Err(), context.Canceled)
				old.Status.Phase = phase
				old.Status.FailedAttempts++
				old.Status.Reason = "stale retry"
				return time.Second
			})
			require.Equal(t, newer, b.Get(uid))
			require.Equal(t, newer, s.drain()[uid].Request)
			require.Equal(t, uid, takeWork(t, b))
			require.ErrorContains(t, b.apply("", s, frame{Request: r}), "stale binding generation")
			require.NoError(t, b.apply("", s, frame{Pod: uid, Retire: r.UID, Generation: r.Generation}))
			require.Equal(t, newer, b.Get(uid))
		})
	}
}

func TestOldTimerCannotShortenBackoff(t *testing.T) {
	b, s, r := testSession(t)
	require.NoError(t, b.apply("", s, frame{Request: r}))
	uid := takeWork(t, b)
	calls := 0
	process := func(context.Context, *api.BindRequest) time.Duration {
		calls++
		return time.Minute
	}
	b.process(t.Context(), uid, process)
	// Simulate the workqueue delivering the previous generation's retry timer.
	b.process(t.Context(), uid, process)
	require.Equal(t, 1, calls)
}
