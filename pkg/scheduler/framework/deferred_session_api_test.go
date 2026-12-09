// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	kaiclient "github.com/kai-scheduler/api/client/clientset/versioned"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

type relocationAPICache struct {
	deferredTestCache
	kube  kubernetes.Interface
	kai   kaiclient.Interface
	calls []string
}

func (c *relocationAPICache) PrepareBindRequest(task *pod_info.PodInfo, hostname string, _ map[string]string, _ cache.NUMAPrediction) *schedulingv1alpha2.BindRequest {
	return &schedulingv1alpha2.BindRequest{
		ObjectMeta: metav1.ObjectMeta{Name: task.Name, Namespace: task.Namespace, OwnerReferences: []metav1.OwnerReference{
			{APIVersion: "v1", Kind: "Pod", Name: task.Name, UID: task.Pod.UID},
		}},
		Spec: schedulingv1alpha2.BindRequestSpec{PodName: task.Name, SelectedNode: hostname,
			ReceivedResourceType: string(pod_info.ReceivedTypeRegular), ReceivedGPU: &schedulingv1alpha2.ReceivedGPU{Count: 0, Portion: "0"}},
	}
}

func (c *relocationAPICache) CreateBindRequest(ctx context.Context, request *schedulingv1alpha2.BindRequest) (*schedulingv1alpha2.BindRequest, error) {
	c.mu.Lock()
	c.calls = append(c.calls, "BindRequest Create")
	c.mu.Unlock()
	return c.kai.SchedulingV1alpha2().BindRequests(request.Namespace).Create(ctx, request, metav1.CreateOptions{})
}

func (c *relocationAPICache) GetBindRequest(ctx context.Context, namespace, name string) (*schedulingv1alpha2.BindRequest, error) {
	return c.kai.SchedulingV1alpha2().BindRequests(namespace).Get(ctx, name, metav1.GetOptions{})
}

func (c *relocationAPICache) DeletePod(ctx context.Context, pod *v1.Pod) error {
	c.mu.Lock()
	c.calls = append(c.calls, "Pod Delete")
	c.mu.Unlock()
	return c.kube.CoreV1().Pods(pod.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &pod.UID}})
}

func (c *relocationAPICache) KubeClient() kubernetes.Interface { return c.kube }

func TestDeferredSessionAPICommit(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("requires envtest assets")
	}
	environment := &envtest.Environment{CRDDirectoryPaths: []string{filepath.Join("..", "..", "..", "deployments", "kai-scheduler", "crds")}, ErrorIfCRDPathMissing: true}
	config, err := environment.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, environment.Stop()) })
	kube := kubernetes.NewForConfigOrDie(config)
	kai := kaiclient.NewForConfigOrDie(config)
	ctx := context.Background()
	_, err = kube.CoreV1().Namespaces().Create(ctx, &v1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "deferred-session"}}, metav1.CreateOptions{})
	require.NoError(t, err)
	pod, err := kube.CoreV1().Pods("deferred-session").Create(ctx, &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "relocated"},
		Spec:       v1.PodSpec{Containers: []v1.Container{{Name: "worker", Image: "test"}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	for session := range 3 {
		t.Logf("relocating Pod UID %s in session %d", pod.UID, session+1)
		pod = testSessionRelocation(t, ctx, kube, kai, pod)
	}
}

func testSessionRelocation(t *testing.T, ctx context.Context, kube kubernetes.Interface, kai kaiclient.Interface, pod *v1.Pod) *v1.Pod {
	t.Helper()
	vectorMap := resource_info.NewResourceVectorMap()
	task := pod_info.NewTaskInfo(pod, vectorMap)
	task.Job = "job"
	job := podgroup_info.NewPodGroupInfoWithVectorMap("job", vectorMap, task)
	nodes := nodes_fake.BuildNodesInfoMap(map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 1}, "node1": {GPUs: 1}}, nil, nil, vectorMap)
	c := &relocationAPICache{kube: kube, kai: kai}
	ssn := &Session{Cache: c, ClusterInfo: &api.ClusterInfo{Nodes: nodes, PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{"job": job}}}
	stmt := ssn.Statement()
	require.NoError(t, stmt.Allocate(task, "node0"))
	require.NoError(t, stmt.Commit())

	task = job.GetAllPodsMap()[task.UID]
	victim := ssn.Statement()
	require.NoError(t, victim.Evict(task, "consolidation", eviction_info.EvictionMetadata{Action: "consolidation"}))
	require.NoError(t, victim.Pipeline(task, "node1", false))
	require.NoError(t, victim.Commit())
	require.NoError(t, ssn.FlushActions(ctx))

	requests, err := kai.SchedulingV1alpha2().BindRequests(pod.Namespace).List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	current, getErr := kube.CoreV1().Pods(pod.Namespace).Get(ctx, pod.Name, metav1.GetOptions{})
	assert.Empty(t, requests.Items, "allocation replaced in the same session must not create a BindRequest")
	assert.Empty(t, c.calls, "relocation must not create a BindRequest or delete the Pod")
	require.NoError(t, getErr, "relocation must preserve the original Pod")
	require.Equal(t, pod.UID, current.UID)
	require.Nil(t, current.DeletionTimestamp)
	require.Equal(t, pod_status.Pipelined, task.Status)
	require.Equal(t, "node1", task.NodeName)
	require.Equal(t, 1, c.pipelined)
	return current
}
