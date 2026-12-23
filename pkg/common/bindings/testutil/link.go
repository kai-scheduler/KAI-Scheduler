// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Package testutil connects real gRPC streams over an in-process listener.
package testutil

import (
	"context"
	"fmt"
	"net"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings"
	api "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

type Link struct {
	Listener   *bufconn.Listener
	StopServer context.CancelFunc
	Client     *bindings.Client
	Server     *bindings.Server
}

func New() *Link {
	l := bufconn.Listen(1 << 20)
	return &Link{Listener: l, Client: Connect(l, "")}
}

func Connect(l *bufconn.Listener, shard string) *bindings.Client {
	conn, err := grpc.NewClient("passthrough:///binding-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return l.DialContext(ctx) }))
	if err != nil {
		panic(err)
	}
	return bindings.NewClient(conn, shard)
}

func (l *Link) StartServer(ctx context.Context) {
	ctx, l.StopServer = context.WithCancel(ctx)
	l.Server = bindings.NewServer()
	go func() { _ = l.Server.Serve(ctx, l.Listener) }()
}

func (l *Link) Submit(pod *v1.Pod, r *api.BindRequest) error {
	r.OwnerReferences = []metav1.OwnerReference{{APIVersion: "v1", Kind: "Pod", Name: pod.Name, UID: pod.UID}}
	return l.Client.Submit(r)
}

// Match requires independent decoded copies on both sides, including the
// original spec, annotations and the terminal result when available.
func (l *Link) Match(pod *v1.Pod) (*api.BindRequest, error) {
	items, err := l.Client.List(labels.Everything())
	if err != nil {
		return nil, err
	}
	for _, r := range items {
		if bindings.PodUID(r) != pod.UID {
			continue
		}
		remote := l.Server.Get(pod.UID)
		if remote != nil && equality.Semantic.DeepEqual(remote, r) {
			return r, nil
		}
		return nil, fmt.Errorf("placement mismatch for %s: local %+v, remote %+v", pod.Name, r, remote)
	}
	return nil, fmt.Errorf("no placement for %s/%s UID %s", pod.Namespace, pod.Name, pod.UID)
}

// WithRequests replays fixtures over a real stream. The client supplies the
// decisions and only the worker may publish their statuses.
func WithRequests(ctx context.Context, requests ...*api.BindRequest) (*Link, error) {
	l := New()
	l.StartServer(ctx)
	go l.Client.Run(ctx)
	statuses := make(map[types.UID]api.BindRequestStatus)
	for _, r := range requests {
		uid := bindings.PodUID(r)
		if uid == "" {
			uid = types.UID(r.Spec.PodName)
		}
		pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: r.Spec.PodName, Namespace: r.Namespace, UID: uid}}
		statuses[uid] = r.Status
		if err := l.Submit(pod, r.DeepCopy()); err != nil {
			return nil, err
		}
	}
	go l.Server.Run(ctx, func(_ context.Context, r *api.BindRequest) time.Duration {
		r.Status = statuses[bindings.PodUID(r)]
		return 0
	})
	err := wait.PollUntilContextTimeout(ctx, time.Millisecond, 5*time.Second, true, func(context.Context) (bool, error) {
		if !l.Client.Ready() {
			return false, nil
		}
		for uid, status := range statuses {
			r, err := l.Match(&v1.Pod{ObjectMeta: metav1.ObjectMeta{UID: uid}})
			if err != nil || r.Status != status {
				return false, nil
			}
		}
		return true, nil
	})
	return l, err
}
