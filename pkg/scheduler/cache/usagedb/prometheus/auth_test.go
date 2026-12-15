// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package prometheus

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/util/cert"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/usagedb/api"
)

// authRecorder is an HTTP server that answers every Prometheus query with one
// sample and records the Authorization header of each request.
type authRecorder struct {
	server *httptest.Server
	mutex  sync.Mutex
	seen   []string
}

func newAuthRecorder(t *testing.T) *authRecorder {
	recorder := &authRecorder{}
	recorder.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.mutex.Lock()
		recorder.seen = append(recorder.seen, r.Header.Get("Authorization"))
		recorder.mutex.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[` +
			`{"metric":{"queue_name":"team-a"},"value":[1700000000,"1"]}]}}`))
	}))
	t.Cleanup(recorder.server.Close)
	return recorder
}

func (r *authRecorder) headers() []string {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return append([]string(nil), r.seen...)
}

func caFile(t *testing.T, s *httptest.Server) string {
	return writeSecretFile(t, "ca", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})))
}

func writeSecretFile(t *testing.T, name, content string) string {
	file := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
	return file
}

func TestUsageHeaders(t *testing.T) {
	tests := []struct {
		name     string
		auth     func(t *testing.T) *api.FileAuth
		expected string
	}{
		{
			name:     "empty auth sends no header",
			auth:     func(*testing.T) *api.FileAuth { return &api.FileAuth{} },
			expected: "",
		},
		{
			name: "basic auth",
			auth: func(t *testing.T) *api.FileAuth {
				return &api.FileAuth{BasicAuth: &api.FileBasicAuth{
					UsernameFile: writeSecretFile(t, "username", "reader\n"),
					PasswordFile: writeSecretFile(t, "password", "s3cret\n"),
				}}
			},
			expected: "Basic cmVhZGVyOnMzY3JldA==", // reader:s3cret
		},
		{
			name: "basic auth without a password",
			auth: func(t *testing.T) *api.FileAuth {
				return &api.FileAuth{BasicAuth: &api.FileBasicAuth{UsernameFile: writeSecretFile(t, "username", "reader")}}
			},
			expected: "Basic cmVhZGVyOg==", // reader:
		},
		{
			name: "bearer token is the default authorization type",
			auth: func(t *testing.T) *api.FileAuth {
				return &api.FileAuth{Authorization: &api.FileAuthorization{
					CredentialsFile: writeSecretFile(t, "token", "abc123\n"),
				}}
			},
			expected: "Bearer abc123",
		},
		{
			name: "custom authorization type",
			auth: func(t *testing.T) *api.FileAuth {
				return &api.FileAuth{Authorization: &api.FileAuthorization{
					Type:            "Token",
					CredentialsFile: writeSecretFile(t, "token", "abc123"),
				}}
			},
			expected: "Token abc123",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := newAuthRecorder(t)

			auth := tt.auth(t)
			auth.CAFile = caFile(t, recorder.server)
			client, err := NewPrometheusClient(recorder.server.URL, (&api.UsageDBConfig{}).GetUsageParams(), auth)
			require.NoError(t, err)
			_, err = client.GetResourceUsage()
			require.NoError(t, err)
			headers := recorder.headers()
			require.Len(t, headers, 6)
			for _, h := range headers {
				assert.Equal(t, tt.expected, h)
			}
		})
	}
}

func TestRotation(t *testing.T) {
	recorder := newAuthRecorder(t)
	token := writeSecretFile(t, "token", "first")
	ca := caFile(t, recorder.server)
	auth := &api.FileAuth{CAFile: ca, Authorization: &api.FileAuthorization{CredentialsFile: token}}
	client, err := NewPrometheusClient(recorder.server.URL, (&api.UsageDBConfig{}).GetUsageParams(), auth)
	require.NoError(t, err)
	_, err = client.GetResourceUsage()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(token, []byte("second"), 0600))
	wrong, _, err := cert.GenerateSelfSignedCertKey("unrelated", nil, nil)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(ca, wrong, 0600))
	_, err = client.GetResourceUsage()
	require.Error(t, err)
	require.Equal(t, "tls", FailureReason(err))
	require.NoError(t, os.WriteFile(ca, []byte("invalid"), 0600))
	_, err = client.GetResourceUsage()
	require.Error(t, err)
	require.Equal(t, "tls", FailureReason(err))
	data, err := os.ReadFile(caFile(t, recorder.server))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(ca, data, 0600))
	_, err = client.GetResourceUsage()
	require.NoError(t, err)
	require.Equal(t, "Bearer first", recorder.headers()[0])
	require.Equal(t, "Bearer second", recorder.headers()[6])
}

func TestInvalidAuth(t *testing.T) {
	for _, auth := range []*api.FileAuth{
		{BasicAuth: &api.FileBasicAuth{}},
		{Authorization: &api.FileAuthorization{}},
		{Authorization: &api.FileAuthorization{Type: "bASic", CredentialsFile: "token"}},
		{BasicAuth: &api.FileBasicAuth{}, Authorization: &api.FileAuthorization{}},
	} {
		_, err := newAuthenticatedClient("https://metrics", auth)
		require.Error(t, err)
	}
	for _, address := range []string{"http://metrics", "https://token@metrics"} {
		_, err := newAuthenticatedClient(address, &api.FileAuth{})
		require.Error(t, err)
	}
}

func TestRedirect(t *testing.T) {
	target := newAuthRecorder(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same":
			http.Redirect(w, r, "/ok", 302)
		case "/ok":
			w.WriteHeader(http.StatusOK)
		default:
			http.Redirect(w, r, target.server.URL, 302)
		}
	}))
	defer server.Close()
	c, err := newAuthenticatedClient(server.URL, &api.FileAuth{CAFile: caFile(t, server), Authorization: &api.FileAuthorization{CredentialsFile: writeSecretFile(t, "token", "secret")}})
	require.NoError(t, err)
	resp, err := c.Get(server.URL + "/same")
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	_, err = c.Get(server.URL)
	require.ErrorIs(t, err, errRedirect)
	require.Empty(t, target.headers())
}
