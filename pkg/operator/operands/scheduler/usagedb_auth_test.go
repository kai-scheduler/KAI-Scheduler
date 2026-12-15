// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scheduler

import (
	"context"
	"testing"

	monitoring "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"

	usagedbapi "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/usagedb/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
	kaiv1scheduler "github.com/kai-scheduler/api/kai/v1/scheduler"
	db "github.com/kai-scheduler/api/usagedb"
)

const usageDBAuthTestNamespace = "kai-scheduler"

func usageDBSecretKey(name, key string) *corev1.SecretKeySelector {
	return &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: name},
		Key:                  key,
	}
}

func usageDBSecret(name string, keys ...string) *corev1.Secret {
	data := map[string][]byte{}
	for _, key := range keys {
		data[key] = []byte("value")
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: usageDBAuthTestNamespace, Labels: map[string]string{authLabel: "true"}},
		Data:       data,
	}
}

func usageDBAuthTestConfig() *kaiv1.Config {
	config := &kaiv1.Config{Spec: kaiv1.ConfigSpec{
		Global:    &kaiv1.GlobalConfig{},
		Namespace: usageDBAuthTestNamespace,
		Scheduler: &kaiv1scheduler.Scheduler{},
	}}
	config.Spec.SetDefaultsWhereNeeded()
	return config
}

func usageDBAuthTestShard(auth *db.Auth) *kaiv1.SchedulingShard {
	shard := &kaiv1.SchedulingShard{Spec: kaiv1.SchedulingShardSpec{
		UsageDBConfig: &usagedbapi.UsageDBConfig{
			ClientType:       "prometheus",
			ConnectionString: "https://metrics.example.com/prometheus",
			Auth:             auth,
		},
	}}
	shard.Spec.SetDefaultsWhereNeeded()
	return shard
}

func TestRenderUsageDBAuth(t *testing.T) {
	ctx := context.Background()
	config := usageDBAuthTestConfig()
	secret := usageDBSecret("private-login", "user", "pass", "token")
	ca := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "roots", Namespace: usageDBAuthTestNamespace}, Data: map[string]string{"bundle": "pem"}}
	reader := fake.NewClientBuilder().WithObjects(secret, ca).Build()
	auth := &db.Auth{BasicAuth: &monitoring.BasicAuth{Username: *usageDBSecretKey(secret.Name, "user"), Password: *usageDBSecretKey(secret.Name, "pass")}, TLS: &db.TLS{CA: &monitoring.SecretOrConfigMap{ConfigMap: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: ca.Name}, Key: "bundle"}}}}
	shard := usageDBAuthTestShard(auth)
	op := NewSchedulerForShard(shard)
	render := func() (*appsv1.Deployment, *corev1.ConfigMap) {
		d, err := op.deploymentForShard(ctx, reader, config, shard)
		require.NoError(t, err)
		cm, err := op.configMapForShard(ctx, reader, config, shard)
		require.NoError(t, err)
		return d.(*appsv1.Deployment), cm.(*corev1.ConfigMap)
	}
	d, cm := render()
	pod := d.Spec.Template.Spec
	require.Len(t, pod.Volumes, 2)
	assert.Equal(t, corev1.VolumeMount{Name: usageDBAuthVolumeName, MountPath: usageDBAuthMountPath, ReadOnly: true}, pod.Containers[0].VolumeMounts[1])
	sources := pod.Volumes[1].Projected.Sources
	require.Len(t, sources, 3)
	assert.Equal(t, corev1.KeyToPath{Key: "user", Path: "username"}, sources[0].Secret.Items[0])
	assert.Equal(t, corev1.KeyToPath{Key: "pass", Path: "password"}, sources[1].Secret.Items[0])
	assert.Equal(t, corev1.KeyToPath{Key: "bundle", Path: "ca.crt"}, sources[2].ConfigMap.Items[0])
	decode := func(cm *corev1.ConfigMap) *usagedbapi.FileAuth {
		raw := cm.Data["config.yaml"]
		assert.NotContains(t, raw, secret.Name)
		var cfg conf.SchedulerConfiguration
		require.NoError(t, yaml.Unmarshal([]byte(raw), &cfg))
		require.NotNil(t, cfg.UsageDBConfig)
		assert.Nil(t, cfg.UsageDBConfig.Auth)
		return cfg.UsageDBAuth
	}
	require.Equal(t, &usagedbapi.FileAuth{BasicAuth: &usagedbapi.FileBasicAuth{UsernameFile: "/etc/usage-db-auth/username", PasswordFile: "/etc/usage-db-auth/password"}, CAFile: "/etc/usage-db-auth/ca.crt"}, decode(cm))
	secret.Data["user"] = []byte("rotated")
	require.NoError(t, reader.Update(ctx, secret))
	d2, cm2 := render()
	assert.Equal(t, d, d2)
	assert.Equal(t, cm, cm2)
	auth.BasicAuth = nil
	auth.Authorization = &monitoring.SafeAuthorization{Credentials: usageDBSecretKey(secret.Name, "token")}
	auth.TLS = nil
	d, cm = render()
	assert.Equal(t, "credentials", d.Spec.Template.Spec.Volumes[1].Projected.Sources[0].Secret.Items[0].Path)
	assert.Equal(t, &usagedbapi.FileAuthorization{Type: "Bearer", CredentialsFile: "/etc/usage-db-auth/credentials"}, decode(cm).Authorization)
	shard.Spec.UsageDBConfig.Auth = nil
	d, cm = render()
	assert.Len(t, d.Spec.Template.Spec.Volumes, 1)
	assert.Len(t, d.Spec.Template.Spec.Containers[0].VolumeMounts, 1)
	assert.NotContains(t, cm.Data["config.yaml"], "usageDBAuth")
}

func TestUsageDBAuthPreflight(t *testing.T) {
	ctx := context.Background()
	config := usageDBAuthTestConfig()
	secret := usageDBSecret("login", "user")
	secret.Labels = nil
	auth := &db.Auth{BasicAuth: &monitoring.BasicAuth{Username: *usageDBSecretKey("login", "user")}}
	shard := usageDBAuthTestShard(auth)
	check := func(want string, objects ...client.Object) {
		reader := fake.NewClientBuilder().WithObjects(objects...).Build()
		desired, err := NewSchedulerForShard(shard).DesiredState(ctx, reader, config)
		require.ErrorContains(t, err, want)
		require.Empty(t, desired)
	}
	check("basicAuth.username")
	check(authLabel, secret)
	check("missing Secret key", usageDBSecret("login", "wrong"))
	auth.BasicAuth = nil
	auth.TLS = &db.TLS{CA: &monitoring.SecretOrConfigMap{ConfigMap: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "roots"}, Key: "ca"}}}
	check("tls.ca.configMap")
	auth.TLS.CA = &monitoring.SecretOrConfigMap{Secret: usageDBSecretKey("login", "user")}
	v, err := usageDBAuthVolume(ctx, fake.NewClientBuilder().WithObjects(secret).Build(), usageDBAuthTestNamespace, shard.Spec.UsageDBConfig)
	require.NoError(t, err)
	require.Equal(t, "ca.crt", v.Projected.Sources[0].Secret.Items[0].Path)
	for _, addr := range []string{"", "http://metrics", "https://token@metrics"} {
		shard.Spec.UsageDBConfig.ConnectionString = addr
		check("https")
	}
}
