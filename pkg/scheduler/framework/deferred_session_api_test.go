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
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	kaiclient "github.com/kai-scheduler/api/client/clientset/versioned"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

type relocationAPICache struct {
	cache.Cache
	kube  kubernetes.Interface
	kai   kaiclient.Interface
	calls []string
}

func (c *relocationAPICache) Bind(task *pod_info.PodInfo, hostname string, _ map[string]string, _ cache.NUMAPrediction) error {
	_, err := c.kai.SchedulingV1alpha2().BindRequests(task.Namespace).Create(context.Background(), &schedulingv1alpha2.BindRequest{
		ObjectMeta: metav1.ObjectMeta{Name: task.Name, Namespace: task.Namespace, OwnerReferences: []metav1.OwnerReference{
			{APIVersion: "v1", Kind: "Pod", Name: task.Name, UID: task.Pod.UID},
		}},
		Spec: schedulingv1alpha2.BindRequestSpec{PodName: task.Name, SelectedNode: hostname,
			ReceivedResourceType: string(pod_info.ReceivedTypeRegular), ReceivedGPU: &schedulingv1alpha2.ReceivedGPU{Count: 0, Portion: "0"}},
	}, metav1.CreateOptions{})
	if err == nil {
		c.calls = append(c.calls, "BindRequest Create")
	}
	return err
}

func (c *relocationAPICache) Evict(pod *v1.Pod, _ *podgroup_info.PodGroupInfo, _ eviction_info.EvictionMetadata, _ string) error {
	err := c.kube.CoreV1().Pods(pod.Namespace).Delete(context.Background(), pod.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &pod.UID}})
	if err == nil {
		c.calls = append(c.calls, "Pod Delete")
	}
	return err
}
func (c *relocationAPICache) TaskPipelined(*pod_info.PodInfo, string)                         {}
func (c *relocationAPICache) RecordPodGroupEvictionEvent(*podgroup_info.PodGroupInfo, string) {}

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

	requests, err := kai.SchedulingV1alpha2().BindRequests(pod.Namespace).List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	task = job.GetAllPodsMap()[task.UID]
	victim := ssn.Statement()
	require.NoError(t, victim.Evict(task, "consolidation", eviction_info.EvictionMetadata{Action: "consolidation"}))
	require.NoError(t, victim.Pipeline(task, "node1", false))
	require.NoError(t, victim.Commit())

	if len(requests.Items) == 1 && len(requests.Items[0].OwnerReferences) == 1 {
		t.Logf("BindRequest %s created for Pod UID %s before relocation", requests.Items[0].Name, requests.Items[0].OwnerReferences[0].UID)
	}
	_, getErr := kube.CoreV1().Pods(pod.Namespace).Get(ctx, pod.Name, metav1.GetOptions{})
	t.Logf("API call sequence for Pod UID %s: %v; Pod GET after relocation: %v", pod.UID, c.calls, getErr)
	assert.Empty(t, requests.Items, "allocation replaced in the same session must not create a BindRequest")
	assert.NoError(t, getErr, "relocation must preserve the original Pod")
}
