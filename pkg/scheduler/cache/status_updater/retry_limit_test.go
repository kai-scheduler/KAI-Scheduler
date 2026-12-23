// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package status_updater

import (
	"fmt"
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
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func TestStatusUpdateRetryLimit(t *testing.T) {
	for _, kind := range []string{"labels", "status", "podgroup"} {
		for _, limit := range []int{0, 2, 5} {
			t.Run(fmt.Sprintf("%s/%d_retries", kind, limit), func(t *testing.T) {
				client := fake.NewSimpleClientset()
				kaiClient := kaifake.NewSimpleClientset()
				var attempts atomic.Int32
				reject := func(faketesting.Action) (bool, runtime.Object, error) {
					attempts.Add(1)
					return true, nil, apierrors.NewTimeoutError("temporary API timeout", 0)
				}
				client.PrependReactor("patch", "pods", reject)
				kaiClient.PrependReactor("update", "podgroups", reject)
				updater := New(client, kaiClient, record.NewFakeRecorder(10), 1, false, nodePoolLabelKey, limit)
				stop := make(chan struct{})
				var workers sync.WaitGroup
				workers.Go(func() { updater.queueBufferWorker(stop) })
				workers.Go(func() { updater.updateWorker(stop) })
				defer func() { close(stop); workers.Wait() }()

				payload := &updatePayload{key: "retry-limit", objectType: podType}
				updates := &updater.inFlightPods
				newUpdate := func() *inflightUpdate {
					return &inflightUpdate{
						object:    &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "default"}},
						patchData: []byte(`{"metadata":{"labels":{"pool":"gpu"}}}`),
					}
				}
				if kind == "status" {
					newUpdate = func() *inflightUpdate {
						return &inflightUpdate{
							object:    &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "default"}},
							patchData: []byte(`{"status":{"conditions":[]}}`), subResources: []string{"status"},
						}
					}
				} else if kind == "podgroup" {
					payload.objectType = podGroupType
					updates = &updater.inFlightPodGroups
					newUpdate = func() *inflightUpdate {
						return &inflightUpdate{
							object:       &enginev2alpha2.PodGroup{ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "default"}},
							updateStatus: true,
						}
					}
				}
				// A later update for the same object must receive a fresh retry budget.
				for cycle := 1; cycle <= 2; cycle++ {
					updater.pushToUpdateQueue(payload, newUpdate())
					require.Eventually(t, func() bool {
						_, found := updates.Load(payload.key)
						return !found && attempts.Load() == int32(cycle*(limit+1))
					}, time.Second, time.Millisecond)
				}
			})
		}
	}
}

func TestRetryPreservesNewerOrCancelledUpdate(t *testing.T) {
	for _, kind := range []string{podType, podGroupType} {
		for _, limit := range []int{0, 2} {
			for _, cancelled := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/limit_%d/cancelled_%t", kind, limit, cancelled), func(t *testing.T) {
					updater := New(nil, nil, nil, 1, false, nodePoolLabelKey, limit)
					payload := &updatePayload{key: "same-object", objectType: kind}
					old, newer := &inflightUpdate{}, &inflightUpdate{}
					updater.updateInFlightObject(payload.key, kind, old)
					updates := &updater.inFlightPods
					if kind == podGroupType {
						updates = &updater.inFlightPodGroups
					}
					if cancelled {
						updates.Delete(payload.key)
					} else {
						updater.updateInFlightObject(payload.key, kind, newer)
					}
					// A stale retry must neither enqueue itself nor overwrite a newer update.
					updater.updateQueueIn = make(chan *updatePayload, 1)
					updater.retryUpdate(payload, old)
					require.Empty(t, updater.updateQueueIn)
					current, found := updates.Load(payload.key)
					require.Equal(t, !cancelled, found)
					if !cancelled {
						require.Same(t, newer, current)
					}
				})
			}
		}
	}
}
