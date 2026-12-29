// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package cache

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	kubeaischedulerfake "github.com/kai-scheduler/api/client/clientset/versioned/fake"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

const testNodePoolKey = "kai.scheduler/node-pool"

func newPipelineRequestCache(t *testing.T, client *kubeaischedulerfake.Clientset, nodePool string) *SchedulerCache {
	t.Helper()
	kubeClient := fake.NewSimpleClientset()
	sc, err := newSchedulerCache(&SchedulerCacheParams{
		KubeClient:            kubeClient,
		KAISchedulerClient:    client,
		NodePoolParams:        &conf.SchedulingNodePoolParams{NodePoolLabelKey: testNodePoolKey, NodePoolLabelValue: nodePool},
		FullHierarchyFairness: true,
		DiscoveryClient:       kubeClient.Discovery(),
		PersistentPipelines:   true,
	})
	require.NoError(t, err)
	stopCh := make(chan struct{})
	t.Cleanup(func() { close(stopCh) })
	sc.Run(stopCh)
	sc.WaitForCacheSync(stopCh)
	return sc
}

func pendingTask(uid string) *pod_info.PodInfo {
	return pod_info.NewTaskInfo(&v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "ns", UID: types.UID(uid)},
	}, resource_info.NewResourceVectorMap())
}

func requestTo(node, uid string) schedulingv1alpha2.PipelineRequestSpec {
	return schedulingv1alpha2.PipelineRequestSpec{PodName: "pod", PodUID: types.UID(uid), SelectedNode: node}
}

func TestPipelineRequestIsVisibleToTheNextSnapshotOfItsShardOnly(t *testing.T) {
	client := kubeaischedulerfake.NewSimpleClientset()
	shardA, shardB := newPipelineRequestCache(t, client, "a"), newPipelineRequestCache(t, client, "b")

	saved, err := shardA.SavePipelineRequest(pendingTask("uid-1"), requestTo("node-1", "uid-1"))
	require.NoError(t, err)
	require.Equal(t, types.UID("uid-1"), saved.OwnerReferences[0].UID)

	snapshot, err := shardA.Snapshot()
	require.NoError(t, err)
	require.Equal(t, "node-1", snapshot.PipelineRequests[common_info.PodID("uid-1")].Spec.SelectedNode)

	snapshot, err = shardB.Snapshot()
	require.NoError(t, err)
	require.Empty(t, snapshot.PipelineRequests)

	require.NoError(t, shardA.DeletePipelineRequest(saved))
	snapshot, err = shardA.Snapshot()
	require.NoError(t, err)
	require.Empty(t, snapshot.PipelineRequests)
	require.NoError(t, shardA.DeletePipelineRequest(saved), "deleting twice is fine")
}

func TestPipelineRequestIsReplacedWhenThePodMovesOrIsRecreated(t *testing.T) {
	client := kubeaischedulerfake.NewSimpleClientset()
	sc := newPipelineRequestCache(t, client, "")

	for _, step := range []struct{ node, uid string }{{"node-1", "uid-1"}, {"node-2", "uid-1"}, {"node-3", "uid-2"}} {
		_, err := sc.SavePipelineRequest(pendingTask(step.uid), requestTo(step.node, step.uid))
		require.NoError(t, err)
		request, err := client.SchedulingV1alpha2().PipelineRequests("ns").Get(context.Background(), "pod", metav1.GetOptions{})
		require.NoError(t, err)
		require.Equal(t, step.node, request.Spec.SelectedNode)
		require.Equal(t, types.UID(step.uid), request.OwnerReferences[0].UID)
	}
}
