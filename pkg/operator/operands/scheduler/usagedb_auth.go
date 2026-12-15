// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scheduler

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/usagedb/api"
	db "github.com/kai-scheduler/api/usagedb"
)

const (
	usageDBAuthVolumeName = "usage-db-auth"
	usageDBAuthMountPath  = "/etc/usage-db-auth"
	caSecretField         = "tls.ca.secret"
	authLabel             = "kai.scheduler/usage-db-auth"
)

type authSource struct {
	field, name, key, file string
	configMap              bool
}

// Keep the file paths, projections and watch dependencies in the same order.
func authFiles(auth *db.Auth) (*api.FileAuth, []authSource) {
	if auth == nil {
		return nil, nil
	}
	files := &api.FileAuth{}
	var sources []authSource
	secret := func(field, file string, ref corev1.SecretKeySelector) string {
		sources = append(sources, authSource{field: field, file: file, name: ref.Name, key: ref.Key})
		return usageDBAuthMountPath + "/" + file
	}
	if b := auth.BasicAuth; b != nil {
		files.BasicAuth = &api.FileBasicAuth{UsernameFile: secret("basicAuth.username", "username", b.Username)}
		if b.Password.Name != "" {
			files.BasicAuth.PasswordFile = secret("basicAuth.password", "password", b.Password)
		}
	}
	if h := auth.Authorization; h != nil && h.Credentials != nil {
		scheme, _ := db.AuthorizationType(h.Type) // Validated before rendering.
		files.Authorization = &api.FileAuthorization{Type: scheme, CredentialsFile: secret("authorization.credentials", "credentials", *h.Credentials)}
	}
	if auth.TLS != nil && auth.TLS.CA != nil {
		ca := auth.TLS.CA
		if ca.Secret != nil {
			files.CAFile = secret(caSecretField, "ca.crt", *ca.Secret)
		}
		if cm := ca.ConfigMap; cm != nil {
			sources = append(sources, authSource{field: "tls.ca.configMap", file: "ca.crt", name: cm.Name, key: cm.Key, configMap: true})
			files.CAFile = usageDBAuthMountPath + "/ca.crt"
		}
	}
	return files, sources
}

// ReferencesUsageDBAuth matches a Secret or ConfigMap event in the KAI namespace.
func ReferencesUsageDBAuth(cfg *db.UsageDBConfig, obj client.Object) bool {
	if cfg == nil {
		return false
	}
	_, cm := obj.(*corev1.ConfigMap)
	_, sources := authFiles(cfg.Auth)
	for _, s := range sources {
		if cm == s.configMap && obj.GetName() == s.name {
			return true
		}
	}
	return false
}

func (s authSource) projection(ctx context.Context, reader client.Reader, namespace string) (corev1.VolumeProjection, error) {
	var projection corev1.VolumeProjection
	ref := client.ObjectKey{Namespace: namespace, Name: s.name}
	items := []corev1.KeyToPath{{Key: s.key, Path: s.file}}
	name := corev1.LocalObjectReference{Name: s.name}
	if s.configMap {
		cm := &corev1.ConfigMap{}
		if err := reader.Get(ctx, ref, cm); err != nil {
			return projection, err
		}
		_, text := cm.Data[s.key]
		_, binary := cm.BinaryData[s.key]
		if !text && !binary {
			return projection, fmt.Errorf("missing ConfigMap key")
		}
		projection.ConfigMap = &corev1.ConfigMapProjection{LocalObjectReference: name, Items: items}
	} else {
		secret := &corev1.Secret{}
		if err := reader.Get(ctx, ref, secret); err != nil {
			return projection, err
		}
		if s.field != caSecretField && secret.Labels[authLabel] != "true" {
			return projection, fmt.Errorf("Secret requires label %s=true", authLabel)
		}
		if _, ok := secret.Data[s.key]; !ok {
			return projection, fmt.Errorf("missing Secret key")
		}
		projection.Secret = &corev1.SecretProjection{LocalObjectReference: name, Items: items}
	}
	return projection, nil
}

func usageDBAuthVolume(ctx context.Context, reader client.Reader, namespace string, cfg *db.UsageDBConfig) (*corev1.Volume, error) {
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid usageDBConfig.auth: %w", err)
	}
	if cfg == nil || cfg.Auth == nil {
		return nil, nil
	}
	_, sources := authFiles(cfg.Auth)
	if len(sources) == 0 {
		return nil, nil
	}
	projected := &corev1.ProjectedVolumeSource{DefaultMode: ptr.To(corev1.ProjectedVolumeSourceDefaultMode)}
	for _, s := range sources {
		p, err := s.projection(ctx, reader, namespace)
		if err != nil {
			return nil, fmt.Errorf("usageDBConfig.auth.%s (%s/%s key %q): %w", s.field, namespace, s.name, s.key, err)
		}
		projected.Sources = append(projected.Sources, p)
	}
	return &corev1.Volume{Name: usageDBAuthVolumeName, VolumeSource: corev1.VolumeSource{Projected: projected}}, nil
}
