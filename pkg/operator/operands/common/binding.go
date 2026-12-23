// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"context"
	"fmt"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings"
	generate "github.com/kai-scheduler/KAI-scheduler/pkg/operator/cert-utils"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
)

const bindingSecret = "kai-binding-tls"

func BindingCredentials(ctx context.Context, reader client.Reader, config *kaiv1.Config) ([]client.Object, error) {
	obj, err := ObjectForKAIConfig(ctx, reader, &v1.Secret{}, bindingSecret, config.Spec.Namespace)
	if err != nil {
		return nil, err
	}
	secret := obj.(*v1.Secret)
	secret.TypeMeta = metav1.TypeMeta{Kind: "Secret", APIVersion: "v1"}
	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	for _, role := range []string{bindings.ServiceName, "scheduler"} {
		if len(secret.Data[role+".crt"]) > 0 && len(secret.Data[role+".key"]) > 0 {
			continue
		}
		crt, key, err := generate.GenerateSelfSignedCert(role, []string{role})
		if err != nil {
			return nil, fmt.Errorf("generate %s binding credentials: %w", role, err)
		}
		secret.Data[role+".crt"] = crt
		secret.Data[role+".key"] = key
	}
	return []client.Object{secret}, nil
}

func MountBindingCredentials(d *appsv1.Deployment, server bool) {
	local, peer := "scheduler", bindings.ServiceName
	if server {
		local, peer = peer, local
	}
	spec := &d.Spec.Template.Spec
	spec.Volumes = slices.DeleteFunc(spec.Volumes, func(v v1.Volume) bool { return v.Name == bindingSecret })
	spec.Volumes = append(spec.Volumes, v1.Volume{Name: bindingSecret, VolumeSource: v1.VolumeSource{
		Secret: &v1.SecretVolumeSource{SecretName: bindingSecret, Items: []v1.KeyToPath{
			{Key: local + ".key", Path: "tls.key"},
			{Key: local + ".crt", Path: "tls.crt"},
			{Key: peer + ".crt", Path: "peer.crt"},
		}},
	}})
	c := &spec.Containers[0]
	c.VolumeMounts = slices.DeleteFunc(c.VolumeMounts, func(m v1.VolumeMount) bool { return m.Name == bindingSecret })
	c.VolumeMounts = append(c.VolumeMounts, v1.VolumeMount{Name: bindingSecret, MountPath: bindings.CertDir, ReadOnly: true})
}
