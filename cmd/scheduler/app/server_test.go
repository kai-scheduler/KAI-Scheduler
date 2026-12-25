// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/cmd/scheduler/app/options"
)

func TestUnauthorizedRoundTripper_PassesNonUnauthorizedResponses(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
	}{
		{"200 OK", http.StatusOK},
		{"403 Forbidden", http.StatusForbidden},
		{"404 Not Found", http.StatusNotFound},
		{"500 Internal Server Error", http.StatusInternalServerError},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.statusCode)
			}))
			defer server.Close()

			transport := wrapExitOnUnauthorized(http.DefaultTransport)
			req, _ := http.NewRequest("GET", server.URL, nil)
			resp, err := transport.RoundTrip(req)

			assert.NoError(t, err)
			assert.Equal(t, tc.statusCode, resp.StatusCode)
		})
	}
}

func TestBuildSchedulerParamsDeferredResizePreemption(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{name: "default is disabled", want: false},
		{name: "enabled", args: []string{"--deferred-resize-preemption=true"}, want: true},
		{name: "bare flag enables", args: []string{"--deferred-resize-preemption"}, want: true},
		{name: "explicitly disabled", args: []string{"--deferred-resize-preemption=false"}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opt := options.NewServerOption()
			fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
			opt.AddFlags(fs)
			require.NoError(t, fs.Parse(tt.args))

			assert.Equal(t, tt.want, BuildSchedulerParams(opt).DeferredResizePreemption)
		})
	}
}

func TestLeaderElectionResourceName(t *testing.T) {
	tests := []struct {
		name string
		opt  *options.ServerOption
		want string
	}{
		{
			name: "shard name wins over empty partition",
			opt: &options.ServerOption{
				SchedulerName:      "kai-scheduler",
				ShardName:          "default",
				NodePoolLabelValue: "",
			},
			want: "kai-scheduler-default",
		},
		{
			name: "second empty-partition shard stays unique",
			opt: &options.ServerOption{
				SchedulerName:      "kai-scheduler",
				ShardName:          "catch-all",
				NodePoolLabelValue: "",
			},
			want: "kai-scheduler-catch-all",
		},
		{
			name: "shard name wins over partition label",
			opt: &options.ServerOption{
				SchedulerName:      "kai-scheduler",
				ShardName:          "gpu-shard",
				NodePoolLabelValue: "gpu-nodes",
			},
			want: "kai-scheduler-gpu-shard",
		},
		{
			name: "standalone scheduler keeps partition-based name",
			opt: &options.ServerOption{
				SchedulerName:      "kai-scheduler",
				NodePoolLabelValue: "dra",
			},
			want: "kai-scheduler-dra",
		},
		{
			name: "standalone default scheduler keeps bare scheduler name",
			opt: &options.ServerOption{
				SchedulerName: "kai-scheduler",
			},
			want: "kai-scheduler",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, leaderElectionResourceName(tt.opt))
		})
	}

	defaultShard := leaderElectionResourceName(&options.ServerOption{
		SchedulerName: "kai-scheduler",
		ShardName:     "default",
	})
	otherShard := leaderElectionResourceName(&options.ServerOption{
		SchedulerName: "kai-scheduler",
		ShardName:     "catch-all",
	})
	assert.NotEqual(t, defaultShard, otherShard,
		"two shards with empty partitionLabelValue must not share a Lease")
}
