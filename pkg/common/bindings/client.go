// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package bindings

import (
	"context"
	"fmt"
	"sync"
	"time"

	"google.golang.org/grpc"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/uuid"
	"k8s.io/klog/v2"

	api "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

const maxPending = 100000

type Client struct {
	mu       sync.Mutex
	conn     *grpc.ClientConn
	shard    string
	ready    bool
	requests map[types.UID]*api.BindRequest
	retiring map[types.UID]*api.BindRequest
	out      *outbox
}

func NewClient(conn *grpc.ClientConn, shard string) *Client {
	return &Client{conn: conn, shard: shard, requests: map[types.UID]*api.BindRequest{}, retiring: map[types.UID]*api.BindRequest{}, out: newOutbox()}
}

// Submit only records desired state. The stream and the binder's workers run
// independently of the scheduling cycle. A new decision supersedes the prior
// generation. Retransmitting an unchanged decision keeps the same operation ID.
func (c *Client) Submit(request *api.BindRequest) error {
	r := request.DeepCopy()
	uid := PodUID(r)
	if uid == "" || r.Namespace == "" || r.Spec.SelectedNode == "" {
		return fmt.Errorf("incomplete binding for %s/%s", r.Namespace, r.Spec.PodName)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.requests[uid]
	if old == nil && c.retiring[uid] == nil && len(c.requests)+len(c.retiring) >= maxPending {
		return fmt.Errorf("binder queue is full")
	}
	r.Generation = 1
	if old != nil {
		if equality.Semantic.DeepEqual(old.Spec, r.Spec) && equality.Semantic.DeepEqual(old.Annotations, r.Annotations) && equality.Semantic.DeepEqual(old.Labels, r.Labels) {
			return nil
		}
		r.Generation = old.Generation + 1
	}
	if previous := c.retiring[uid]; previous != nil {
		// The next submission replaces the unsent retirement. The binder may
		// still have the previous decision.
		r.Generation = max(r.Generation, previous.Generation+1)
	}
	r.UID = uuid.NewUUID()
	r.CreationTimestamp = metav1.NewTime(time.Now().UTC().Truncate(time.Second))
	r.Status = api.BindRequestStatus{}
	delete(c.retiring, uid)
	c.requests[uid] = r
	c.out.put(uid, frame{Request: r})
	return nil
}

func (c *Client) Ready() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ready
}

func (c *Client) List(selector labels.Selector) ([]*api.BindRequest, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make([]*api.BindRequest, 0, len(c.requests))
	for _, r := range c.requests {
		if selector.Matches(labels.Set(r.Labels)) {
			result = append(result, r.DeepCopy())
		}
	}
	return result, nil
}

// Forget is conditional on the decision, so a late snapshot cannot retire a
// replacement. Keep the tombstone until the binder confirms removal.
func (c *Client) Forget(r *api.BindRequest) {
	uid := PodUID(r)
	c.mu.Lock()
	defer c.mu.Unlock()
	if old := c.requests[uid]; old != nil && old.UID == r.UID {
		delete(c.requests, uid)
		c.retiring[uid] = old
		c.out.put(uid, frame{Pod: uid, Retire: r.UID, Generation: r.Generation})
	}
}

// PendingRemovals identifies each retirement that still needs to be replayed
// if the stream closes before the binder acknowledges it.
func (c *Client) PendingRemovals() []types.NamespacedName {
	c.mu.Lock()
	defer c.mu.Unlock()
	pending := make([]types.NamespacedName, 0, len(c.retiring))
	for _, r := range c.retiring {
		pending = append(pending, types.NamespacedName{Namespace: r.Namespace, Name: r.Name})
	}
	return pending
}

// Prune visits immutable decisions outside the stream lock. Forget checks
// the operation ID again so a concurrent replacement cannot be retired.
func (c *Client) Prune(stale func(*api.BindRequest) bool) {
	c.mu.Lock()
	requests := make([]*api.BindRequest, 0, len(c.requests))
	for _, r := range c.requests {
		requests = append(requests, r)
	}
	c.mu.Unlock()
	for _, r := range requests {
		if stale(r) {
			c.Forget(r)
		}
	}
}

func (c *Client) Run(ctx context.Context) {
	defer c.conn.Close()
	for ctx.Err() == nil {
		err := c.sync(ctx)
		c.mu.Lock()
		// Fence any receive still returning from the disconnected stream.
		c.out = newOutbox()
		c.ready = false
		c.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		klog.ErrorS(err, "Reconnecting binder stream", "shard", c.shard)
		if logger := klog.V(4); logger.Enabled() {
			logger.InfoS("Retrying unacknowledged binding removals", "requests", c.PendingRemovals())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (c *Client) apply(f frame, initial bool, out *outbox) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if out != c.out {
		return context.Canceled
	}
	if f.Barrier {
		c.ready = true
		return nil
	}
	if f.Retire != "" {
		if old := c.retiring[f.Pod]; old != nil && old.UID == f.Retire {
			delete(c.retiring, f.Pod)
		}
		return nil
	}
	r := f.Request
	if r == nil || PodUID(r) == "" {
		return fmt.Errorf("binder returned invalid placement")
	}
	uid := PodUID(r)
	if c.retiring[uid] != nil {
		return nil
	}
	current := c.requests[uid]
	if current == nil {
		if initial {
			c.requests[uid] = r
		}
		return nil
	}
	if current.UID == r.UID && current.Status != r.Status {
		// Keep the scheduler's original desired state. Only the binder owns
		// the outcome. Old status must not change a newer decision.
		updated := *current
		updated.Status = r.Status
		c.requests[uid] = &updated
	}
	return nil
}

func (c *Client) sync(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	s, err := c.conn.NewStream(ctx, &syncStream, "/"+service+"/Sync")
	if err != nil {
		return err
	}
	if err = send(s, frame{Shard: c.shard}); err != nil {
		return err
	}
	c.mu.Lock()
	out := c.out
	c.mu.Unlock()
	for {
		f, err := receive(s)
		if err != nil {
			return err
		}
		if f.Barrier {
			break
		}
		if err = c.apply(f, true, out); err != nil {
			return err
		}
	}
	c.mu.Lock()
	// Reset the delta queue atomically with taking the replay snapshot.
	c.out = newOutbox()
	out = c.out
	replay := make([]frame, 0, len(c.requests)+len(c.retiring))
	for _, r := range c.requests {
		replay = append(replay, frame{Request: r})
	}
	for uid, id := range c.retiring {
		replay = append(replay, frame{Pod: uid, Retire: id.UID, Generation: id.Generation})
	}
	c.mu.Unlock()
	for _, f := range replay {
		if err = send(s, f); err != nil {
			return err
		}
	}
	if err = send(s, frame{Barrier: true}); err != nil {
		return err
	}
	return exchange(s, nil, out, func() map[types.UID]frame {
		c.mu.Lock()
		defer c.mu.Unlock()
		return out.drain()
	}, func(f frame) error { return c.apply(f, false, out) })
}
