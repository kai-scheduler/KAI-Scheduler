// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Package bindings replicates pending placements between a scheduler shard and
// the binder. Only Kubernetes' pods/binding subresource commits placement.
package bindings

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/protobuf/types/known/wrapperspb"
	"k8s.io/apimachinery/pkg/types"

	api "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

const (
	AllocatedAt = "kai.scheduler/allocated-at"
	Port        = 9443
	CertDir     = "/etc/kai/binding"
	ServiceName = "binder"
	service     = "kai.binding.v1.Binder"
	maxSize     = 16 << 20
)

// Both peers pin the other role's certificate. The operator mounts only the
// local private key and the two public certificates in each workload.
func Credentials(dir string, server bool) (credentials.TransportCredentials, error) {
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"))
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "peer.crt"))
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(data) {
		return nil, fmt.Errorf("invalid binding peer certificate")
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}
	if server {
		cfg.ClientCAs = roots
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
	} else {
		cfg.RootCAs = roots
		cfg.ServerName = ServiceName
	}
	return credentials.NewTLS(cfg), nil
}

func Dial(address, dir string) (*grpc.ClientConn, error) {
	creds, err := Credentials(dir, false)
	if err != nil {
		return nil, err
	}
	return grpc.NewClient(address, grpc.WithTransportCredentials(creds),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: 30 * time.Second, Timeout: 10 * time.Second, PermitWithoutStream: false}),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxSize), grpc.MaxCallSendMsgSize(maxSize)))
}

// The RPC uses protobuf BytesValue frames with the existing versioned API JSON
// encoding. This preserves quantities, nested DRA types and plugin metadata.
// A snapshot ends with Barrier. Subsequent frames are ordered deltas on the
// same stream. A broken stream always starts again with a complete snapshot.
type frame struct {
	Shard      string
	Request    *api.BindRequest
	Pod        types.UID
	Retire     types.UID
	Generation int64
	Barrier    bool
}

type stream interface {
	Context() context.Context
	SendMsg(any) error
	RecvMsg(any) error
}

func send(s stream, f frame) error {
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return s.SendMsg(wrapperspb.Bytes(data))
}

func receive(s stream) (frame, error) {
	var msg wrapperspb.BytesValue
	if err := s.RecvMsg(&msg); err != nil {
		return frame{}, err
	}
	var f frame
	err := json.Unmarshal(msg.Value, &f)
	return f, err
}

func PodUID(r *api.BindRequest) types.UID {
	for _, owner := range r.OwnerReferences {
		if owner.Kind == "Pod" && owner.Name == r.Spec.PodName {
			return owner.UID
		}
	}
	return ""
}

// Outgoing updates are coalesced by Pod while the transport is backpressured.
// The owner protects pending with its mutex. Network I/O never holds that lock.
type outbox struct {
	pending map[types.UID]frame
	wake    chan struct{}
}

func newOutbox() *outbox {
	return &outbox{pending: make(map[types.UID]frame), wake: make(chan struct{}, 1)}
}

func (o *outbox) put(uid types.UID, f frame) {
	o.pending[uid] = f
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

func (o *outbox) drain() map[types.UID]frame {
	batch := o.pending
	o.pending = make(map[types.UID]frame)
	return batch
}

// Receive concurrently with sending so that flow control in one direction
// cannot prevent progress in the other. Returning closes the RPC and its reader.
func exchange(s stream, stop <-chan struct{}, out *outbox, drain func() map[types.UID]frame, apply func(frame) error) error {
	done := make(chan error, 1)
	go func() {
		for {
			f, err := receive(s)
			if err == nil {
				err = apply(f)
			}
			if err != nil {
				done <- err
				return
			}
		}
	}()
	for {
		select {
		case <-stop:
			return context.Canceled
		case <-s.Context().Done():
			return s.Context().Err()
		case err := <-done:
			return err
		case <-out.wake:
			for _, f := range drain() {
				if err := send(s, f); err != nil {
					return err
				}
			}
		}
	}
}

var syncStream = grpc.StreamDesc{
	StreamName:    "Sync",
	ServerStreams: true, ClientStreams: true,
	Handler: func(srv any, s grpc.ServerStream) error { return srv.(*Server).sync(s) },
}
