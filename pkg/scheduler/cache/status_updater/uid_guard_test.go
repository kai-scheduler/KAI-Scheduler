// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package status_updater

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/client-go/kubernetes/fake"
	faketesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/record"

	kaifake "github.com/kai-scheduler/api/client/clientset/versioned/fake"
)

func TestPodPatchWithUID(t *testing.T) {
	for _, patch := range []string{
		`{"status":{"conditions":[{"type":"PodScheduled","status":"True"}]}}`,
		`{"metadata":{"labels":{"placement":"node0"},"resourceVersion":"42"}}`,
		`{"metadata":{"uid":"wrong"},"status":{}}`,
	} {
		t.Run(patch, func(t *testing.T) {
			guarded, err := podPatchWithUID([]byte(patch), "original")
			require.NoError(t, err)
			var expected, actual map[string]any
			require.NoError(t, json.Unmarshal([]byte(patch), &expected))
			require.NoError(t, json.Unmarshal(guarded, &actual))
			metadata, ok := expected["metadata"].(map[string]any)
			if !ok {
				metadata = map[string]any{}
				expected["metadata"] = metadata
			}
			metadata["uid"] = "original"
			assert.Equal(t, expected, actual)
		})
	}
}

func TestInvalidPodPatchDropsPendingUpdate(t *testing.T) {
	for _, test := range []struct {
		name  string
		uid   types.UID
		patch string
	}{
		{name: "missing UID", patch: `{"status":{}}`},
		{name: "malformed JSON", uid: "original", patch: `{`},
		{name: "null", uid: "original", patch: `null`},
		{name: "array", uid: "original", patch: `[]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			kube := fake.NewSimpleClientset()
			updater := New(kube, kaifake.NewSimpleClientset(), record.NewFakeRecorder(10), 1, false, "")
			pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "default", UID: test.uid}}
			key := updater.keyForPodStatusPayload(pod.Name, pod.Namespace, pod.UID)
			updater.inFlightPods.Store(key, &inflightUpdate{object: pod, patchData: []byte(test.patch)})
			updater.processPayload(context.Background(), &updatePayload{key: key, objectType: podType})
			assert.Empty(t, kube.Actions(), "invalid patches must not reach Kubernetes")
			_, pending := updater.inFlightPods.Load(key)
			assert.False(t, pending)
		})
	}
}

func TestQueuedPodPatchGuardsUIDAndDropsReplacement(t *testing.T) {
	for _, status := range []bool{false, true} {
		for _, invalid := range []bool{false, true} {
			name := map[bool]string{false: "labels", true: "status"}[status] + "/" +
				map[bool]string{false: "conflict", true: "invalid"}[invalid]
			t.Run(name, func(t *testing.T) {
				original := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "default", UID: "original"}}
				replacement := original.DeepCopy()
				replacement.UID = "replacement"
				kubeClient := fake.NewSimpleClientset(replacement)
				updater := New(kubeClient, kaifake.NewSimpleClientset(), record.NewFakeRecorder(10), 1, false, "")
				updater.updateQueueIn = make(chan *updatePayload, 1)
				patchCalls := 0
				kubeClient.PrependReactor("patch", "pods", func(action faketesting.Action) (bool, runtime.Object, error) {
					patchCalls++
					patchAction := action.(faketesting.PatchAction)
					var body map[string]any
					require.NoError(t, json.Unmarshal(patchAction.GetPatch(), &body))
					metadata, ok := body["metadata"].(map[string]any)
					require.True(t, ok)
					assert.Equal(t, string(original.UID), metadata["uid"], "queued patch must constrain Pod identity")
					if status {
						assert.Equal(t, "status", patchAction.GetSubresource())
						assert.Contains(t, body, "status")
					} else {
						assert.Empty(t, patchAction.GetSubresource())
						assert.Equal(t, map[string]any{"placement": "node0"}, metadata["labels"])
					}
					if invalid {
						return true, nil, apierrors.NewInvalid(schema.GroupKind{Kind: "Pod"}, original.Name,
							field.ErrorList{field.Invalid(field.NewPath("metadata", "uid"), original.UID, "field is immutable")})
					}
					return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "pods"}, original.Name,
						errors.New("UID does not match the replacement Pod"))
				})
				if status {
					require.NoError(t, updater.updatePodCondition(original, &v1.PodCondition{
						Type: v1.PodScheduled, Status: v1.ConditionTrue, Reason: "Scheduled"}))
				} else {
					updater.PatchPodLabels(original, map[string]any{"placement": "node0"})
				}
				payload := <-updater.updateQueueIn
				_, pending := updater.inFlightPods.Load(payload.key)
				require.True(t, pending)
				updater.processPayload(context.Background(), payload)
				assert.Equal(t, 1, patchCalls)
				_, pending = updater.inFlightPods.Load(payload.key)
				assert.False(t, pending, "replacement UID rejection must drop the queued update")
				updater.processPayload(context.Background(), payload)
				assert.Equal(t, 1, patchCalls, "terminal patches must not be retried")
				stored, err := kubeClient.CoreV1().Pods(replacement.Namespace).Get(context.Background(), replacement.Name, metav1.GetOptions{})
				require.NoError(t, err)
				assert.Equal(t, replacement.UID, stored.UID)
				assert.Equal(t, replacement.Labels, stored.Labels)
				assert.Equal(t, replacement.Status, stored.Status)
			})
		}
	}
}
