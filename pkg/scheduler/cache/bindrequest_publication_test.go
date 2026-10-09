// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package cache

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kaifake "github.com/kai-scheduler/api/client/clientset/versioned/fake"
	kaiinformers "github.com/kai-scheduler/api/client/informers/externalversions"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func TestPublishBindRequestConcurrentStoreInsertion(t *testing.T) {
	kai := kaifake.NewSimpleClientset()
	factory := kaiinformers.NewSharedInformerFactory(kai, 0)
	store := factory.Scheduling().V1alpha2().BindRequests().Informer().GetStore()
	c := &SchedulerCache{kubeAiSchedulerInformerFactory: factory}
	const count = 32
	var workers sync.WaitGroup
	errors := make(chan error, count)
	for index := range count {
		workers.Add(1)
		go func() {
			defer workers.Done()
			request := &schedulingv1alpha2.BindRequest{
				ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("request-%d", index), Namespace: "default"},
				Spec:       schedulingv1alpha2.BindRequestSpec{SelectedNode: "node0"},
			}
			errors <- c.PublishBindRequest(request)
			request.Spec.SelectedNode = "mutated"
		}()
	}
	workers.Wait()
	close(errors)
	for err := range errors {
		require.NoError(t, err)
	}
	require.Len(t, store.List(), count)
	for _, object := range store.List() {
		require.Equal(t, "node0", object.(*schedulingv1alpha2.BindRequest).Spec.SelectedNode)
	}
	require.Empty(t, kai.Actions(), "publication must not perform API reads or writes")
}
