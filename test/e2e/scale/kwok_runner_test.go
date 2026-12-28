// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"testing/synctest"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	testcontext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd"
	v2 "github.com/kai-scheduler/api/scheduling/v2"
)

func TestReclaimJobWaitsForDelayedPodGroup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Reproduce the 1,000-node run: the first pods appeared 63s after submission.
		ready := time.Now().Add(63 * time.Second)
		var job *batchv1.Job
		c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
			Create: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.CreateOption) error {
				job = obj.(*batchv1.Job)
				job.UID = "uid"
				return nil
			},
			Get: func(_ context.Context, _ client.WithWatch, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
				if time.Now().Before(ready) || key.Name != rd.PodGroupNameForJob(job) {
					return apierrors.NewNotFound(schema.GroupResource{Resource: "podgroups"}, key.Name)
				}
				obj.SetName(key.Name)
				obj.SetCreationTimestamp(metav1.NewTime(ready))
				return nil
			},
			List: func(_ context.Context, _ client.WithWatch, list client.ObjectList, _ ...client.ListOption) error {
				list.(*v1.PodList).Items = make([]v1.Pod, *job.Spec.Parallelism)
				return nil
			},
		}).Build()
		result, err := createDistributedJobForKwok(t.Context(), &testcontext.TestContext{ControllerClient: c},
			&v2.Queue{ObjectMeta: metav1.ObjectMeta{Name: "reclaim"}}, v1.ResourceRequirements{}, 10, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !result.PodGroup.CreationTimestamp.Time.Equal(ready) || len(result.Pods) != 10 {
			t.Fatal("expected the delayed PodGroup and all ten pods")
		}
	})
}

func TestCleanupRetriesThrottledCollectionDelete(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ready := time.Now().Add(3 * time.Second)
		attempts := 0
		c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
			DeleteAllOf: func(_ context.Context, _ client.WithWatch, _ client.Object, _ ...client.DeleteAllOfOption) error {
				attempts++
				if time.Now().Before(ready) {
					return apierrors.NewTooManyRequests("etcdserver: throttle: too many requests", 3)
				}
				return nil
			},
		}).Build()
		if err := deleteAllOfWithRetries(t.Context(), c, &batchv1.Job{}); err != nil {
			t.Fatal(err)
		}
		if attempts != 2 {
			t.Fatalf("expected one retry after Retry-After, got %d attempts", attempts)
		}
	})
}

func TestCleanupRetriesInterruptedDeleteRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// The API server can close the HTTP/2 stream before returning a Kubernetes status.
		failures := []error{
			&url.Error{Op: "Delete", Err: errors.New("stream error: INTERNAL_ERROR; received from peer")},
			&url.Error{Op: "Delete", Err: errors.New("http2: server sent GOAWAY and closed the connection")},
		}
		c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
			DeleteAllOf: func(_ context.Context, _ client.WithWatch, _ client.Object, _ ...client.DeleteAllOfOption) error {
				if len(failures) == 0 {
					return nil
				}
				err := failures[0]
				failures = failures[1:]
				return err
			},
		}).Build()
		if err := deleteAllOfWithRetries(t.Context(), c, &v1.Pod{}); err != nil {
			t.Fatal(err)
		}
	})
}
