// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package shadow

import (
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
	testQueue     = "team-a"
	testNamespace = "team-a"
)

var initOnce sync.Once

func initScheduler(t *testing.T) {
	initOnce.Do(func() {
		require.NoError(t, log.InitLoggers(0, false))
		metrics.InitMetrics("shadow_test")
		actions.InitDefaultActions()
		plugins.InitDefaultPlugins()
	})
}

func newTestShadow(t *testing.T, now time.Time, kubeObjects []runtime.Object, kaiObjects []runtime.Object) (*Shadow, *fake.Clientset, *kaifake.Clientset) {
	initScheduler(t)

	serverOptions := options.NewServerOption()
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	serverOptions.AddFlags(flags)
	require.NoError(t, flags.Parse(nil))

	config, err := conf_util.GetDefaultSchedulerConf()
	require.NoError(t, err)

	kubeClient := fake.NewSimpleClientset(kubeObjects...)
	kaiClient := kaifake.NewSimpleClientset(kaiObjects...)
	shadow, err := New(Params{
		KubeClient:      kubeClient,
		KAIClient:       kaiClient,
		DiscoveryClient: kubeClient.Discovery(),
		Config:          config,
		SchedulerParams: app.BuildSchedulerParams(serverOptions),
		Now:             func() time.Time { return now },
	})
	require.NoError(t, err)

	stopCh := make(chan struct{})
	t.Cleanup(func() { close(stopCh) })
	shadow.Run(stopCh)
	return shadow, kubeClient, kaiClient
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

func projected(name, priorityClassName string, pods int32, gpus int64, created time.Time) ProjectedJob {
	return ProjectedJob{
		Namespace:         testNamespace,
		Name:              name,
		UID:               types.UID("wl-uid-" + name),
		Queue:             testQueue,
		PriorityClassName: priorityClassName,
		MinMember:         pods,
		CreationTimestamp: metav1.NewTime(created),
		PodSets: []PodSet{{
			Name:  "main",
			Count: pods,
			Template: v1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{commonconstants.DefaultQueueLabel: testQueue}},
				Spec:       gpuPodSpec(gpus),
			},
		}},
	}
}

// halfFullCluster has two 8-GPU nodes; node-1 runs a low-priority 8-GPU job and node-2 is free.
func halfFullCluster(t *testing.T, now time.Time) (*Shadow, *fake.Clientset, *kaifake.Clientset) {
	lowPod, lowPodGroup := runningJob("low-job", "node-1", "low", 8, now.Add(-10*time.Minute))
	return newTestShadow(t, now,
		[]runtime.Object{
			gpuNode("node-1", 8), gpuNode("node-2", 8), lowPod,
			priorityClass("low", 40), priorityClass("high", 1000),
		},
		[]runtime.Object{teamQueue(), lowPodGroup},
	)
}

func TestEvaluate(t *testing.T) {
	now := time.Now()

	tests := []struct {
		name          string
		candidate     ProjectedJob
		committed     []ProjectedJob
		expectedKind  VerdictKind
		expectedNodes map[string]int
		expectVictim  string
		expectReason  string
	}{
		{
			name:          "fits into free capacity",
			candidate:     projected("train", "high", 1, 8, now),
			expectedKind:  FitsFree,
			expectedNodes: map[string]int{"node-2": 1},
		},
		{
			name:          "committed job takes the free node, so the candidate preempts the low-priority job",
			candidate:     projected("train", "high", 1, 8, now),
			committed:     []ProjectedJob{projected("earlier", "high", 1, 8, now.Add(-time.Minute))},
			expectedKind:  FitsWithEviction,
			expectedNodes: map[string]int{"node-1": 1},
			expectVictim:  "low-job",
		},
		{
			name: "candidate within its preemption delay does not evict",
			candidate: func() ProjectedJob {
				job := projected("train", "high", 1, 8, now)
				job.PreemptionDelay = &metav1.Duration{Duration: time.Hour}
				return job
			}(),
			committed:    []ProjectedJob{projected("earlier", "high", 1, 8, now.Add(-time.Minute))},
			expectedKind: NoFit,
			expectReason: "preemption",
		},
		{
			name: "GPUs set only as limits are requested",
			candidate: func() ProjectedJob {
				job := projected("train", "high", 1, 8, now)
				job.PodSets[0].Template.Spec.Containers[0].Resources.Requests = nil
				return job
			}(),
			committed:     []ProjectedJob{projected("earlier", "high", 1, 8, now.Add(-time.Minute))},
			expectedKind:  FitsWithEviction,
			expectedNodes: map[string]int{"node-1": 1},
			expectVictim:  "low-job",
		},
		{
			name:         "gang larger than the cluster does not fit",
			candidate:    projected("huge", "high", 3, 8, now),
			expectedKind: NoFit,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			shadow, kubeClient, kaiClient := halfFullCluster(t, now)

			verdict, err := shadow.Evaluate(test.candidate, test.committed)
			require.NoError(t, err)

			assert.Equal(t, test.expectedKind, verdict.Kind, verdict.Summary())
			if test.expectedNodes != nil {
				assert.Equal(t, test.expectedNodes, verdict.Placement)
			}
			if test.expectVictim != "" {
				require.Len(t, verdict.Victims, 1)
				assert.Equal(t, test.expectVictim, verdict.Victims[0].PodGroup)
				assert.Equal(t, int64(8), verdict.Victims[0].GPUs)
			}
			if test.expectReason != "" {
				assert.Contains(t, verdict.Reason, test.expectReason)
			}
			assertNoWrites(t, kubeClient.Actions())
			assertNoWrites(t, kaiClient.Actions())
		})
	}
}

func TestEvaluateLeavesNoProjectedObjectsBehind(t *testing.T) {
	now := time.Now()
	shadow, _, _ := halfFullCluster(t, now)

	_, err := shadow.Evaluate(projected("train", "high", 1, 8, now), nil)
	require.NoError(t, err)

	podGroups, err := shadow.overlay.ListPodGroups()
	require.NoError(t, err)
	assert.Len(t, podGroups, 1)
	pods, err := shadow.overlay.ListPods()
	require.NoError(t, err)
	assert.Len(t, pods, 1)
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
