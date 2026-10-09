// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package evictor

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestDeletePodUsesUIDPreconditionWithoutConditionPatch(t *testing.T) {
	pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "default", UID: "original"}}
	kubeClient := fake.NewSimpleClientset(pod)
	evictor := New(kubeClient, true)

	require.NoError(t, evictor.DeletePod(context.Background(), pod))
	actions := kubeClient.Actions()
	require.Len(t, actions, 1)
	action, ok := actions[0].(clienttesting.DeleteAction)
	require.True(t, ok)
	require.Equal(t, pod.Name, action.GetName())
	require.Equal(t, pod.Namespace, action.GetNamespace())
	options := action.GetDeleteOptions()
	require.NotNil(t, options.Preconditions)
	require.NotNil(t, options.Preconditions.UID)
	require.Equal(t, pod.UID, *options.Preconditions.UID)
}

func TestDeletePodRejectsMissingUID(t *testing.T) {
	kubeClient := fake.NewSimpleClientset()
	evictor := New(kubeClient, false)
	pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "default"}}

	require.ErrorContains(t, evictor.DeletePod(context.Background(), pod), "without UID")
	require.Empty(t, kubeClient.Actions())
}
