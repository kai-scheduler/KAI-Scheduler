// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Package allocprobe records allocation diagnostics on the scale experiment branches.
package allocprobe

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"
)

type Fields map[string]any

func Emit(event string, f Fields) {
	f["event"] = event
	f["us"] = time.Now().UnixMicro()
	data, err := json.Marshal(f)
	if err == nil {
		fmt.Println("KAI_ALLOC", string(data))
	}
}

func Since(t time.Time) int64 { return time.Since(t).Microseconds() }

func Result(err error) string {
	if err == nil {
		return "ok"
	}
	return string(apierrors.ReasonForError(err))
}

// Swap counters once per action. Predicate and score workers run concurrently.
var (
	Orders, Predicates, Scores, BindAttempts, Discards             atomic.Int64
	Solves, Simulations, Builders, EmptyQueue                      atomic.Int64
	AffinityInit, IdleInit, TopologyInit, Affinity, Idle, Topology atomic.Int64
	Lookup, CacheHit, Miss, Cursor, Reset, PopulatedReset          atomic.Int64
)

func Phase(session, name string, start time.Time, counts map[string]int) {
	f := Fields{"session": session, "phase": name, "elapsed": Since(start), "pods": counts,
		"orders": Orders.Swap(0), "predicates": Predicates.Swap(0), "scores": Scores.Swap(0),
		"binds": BindAttempts.Swap(0), "discard": Discards.Swap(0),
		"solves": Solves.Swap(0), "simulations": Simulations.Swap(0), "builders": Builders.Swap(0), "empty": EmptyQueue.Swap(0),
		"affinityInit": AffinityInit.Swap(0), "idleInit": IdleInit.Swap(0), "topologyInit": TopologyInit.Swap(0),
		"affinity": Affinity.Swap(0), "idle": Idle.Swap(0), "topology": Topology.Swap(0),
		"lookup": Lookup.Swap(0), "hit": CacheHit.Swap(0), "miss": Miss.Swap(0), "cursor": Cursor.Swap(0),
		"reset": Reset.Swap(0), "populated": PopulatedReset.Swap(0), "goroutines": runtime.NumGoroutine()}
	if name == "open" || name == "allocate" || name == "close" {
		cpu, err := os.ReadFile("/sys/fs/cgroup/cpu.stat")
		if err == nil {
			f["cpu"] = string(cpu)
		}
	}
	Emit("phase", f)
}

func Configure(config *rest.Config, component string) {
	Emit("client", Fields{"component": component, "qps": config.QPS, "burst": config.Burst, "procs": runtime.GOMAXPROCS(0)})
	config.Wrap(func(rt http.RoundTripper) http.RoundTripper { return &observer{rt} })
}

type observer struct{ http.RoundTripper }

func (o *observer) WrappedRoundTripper() http.RoundTripper { return o.RoundTripper }

// Observe individual responses before client-go retries. Never record URLs,
// credentials, request bodies or arbitrary error text.
func (o *observer) RoundTrip(r *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := o.RoundTripper.RoundTrip(r)
	elapsed := Since(start)
	code := 0
	if resp != nil {
		code = resp.StatusCode
	}
	if code >= 400 || err != nil || elapsed >= 100000 {
		resource := "other"
		for _, key := range []string{"binding", "bindrequests", "podgroups", "pods", "nodes", "leases", "events"} {
			if strings.Contains(r.URL.Path, "/"+key) {
				resource = key
				break
			}
		}
		f := Fields{"method": r.Method, "resource": resource, "elapsed": elapsed, "code": code}
		if resp != nil {
			f["retry"] = resp.Header.Get("Retry-After")
		}
		Emit("http", f)
	}
	return resp, err
}
