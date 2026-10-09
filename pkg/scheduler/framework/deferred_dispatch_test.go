// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

type deferredDispatchCache struct {
	*deferredTestCache
	create func(context.Context, *schedulingv1alpha2.BindRequest) (*schedulingv1alpha2.BindRequest, error)
	delete func(context.Context, *v1.Pod) error
	kube   kubernetes.Interface
}

func (c *deferredDispatchCache) CreateBindRequest(ctx context.Context, request *schedulingv1alpha2.BindRequest) (*schedulingv1alpha2.BindRequest, error) {
	return c.create(ctx, request)
}

func (c *deferredDispatchCache) DeletePod(ctx context.Context, pod *v1.Pod) error {
	return c.delete(ctx, pod)
}

func (c *deferredDispatchCache) KubeClient() kubernetes.Interface { return c.kube }

func TestDeferredDispatchEvictionBatchRequiresSuccessfulDelete(t *testing.T) {
	for _, successes := range []int{0, 1, 2} {
		t.Run(string(rune('0'+successes))+" successful deletes", func(t *testing.T) {
			ssn, task, _, base := deferredTestSessionWithTasks(pod_status.Running, 2)
			c := &deferredDispatchCache{deferredTestCache: base}
			c.delete = func(ctx context.Context, pod *v1.Pod) error {
				if successes == 2 || successes == 1 && pod.UID == task.Pod.UID {
					return nil
				}
				return errors.New("Delete rejected")
			}
			ssn.Cache = c
			stmt := deferredTestStatement(ssn)
			for _, victim := range ssn.ClusterInfo.PodGroupInfos["job0"].GetAllPodsMap() {
				require.NoError(t, stmt.Evict(victim, "reclaim", eviction_info.EvictionMetadata{Action: "reclaim"}))
			}
			require.NoError(t, stmt.Commit())
			err := ssn.FlushActions(context.Background())
			if successes == 2 {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			assert.Equal(t, successes, base.evicted)
			if successes == 0 {
				assert.Empty(t, base.evictionEvents)
			} else {
				assert.Len(t, base.evictionEvents, 1)
			}
		})
	}
}

func TestDeferredDispatchAmbiguousCreateMatchesExistingIntent(t *testing.T) {
	ssn, task, _, base := deferredTestSession(pod_status.Pending)
	attempts := 0
	c := &deferredDispatchCache{deferredTestCache: base}
	c.create = func(ctx context.Context, request *schedulingv1alpha2.BindRequest) (*schedulingv1alpha2.BindRequest, error) {
		attempts++
		if attempts == 1 {
			base.existing = request.DeepCopy()
			request.Spec.SelectedNode = "worker mutation"
			return nil, apierrors.NewTimeoutError("accepted Create response lost", 0)
		}
		assert.Equal(t, "node0", request.Spec.SelectedNode, "each attempt must receive a fresh immutable request copy")
		return nil, apierrors.NewAlreadyExists(schema.GroupResource{Resource: "bindrequests"}, request.Name)
	}
	ssn.Cache = c
	stmt := deferredTestStatement(ssn)
	require.NoError(t, stmt.Allocate(task, "node0"))
	require.NoError(t, stmt.Commit())
	require.NoError(t, ssn.FlushActions(context.Background()))
	assert.Equal(t, 2, attempts)
	assert.Equal(t, 1, base.gets)
	assert.Equal(t, 1, base.published)
	assert.Equal(t, 1, base.finalized)
	assert.Equal(t, pod_status.Binding, task.Status)
}

func TestDeferredDispatchCreateRetryBudget(t *testing.T) {
	for _, forbidden := range []bool{false, true} {
		t.Run(map[bool]string{false: "transient five attempts", true: "forbidden one attempt"}[forbidden], func(t *testing.T) {
			ssn, task, _, base := deferredTestSession(pod_status.Pending)
			attempts := 0
			apiErr := error(apierrors.NewTimeoutError("API timeout", 0))
			if forbidden {
				apiErr = apierrors.NewForbidden(schema.GroupResource{Resource: "bindrequests"}, "request", errors.New("denied"))
			}
			c := &deferredDispatchCache{deferredTestCache: base}
			c.create = func(context.Context, *schedulingv1alpha2.BindRequest) (*schedulingv1alpha2.BindRequest, error) {
				attempts++
				return nil, apiErr
			}
			ssn.Cache = c
			stmt := deferredTestStatement(ssn)
			require.NoError(t, stmt.Allocate(task, "node0"))
			require.NoError(t, stmt.Commit())
			require.Error(t, ssn.FlushActions(context.Background()))
			if forbidden {
				assert.Equal(t, 1, attempts)
			} else {
				assert.Equal(t, 5, attempts)
			}
			assert.Zero(t, base.published)
			assert.Equal(t, pod_status.Allocated, task.Status)
		})
	}
}

func TestDeferredDispatchAmbiguousDeleteChecksCurrentIdentity(t *testing.T) {
	for _, state := range []string{"not found", "replacement", "original still present"} {
		t.Run(state, func(t *testing.T) {
			ssn, task, _, base := deferredTestSession(pod_status.Running)
			kube := fake.NewSimpleClientset()
			if state != "not found" {
				current := task.Pod.DeepCopy()
				if state == "replacement" {
					current.UID = "replacement"
				}
				_, err := kube.CoreV1().Pods(current.Namespace).Create(context.Background(), current, metav1.CreateOptions{})
				require.NoError(t, err)
			}
			attempts := 0
			c := &deferredDispatchCache{deferredTestCache: base, kube: kube}
			c.delete = func(ctx context.Context, pod *v1.Pod) error {
				attempts++
				assert.Equal(t, task.Pod.UID, pod.UID)
				if state == "replacement" {
					return apierrors.NewConflict(schema.GroupResource{Resource: "pods"}, pod.Name, errors.New("UID changed"))
				}
				return apierrors.NewTimeoutError("Delete outcome unknown", 0)
			}
			ssn.Cache = c
			stmt := deferredTestStatement(ssn)
			require.NoError(t, stmt.Evict(task, "reclaim", eviction_info.EvictionMetadata{}))
			require.NoError(t, stmt.Commit())
			err := ssn.FlushActions(context.Background())
			if state == "original still present" {
				require.Error(t, err)
				assert.Equal(t, 5, attempts)
			} else {
				require.NoError(t, err)
				assert.Equal(t, 1, attempts)
			}
			assert.Zero(t, base.evicted, "ambiguous or rejected Delete cannot emit confirmed-eviction effects")
			assert.Empty(t, base.evictionEvents)
			assert.Nil(t, ssn.ClusterInfo.PodGroupInfos[task.Job].LastEvictionTimestamp)
			assert.Zero(t, base.published)
			if state == "replacement" {
				current, err := kube.CoreV1().Pods(task.Namespace).Get(context.Background(), task.Name, metav1.GetOptions{})
				require.NoError(t, err)
				assert.Equal(t, "replacement", string(current.UID))
			}
		})
	}
}
