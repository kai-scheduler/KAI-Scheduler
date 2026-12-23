// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package status_updater

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	faketesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/record"

	kaifake "github.com/kai-scheduler/api/client/clientset/versioned/fake"
)

func TestPodPatchRetryReproduction(t *testing.T) {
	for _, subresource := range []string{"labels", "status"} {
		for _, failFirst := range []bool{false, true} {
			name := subresource + "/no_error_control"
			if failFirst {
				name = subresource + "/first_patch_times_out"
			}
			t.Run(name, func(t *testing.T) {
				pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{
					Name: "retry-pod", Namespace: "default", UID: "retry-pod-uid",
				}}
				client := fake.NewSimpleClientset(pod.DeepCopy())
				var attempts atomic.Int32
				client.PrependReactor("patch", "pods", func(action faketesting.Action) (bool, runtime.Object, error) {
					if attempts.Add(1) == 1 && failFirst {
						return true, nil, apierrors.NewTimeoutError("temporary API server timeout", 0)
					}
					// Successful attempts use the fake API's tracker so the test checks the written state.
					return false, nil, nil
				})
				updater := New(client, kaifake.NewSimpleClientset(), record.NewFakeRecorder(10), 1, false, nodePoolLabelKey, 5)
				stopCh := make(chan struct{})
				var workers sync.WaitGroup
				workers.Go(func() { updater.queueBufferWorker(stopCh) })
				workers.Go(func() { updater.updateWorker(stopCh) })
				defer func() {
					close(stopCh)
					workers.Wait()
				}()

				key := updater.keyForPodLabelsPayload(pod.Name, pod.Namespace, pod.UID)
				if subresource == "labels" {
					updater.PatchPodLabels(pod, map[string]any{nodePoolLabelKey: "gpu-pool"})
				} else {
					key = updater.keyForPodStatusPayload(pod.Name, pod.Namespace, pod.UID)
					require.NoError(t, updater.updatePodCondition(pod, &v1.PodCondition{
						Type: v1.PodScheduled, Status: v1.ConditionFalse,
						Reason: v1.PodReasonUnschedulable, Message: "insufficient GPUs",
					}))
				}

				applied := func() bool {
					stored, err := client.CoreV1().Pods(pod.Namespace).Get(context.Background(), pod.Name, metav1.GetOptions{})
					if err != nil {
						return false
					}
					if _, inFlight := updater.inFlightPods.Load(key); inFlight {
						return false
					}
					if subresource == "labels" {
						return stored.Labels[nodePoolLabelKey] == "gpu-pool"
					}
					return len(stored.Status.Conditions) == 1 &&
						stored.Status.Conditions[0].Type == v1.PodScheduled &&
						stored.Status.Conditions[0].Status == v1.ConditionFalse &&
						stored.Status.Conditions[0].Reason == v1.PodReasonUnschedulable &&
						stored.Status.Conditions[0].Message == "insufficient GPUs"
				}
				if !assertPodPatchEventually(applied) {
					_, inFlight := updater.inFlightPods.Load(key)
					t.Fatalf("pod %s patch was not applied: attempts=%d, inFlight=%t", subresource, attempts.Load(), inFlight)
				}
				wantAttempts := int32(1)
				if failFirst {
					wantAttempts = 2
				}
				require.Equal(t, wantAttempts, attempts.Load())
				t.Logf("pod %s patch applied: attempts=%d, inFlight=false", subresource, attempts.Load())
			})
		}
	}
}

func assertPodPatchEventually(applied func() bool) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if applied() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return applied()
}
