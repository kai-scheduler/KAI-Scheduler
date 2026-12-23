// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package bindings

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/klog/v2"

	api "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

type session struct {
	*outbox
	stop chan struct{}
}

type entry struct {
	shard   string
	request *api.BindRequest
	cancel  context.CancelFunc
	retryAt time.Time
}

// Server owns all worker state. Sessions only replicate it. Disconnecting the
// scheduler must not cancel an accepted binding.
type Server struct {
	mu       sync.Mutex
	entries  map[types.UID]*entry
	sessions map[string]*session
	groups   map[string]map[types.UID]struct{}
	waiting  map[string]bool
	restored chan struct{}
	queue    workqueue.TypedDelayingInterface[types.UID]
	cleanup  workqueue.TypedDelayingInterface[string]
}

func NewServer(shards ...string) *Server {
	b := &Server{entries: map[types.UID]*entry{}, sessions: map[string]*session{}, groups: map[string]map[types.UID]struct{}{},
		waiting: map[string]bool{}, restored: make(chan struct{}), queue: workqueue.NewTypedDelayingQueue[types.UID](), cleanup: workqueue.NewTypedDelayingQueue[string]()}
	for _, shard := range shards {
		b.waiting[shard] = true
	}
	return b
}

func (b *Server) Restored() <-chan struct{} { return b.restored }

func (b *Server) Get(uid types.UID) *api.BindRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e := b.entries[uid]; e != nil {
		return e.request.DeepCopy()
	}
	return nil
}

func (b *Server) ForGroup(group string) []api.BindRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	result := make([]api.BindRequest, 0, len(b.groups[group]))
	for uid := range b.groups[group] {
		result = append(result, *b.entries[uid].request.DeepCopy())
	}
	return result
}

func (b *Server) remove(uid types.UID, e *entry) {
	if e.cancel != nil {
		e.cancel()
	}
	for _, group := range e.request.Spec.SelectedFractionalGpuGroupIDs() {
		delete(b.groups[group], uid)
		if e.cancel == nil {
			b.cleanup.Add(group)
		}
		if len(b.groups[group]) == 0 {
			delete(b.groups, group)
		}
	}
	delete(b.entries, uid)
}

func (b *Server) apply(shard string, s *session, f frame) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sessions[shard] != s {
		return context.Canceled
	}
	if f.Retire != "" {
		if e := b.entries[f.Pod]; e != nil && e.shard == shard && (e.request.UID == f.Retire || e.request.Generation < f.Generation) {
			b.remove(f.Pod, e)
		}
		s.put(f.Pod, frame{Pod: f.Pod, Retire: f.Retire})
		return nil
	}
	r := f.Request
	if r == nil || r.UID == "" || PodUID(r) == "" || r.Spec.SelectedNode == "" || r.Generation < 1 {
		return fmt.Errorf("invalid binding request")
	}
	uid := PodUID(r)
	if e := b.entries[uid]; e != nil {
		if e.shard != shard {
			return fmt.Errorf("pod %s already owned by shard %q", uid, e.shard)
		}
		if r.UID == e.request.UID {
			if e.request.Generation != r.Generation || !equality.Semantic.DeepEqual(e.request.Labels, r.Labels) || !equality.Semantic.DeepEqual(e.request.Spec, r.Spec) || !equality.Semantic.DeepEqual(e.request.Annotations, r.Annotations) {
				return fmt.Errorf("binding %s changed during replay", r.UID)
			}
			s.put(uid, frame{Request: e.request})
			return nil
		}
		if r.Generation <= e.request.Generation {
			return fmt.Errorf("stale binding generation for %s", uid)
		}
		b.remove(uid, e)
	}
	b.entries[uid] = &entry{shard: shard, request: r}
	for _, group := range r.Spec.SelectedFractionalGpuGroupIDs() {
		if b.groups[group] == nil {
			b.groups[group] = map[types.UID]struct{}{}
		}
		b.groups[group][uid] = struct{}{}
	}
	s.put(uid, frame{Request: r})
	if Actionable(r) {
		b.queue.Add(uid)
	}
	return nil
}

func (b *Server) sync(stream stream) error {
	hello, err := receive(stream)
	if err != nil {
		return err
	}
	shard := hello.Shard
	b.mu.Lock()
	// Replacing the session and capturing its snapshot share the admission
	// lock. A delayed submission cannot slip between snapshot and subscription.
	if old := b.sessions[shard]; old != nil {
		close(old.stop)
	}
	s := &session{outbox: newOutbox(), stop: make(chan struct{})}
	b.sessions[shard] = s
	var snapshot []*api.BindRequest
	for _, e := range b.entries {
		if e.shard == shard {
			snapshot = append(snapshot, e.request)
		}
	}
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.sessions[shard] == s {
			delete(b.sessions, shard)
		}
	}()
	for _, r := range snapshot {
		if err = send(stream, frame{Request: r}); err != nil {
			return err
		}
	}
	if err = send(stream, frame{Barrier: true}); err != nil {
		return err
	}
	for {
		f, err := receive(stream)
		if err != nil {
			return err
		}
		if f.Barrier {
			break
		}
		if err = b.apply(shard, s, f); err != nil {
			return err
		}
	}
	b.mu.Lock()
	if b.sessions[shard] != s {
		b.mu.Unlock()
		return context.Canceled
	}
	delete(b.waiting, shard)
	if len(b.waiting) == 0 {
		select {
		case <-b.restored:
		default:
			close(b.restored)
		}
	}
	b.mu.Unlock()
	if err = send(stream, frame{Barrier: true}); err != nil {
		return err
	}
	return exchange(stream, s.stop, s.outbox, func() map[types.UID]frame {
		b.mu.Lock()
		defer b.mu.Unlock()
		return s.drain()
	}, func(f frame) error { return b.apply(shard, s, f) })
}

func (b *Server) Serve(ctx context.Context, l net.Listener, options ...grpc.ServerOption) error {
	options = append(options, grpc.MaxRecvMsgSize(maxSize), grpc.MaxSendMsgSize(maxSize),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 15 * time.Second}))
	server := grpc.NewServer(options...)
	server.RegisterService(&grpc.ServiceDesc{ServiceName: service, HandlerType: (*any)(nil), Streams: []grpc.StreamDesc{syncStream}}, b)
	stop := context.AfterFunc(ctx, server.Stop)
	defer b.queue.ShutDown()
	defer b.cleanup.ShutDown()
	defer stop()
	return server.Serve(l)
}

// RunCleanup replaces the BindRequest delete handler. Group sync can do
// Kubernetes I/O, so it must never run under the stream's admission lock.
func (b *Server) RunCleanup(ctx context.Context, syncGroup func(context.Context, string) error) {
	select {
	case <-b.restored:
	case <-ctx.Done():
		return
	}
	for {
		group, shutdown := b.cleanup.Get()
		if shutdown || ctx.Err() != nil {
			return
		}
		if err := syncGroup(ctx, group); err != nil {
			klog.ErrorS(err, "Retrying GPU reservation cleanup", "group", group)
			b.cleanup.AddAfter(group, time.Second)
		}
		b.cleanup.Done(group)
	}
}

// Run starts one worker. The workqueue serializes all generations of a UID,
// including the rollback of an interrupted PreBind, even with many workers.
func (b *Server) Run(ctx context.Context, process func(context.Context, *api.BindRequest) time.Duration) {
	select {
	case <-b.restored:
	case <-ctx.Done():
		return
	}
	for {
		uid, shutdown := b.queue.Get()
		if shutdown || ctx.Err() != nil {
			return
		}
		b.process(ctx, uid, process)
		b.queue.Done(uid)
	}
}

func (b *Server) process(parent context.Context, uid types.UID, process func(context.Context, *api.BindRequest) time.Duration) {
	b.mu.Lock()
	e := b.entries[uid]
	if e == nil || !Actionable(e.request) {
		b.mu.Unlock()
		return
	}
	// A delayed retry is keyed by Pod UID. A previous generation's timer
	// must never shorten the replacement's backoff.
	if remaining := time.Until(e.retryAt); remaining > 0 {
		b.mu.Unlock()
		b.queue.AddAfter(uid, remaining)
		return
	}
	ctx, cancel := context.WithCancel(parent)
	e.cancel = cancel
	r := e.request.DeepCopy()
	b.mu.Unlock()
	defer cancel()
	delay := process(ctx, r)
	b.mu.Lock()
	if b.entries[uid] != e || ctx.Err() != nil {
		for _, group := range e.request.Spec.SelectedFractionalGpuGroupIDs() {
			b.cleanup.Add(group)
		}
		b.mu.Unlock()
		return
	}
	e.cancel = nil
	if delay > 0 {
		e.retryAt = time.Now().Add(delay)
	}
	changed := e.request.Status != r.Status
	updated := *e.request
	updated.Status = r.Status
	e.request = &updated
	if s := b.sessions[e.shard]; s != nil && changed {
		s.put(uid, frame{Request: e.request})
	}
	b.mu.Unlock()
	if delay > 0 {
		b.queue.AddAfter(uid, delay)
	}
}

// Actionable excludes terminal and retired decisions from replay and retries.
func Actionable(bindRequest *api.BindRequest) bool {
	if bindRequest == nil || bindRequest.DeletionTimestamp != nil {
		return false
	}

	switch bindRequest.Status.Phase {
	case api.BindRequestPhaseSucceeded:
		return false
	case api.BindRequestPhaseFailed:
		return bindRequest.Spec.BackoffLimit != nil &&
			bindRequest.Status.FailedAttempts < *bindRequest.Spec.BackoffLimit
	default:
		return true
	}
}
