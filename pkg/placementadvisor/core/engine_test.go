// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package core_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	schedulingv1 "k8s.io/api/scheduling/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/kai-scheduler/KAI-scheduler/cmd/scheduler/app"
	"github.com/kai-scheduler/KAI-scheduler/cmd/scheduler/app/options"
	"github.com/kai-scheduler/KAI-scheduler/pkg/placementadvisor/core"
	"github.com/kai-scheduler/KAI-scheduler/pkg/placementadvisor/render"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf_util"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins"
	kaifake "github.com/kai-scheduler/api/client/clientset/versioned/fake"
	commonconstants "github.com/kai-scheduler/api/constants"
	enginev2 "github.com/kai-scheduler/api/scheduling/v2"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

const (
	testQueue       = "team-a"
	testNamespace   = "team-a"
	gpuResourceName = v1.ResourceName("nvidia.com/gpu")
)

var initOnce sync.Once

func initScheduler(t *testing.T) {
	initOnce.Do(func() {
		require.NoError(t, log.InitLoggers(0, false))
		metrics.InitMetrics("advisor_test")
		actions.InitDefaultActions()
		plugins.InitDefaultPlugins()
	})
}

func newTestEngine(t *testing.T, now time.Time, kubeObjects []runtime.Object, kaiObjects []runtime.Object) (*core.Engine, *fake.Clientset, *kaifake.Clientset) {
	initScheduler(t)

	serverOptions := options.NewServerOption()
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	serverOptions.AddFlags(flags)
	require.NoError(t, flags.Parse(nil))

	config, err := conf_util.GetDefaultSchedulerConf()
	require.NoError(t, err)

	kubeClient := fake.NewSimpleClientset(kubeObjects...)
	kaiClient := kaifake.NewSimpleClientset(kaiObjects...)
	engine, err := core.New(core.Params{
		KubeClient:      kubeClient,
		KAIClient:       kaiClient,
		DiscoveryClient: kubeClient.Discovery(),
		Config:          config,
		SchedulerParams: app.BuildSchedulerParams(serverOptions),
		Now:             func() time.Time { return now },
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = engine.Start(ctx) }()
	require.Eventually(t, engine.Synced, 10*time.Second, 10*time.Millisecond)
	return engine, kubeClient, kaiClient
}

func gpuNode(name string, gpus int64) *v1.Node {
	allocatable := v1.ResourceList{
		v1.ResourceCPU:    resource.MustParse("64"),
		v1.ResourceMemory: resource.MustParse("256Gi"),
		v1.ResourcePods:   resource.MustParse("110"),
		gpuResourceName:   *resource.NewQuantity(gpus, resource.DecimalSI),
	}
	return &v1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: v1.NodeStatus{
			Allocatable: allocatable,
			Capacity:    allocatable,
			Conditions:  []v1.NodeCondition{{Type: v1.NodeReady, Status: v1.ConditionTrue}},
		},
	}
}

func priorityClass(name string, value int32) *schedulingv1.PriorityClass {
	return &schedulingv1.PriorityClass{ObjectMeta: metav1.ObjectMeta{Name: name}, Value: value}
}

func gpuPodSpec(gpus int64) v1.PodSpec {
	quantity := *resource.NewQuantity(gpus, resource.DecimalSI)
	return v1.PodSpec{
		Containers: []v1.Container{{
			Name:  "main",
			Image: "busybox",
			Resources: v1.ResourceRequirements{
				Requests: v1.ResourceList{gpuResourceName: quantity},
				Limits:   v1.ResourceList{gpuResourceName: quantity},
			},
		}},
	}
}

// runningJob returns a one-pod running job and its PodGroup.
func runningJob(name, node, priorityClassName string, gpus int64, started time.Time) (*v1.Pod, *v2alpha2.PodGroup) {
	minMember := int32(1)
	podGroup := &v2alpha2.PodGroup{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: testNamespace, UID: types.UID("pg-uid-" + name),
			CreationTimestamp: metav1.NewTime(started),
		},
		Spec: v2alpha2.PodGroupSpec{MinMember: &minMember, Queue: testQueue, PriorityClassName: priorityClassName},
	}
	spec := gpuPodSpec(gpus)
	spec.NodeName = node
	spec.SchedulerName = commonconstants.DefaultSchedulerName
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: name + "-0", Namespace: testNamespace, UID: types.UID("pod-uid-" + name),
			CreationTimestamp: metav1.NewTime(started),
			Annotations:       map[string]string{commonconstants.PodGroupAnnotationForPod: name},
			Labels:            map[string]string{commonconstants.DefaultQueueLabel: testQueue},
		},
		Spec: spec,
		Status: v1.PodStatus{
			Phase:      v1.PodRunning,
			Conditions: []v1.PodCondition{{Type: v1.PodScheduled, Status: v1.ConditionTrue}},
		},
	}
	return pod, podGroup
}

func teamQueue() *enginev2.Queue {
	return &enginev2.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: testQueue},
		Spec: enginev2.QueueSpec{
			Resources: &enginev2.QueueResources{
				GPU:    enginev2.QueueResource{Quota: 16, OverQuotaWeight: 1, Limit: -1},
				CPU:    enginev2.QueueResource{Quota: -1, OverQuotaWeight: 1, Limit: -1},
				Memory: enginev2.QueueResource{Quota: -1, OverQuotaWeight: 1, Limit: -1},
			},
		},
	}
}

func job(name, priorityClassName string, pods int32, gpus int64, created time.Time) render.Job {
	return render.Job{
		Namespace:         testNamespace,
		Name:              name,
		UID:               types.UID("wl-uid-" + name),
		Queue:             testQueue,
		PriorityClassName: priorityClassName,
		MinMember:         pods,
		CreationTimestamp: metav1.NewTime(created),
		PodSets: []render.PodSet{{
			Name:  "main",
			Count: pods,
			Template: v1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{commonconstants.DefaultQueueLabel: testQueue}},
				Spec:       gpuPodSpec(gpus),
			},
		}},
	}
}

func request(j render.Job) core.Request {
	return j.Request(j.Name, commonconstants.DefaultSchedulerName)
}

// testCluster has two 8-GPU nodes; node-1 runs a low-priority 8-GPU job, and node-2 runs a
// high-priority 8-GPU job unless it is free.
func testCluster(t *testing.T, now time.Time, node2Free bool) (*core.Engine, *fake.Clientset, *kaifake.Clientset) {
	lowPod, lowPodGroup := runningJob("low-job", "node-1", "low", 8, now.Add(-10*time.Minute))
	kubeObjects := []runtime.Object{
		gpuNode("node-1", 8), gpuNode("node-2", 8), lowPod,
		priorityClass("low", 40), priorityClass("high", 1000),
	}
	kaiObjects := []runtime.Object{teamQueue(), lowPodGroup}
	if !node2Free {
		highPod, highPodGroup := runningJob("high-job", "node-2", "high", 8, now.Add(-10*time.Minute))
		kubeObjects = append(kubeObjects, highPod)
		kaiObjects = append(kaiObjects, highPodGroup)
	}
	return newTestEngine(t, now, kubeObjects, kaiObjects)
}

func TestEvaluate(t *testing.T) {
	now := time.Now()

	tests := []struct {
		name         string
		node2Free    bool
		job          render.Job
		expectedKind core.VerdictKind
		expectReason string
	}{
		{
			name:         "fits into free capacity",
			node2Free:    true,
			job:          job("train", "high", 1, 8, now),
			expectedKind: core.FitsFree,
		},
		{
			name:         "preempts the low-priority job when no node is free",
			job:          job("train", "high", 1, 8, now),
			expectedKind: core.FitsWithEviction,
		},
		{
			name: "does not evict within its preemption delay",
			job: func() render.Job {
				j := job("train", "high", 1, 8, now)
				j.PreemptionDelay = &metav1.Duration{Duration: time.Hour}
				return j
			}(),
			expectedKind: core.NoFit,
			expectReason: "preemption",
		},
		{
			name: "GPUs set only as limits are requested",
			job: func() render.Job {
				j := job("train", "high", 1, 8, now)
				j.PodSets[0].Template.Spec.Containers[0].Resources.Requests = nil
				return j
			}(),
			expectedKind: core.FitsWithEviction,
		},
		{
			name:         "gang larger than the cluster does not fit",
			node2Free:    true,
			job:          job("huge", "high", 3, 8, now),
			expectedKind: core.NoFit,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			engine, kubeClient, kaiClient := testCluster(t, now, test.node2Free)

			verdicts, err := engine.Evaluate(context.Background(), []core.Request{request(test.job)})
			require.NoError(t, err)
			verdict := verdicts[test.job.Name]

			assert.Equal(t, test.expectedKind, verdict.Kind, verdict.String())
			assert.Equal(t, now, verdict.SnapshotTime)
			if test.expectReason != "" {
				assert.Contains(t, verdict.Reason, test.expectReason)
			}
			assertNoWrites(t, kubeClient.Actions())
			assertNoWrites(t, kaiClient.Actions())
		})
	}
}

func TestEvaluateLeavesNoRequestBehind(t *testing.T) {
	now := time.Now()
	engine, _, _ := testCluster(t, now, true)

	_, err := engine.Evaluate(context.Background(), []core.Request{request(job("train", "high", 1, 8, now))})
	require.NoError(t, err)

	podGroups, pods := core.OverlayCounts(engine)
	assert.Zero(t, podGroups)
	assert.Zero(t, pods)
}

func TestEvaluateRejectsRequestWithoutPodGroup(t *testing.T) {
	now := time.Now()
	engine, _, _ := testCluster(t, now, true)

	_, err := engine.Evaluate(context.Background(), []core.Request{{ID: "empty"}})
	assert.Error(t, err)
}

func withPreemptionDelay(j render.Job) render.Job {
	j.PreemptionDelay = &metav1.Duration{Duration: time.Hour}
	return j
}

func TestEvaluateBatchPlacesRequestsTogether(t *testing.T) {
	now := time.Now()
	engine, _, _ := testCluster(t, now, true)

	older := withPreemptionDelay(job("older", "high", 1, 8, now.Add(-time.Minute)))
	newer := withPreemptionDelay(job("newer", "high", 1, 8, now))
	verdicts, err := engine.Evaluate(context.Background(), []core.Request{request(newer), request(older)})
	require.NoError(t, err)

	assert.Equal(t, core.FitsFree, verdicts["older"].Kind, verdicts["older"].String())
	assert.Equal(t, core.NoFit, verdicts["newer"].Kind, verdicts["newer"].String())
}

func assertNoWrites(t *testing.T, actions []k8stesting.Action) {
	t.Helper()
	for _, action := range actions {
		switch action.GetVerb() {
		case "create", "update", "patch", "delete":
			t.Errorf("unexpected %s %s", action.GetVerb(), action.GetResource().Resource)
		}
	}
}
