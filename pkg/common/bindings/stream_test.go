// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package bindings_test

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings/testutil"
	api "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func placement(id, node string) (*v1.Pod, *api.BindRequest) {
	pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: id, Namespace: "default", UID: types.UID(id)}}
	return pod, &api.BindRequest{
		ObjectMeta: metav1.ObjectMeta{Name: id, Namespace: pod.Namespace, Annotations: map[string]string{"plugin": "value"}},
		Spec:       api.BindRequestSpec{PodName: id, SelectedNode: node},
	}
}

func eventually(t *testing.T, check func() bool) {
	t.Helper()
	require.Eventually(t, check, 10*time.Second, 10*time.Millisecond)
}

func TestAsyncOverrideDuringBind(t *testing.T) {
	ctx := t.Context()
	wire := testutil.New()
	wire.StartServer(ctx)
	go wire.Client.Run(ctx)
	started, rollback := make(chan struct{}), make(chan struct{})
	var attempts atomic.Int32
	var overlapping atomic.Bool
	process := func(ctx context.Context, r *api.BindRequest) time.Duration {
		if r.Spec.PodName == "first" {
			attempts.Add(1)
			switch r.Spec.SelectedNode {
			case "a":
				close(started)
				<-ctx.Done()
				// Return a stale failure even though the attempt was canceled.
				r.Status.Phase = api.BindRequestPhaseFailed
				close(rollback)
				return time.Millisecond
			case "b":
				select {
				case <-rollback:
				default:
					overlapping.Store(true)
				}
			}
		}
		r.Status.Phase = api.BindRequestPhaseSucceeded
		return 0
	}
	go wire.Server.Run(ctx, process)
	go wire.Server.Run(ctx, process)
	pod, r := placement("first", "a")
	require.NoError(t, wire.Submit(pod, r))
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first bind did not start")
	}
	original := wire.Server.Get(pod.UID)
	require.NoError(t, wire.Submit(pod, r))
	other, next := placement("second", "c")
	require.NoError(t, wire.Submit(other, next))
	eventually(t, func() bool {
		result, err := wire.Match(other)
		return err == nil && result.Status.Phase == api.BindRequestPhaseSucceeded
	})
	require.Equal(t, original.UID, wire.Server.Get(pod.UID).UID)
	r.Spec.SelectedNode = "b"
	require.NoError(t, wire.Submit(pod, r))
	r.Annotations["plugin"] = "mutated by caller"
	wire.Client.Forget(original)
	eventually(t, func() bool {
		result, err := wire.Match(pod)
		return err == nil && result.Generation == 2 && result.UID != original.UID &&
			result.Spec.SelectedNode == "b" && result.Annotations["plugin"] == "value" && result.Status.Phase == api.BindRequestPhaseSucceeded
	})
	require.False(t, overlapping.Load())
	require.Equal(t, int32(2), attempts.Load())
	wire.Client.Forget(wire.Server.Get(pod.UID))
	eventually(t, func() bool { return wire.Server.Get(pod.UID) == nil })
}

func TestSchedulerRestartWhileWorkerRuns(t *testing.T) {
	ctx := t.Context()
	wire := testutil.New()
	wire.StartServer(ctx)
	before, stop := context.WithCancel(ctx)
	defer stop()
	stopped := make(chan struct{})
	go func() { wire.Client.Run(before); close(stopped) }()
	release := make(chan struct{})
	var calls atomic.Int32
	go wire.Server.Run(ctx, func(ctx context.Context, r *api.BindRequest) time.Duration {
		calls.Add(1)
		select {
		case <-release:
			r.Status.Phase = api.BindRequestPhaseSucceeded
		case <-ctx.Done():
		}
		return 0
	})
	pod, r := placement("job", "a")
	require.NoError(t, wire.Submit(pod, r))
	eventually(t, func() bool { return calls.Load() == 1 })
	old := wire.Server.Get(pod.UID)
	stop()
	<-stopped
	wire.Client = testutil.Connect(wire.Listener, "")
	go wire.Client.Run(ctx)
	eventually(t, wire.Client.Ready)
	recovered, err := wire.Match(pod)
	require.NoError(t, err)
	require.Equal(t, old.UID, recovered.UID)
	close(release)
	eventually(t, func() bool {
		result, err := wire.Match(pod)
		return err == nil && result.Status.Phase == api.BindRequestPhaseSucceeded
	})
	require.Equal(t, int32(1), calls.Load())
}

func TestBinderRestartReplaysOutstandingDecisions(t *testing.T) {
	ctx := t.Context()
	listen := func(address string) net.Listener {
		l, err := net.Listen("tcp", address)
		require.NoError(t, err)
		return l
	}
	l := listen("127.0.0.1:0")
	address := l.Addr().String()
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	client := bindings.NewClient(conn, "pool")
	original := bindings.NewServer("pool")
	before, stop := context.WithCancel(ctx)
	defer stop()
	stopped := make(chan struct{})
	go func() { _ = original.Serve(before, l); close(stopped) }()
	go client.Run(ctx)
	wire := &testutil.Link{Client: client, Server: original}
	pod, r := placement("job", "a")
	require.NoError(t, wire.Submit(pod, r))
	eventually(t, func() bool { return client.Ready() && original.Get(pod.UID) != nil })
	id := original.Get(pod.UID).UID
	stop()
	<-stopped
	eventually(t, func() bool { return !client.Ready() })
	other, next := placement("another", "b")
	require.NoError(t, wire.Submit(other, next))
	replacement := bindings.NewServer("pool")
	wire.Server = replacement
	second := listen(address)
	go func() { _ = replacement.Serve(ctx, second) }()
	eventually(t, client.Ready)
	result, err := wire.Match(pod)
	require.NoError(t, err)
	require.Equal(t, id, result.UID)
	result, err = wire.Match(other)
	require.NoError(t, err)
	require.Equal(t, "b", result.Spec.SelectedNode)
}

func TestReplayGatesReservationCleanupAcrossShards(t *testing.T) {
	ctx := t.Context()
	wire := testutil.New()
	b := bindings.NewServer("", "other")
	go func() { _ = b.Serve(ctx, wire.Listener) }()
	go wire.Client.Run(ctx)
	eventually(t, wire.Client.Ready)
	select {
	case <-b.Restored():
		t.Fatal("cleanup enabled before second shard connected")
	default:
	}
	other := testutil.Connect(wire.Listener, "other")
	go other.Run(ctx)
	eventually(t, other.Ready)
	select {
	case <-b.Restored():
	default:
		t.Fatal("cleanup still blocked after both shards replayed")
	}
}

func TestRejectInvalidPlacement(t *testing.T) {
	wire := testutil.New()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go wire.Client.Run(ctx)
	pod, r := placement("job", "a")
	require.Error(t, wire.Client.Submit(r))
	r.Spec.SelectedNode = ""
	require.Error(t, wire.Submit(pod, r))
	list, err := wire.Client.List(labels.Everything())
	require.NoError(t, err)
	require.Empty(t, list)
}
