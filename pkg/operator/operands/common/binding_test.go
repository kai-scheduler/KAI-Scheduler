// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
)

func TestBindingCredentials(t *testing.T) {
	ctx := t.Context()
	client := fake.NewClientBuilder().Build()
	config := &kaiv1.Config{}
	config.Spec.Namespace = "kai-scheduler"
	objs, err := BindingCredentials(ctx, client, config)
	require.NoError(t, err)
	secret := objs[0].(*v1.Secret)
	require.NoError(t, client.Create(ctx, secret))
	reconciled, err := BindingCredentials(ctx, client, config)
	require.NoError(t, err)
	require.Equal(t, secret.Data, reconciled[0].(*v1.Secret).Data)

	mount := func(server bool) string {
		d := &appsv1.Deployment{}
		spec := &d.Spec.Template.Spec
		spec.Containers = []v1.Container{{}}
		MountBindingCredentials(d, server)
		MountBindingCredentials(d, server)
		require.Len(t, spec.Volumes, 1)
		require.Len(t, spec.Containers[0].VolumeMounts, 1)
		volume := spec.Volumes[0].Secret
		require.Equal(t, secret.Name, volume.SecretName)
		require.Len(t, volume.Items, 3)
		dir := t.TempDir()
		for _, item := range volume.Items {
			if server {
				require.NotEqual(t, "scheduler.key", item.Key)
			} else {
				require.NotEqual(t, "binder.key", item.Key)
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, item.Path), secret.Data[item.Key], 0600))
		}
		return dir
	}
	serverDir, clientDir := mount(true), mount(false)
	creds, err := bindings.Credentials(serverDir, true)
	require.NoError(t, err)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	b := bindings.NewServer()
	go func() { _ = b.Serve(ctx, listener, grpc.Creds(creds)) }()
	conn, err := bindings.Dial(listener.Addr().String(), clientDir)
	require.NoError(t, err)
	scheduler := bindings.NewClient(conn, "")
	go scheduler.Run(ctx)
	require.Eventually(t, scheduler.Ready, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, os.WriteFile(filepath.Join(clientDir, "peer.crt"), []byte("invalid"), 0600))
	_, err = bindings.Dial(listener.Addr().String(), clientDir)
	require.Error(t, err)
}
