// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/zip"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	schedulingv1 "k8s.io/api/scheduling/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf_util"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/snapshot"
	"github.com/kai-scheduler/api/constants"
	enginev2 "github.com/kai-scheduler/api/scheduling/v2"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

const (
	highPriorityClass = "high"

	// The rules of a snapshot start ruleAge before its capture. Then a long rule still applies, and a short one is over.
	ruleAge   = 3 * time.Minute
	longRule  = 4 * time.Minute
	shortRule = time.Minute
)

// timeRule is a scheduling rule that applies for a limited time.
type timeRule struct {
	name string
	// set makes the rule start at the given time and apply for the given duration.
	set func(cluster *testCluster, start metav1.Time, duration time.Duration)
	// pod shows the decision. These are its statuses at the end of a session, while the rule applies and when it is over.
	pod, applies, over string
}

var (
	stuckInReleasing = timeRule{
		name: "stuck in releasing threshold",
		set: func(cluster *testCluster, start metav1.Time, duration time.Duration) {
			cluster.runningPod.DeletionTimestamp = &start
			cluster.params.StuckInReleasingThreshold = duration
		},
		pod: "pending", applies: "Pipelined", over: "Pending",
	}
	minRuntime = timeRule{
		name: "min runtime",
		set: func(cluster *testCluster, start metav1.Time, duration time.Duration) {
			cluster.pendingGroup.Spec.PriorityClassName = highPriorityClass
			cluster.queue.Spec.PreemptMinRuntime = &metav1.Duration{Duration: duration}
			cluster.runningGroup.Annotations[constants.LastStartTimeStamp] = start.UTC().Format(time.RFC3339)
		},
		pod: "running", applies: "Running", over: "Releasing",
	}
	preemptionDelay = timeRule{
		name: "preemption delay",
		set: func(cluster *testCluster, start metav1.Time, duration time.Duration) {
			cluster.pendingGroup.Spec.PriorityClassName = highPriorityClass
			cluster.pendingGroup.Spec.PreemptionDelay = &metav1.Duration{Duration: duration}
			cluster.pendingGroup.CreationTimestamp = start
		},
		pod: "running", applies: "Running", over: "Releasing",
	}
	stalenessGracePeriod = timeRule{
		name: "staleness grace period",
		set: func(cluster *testCluster, start metav1.Time, duration time.Duration) {
			cluster.runningGroup.Spec.MinMember = ptr.To(int32(2))
			cluster.runningGroup.Spec.StalenessGracePeriod = &metav1.Duration{Duration: duration}
			cluster.runningGroup.Annotations[constants.StalePodgroupTimeStamp] = start.UTC().Format(time.RFC3339)
		},
		pod: "running", applies: "Running", over: "Releasing",
	}

	// The last three rules start during the session, at a time that is not part of the snapshot.
	stalenessGracePeriodOfNewlyStaleJob = timeRule{
		name: "staleness grace period of a job found stale in the session",
		set: func(cluster *testCluster, _ metav1.Time, duration time.Duration) {
			cluster.runningGroup.Spec.MinMember = ptr.To(int32(2))
			cluster.runningGroup.Spec.StalenessGracePeriod = &metav1.Duration{Duration: duration}
		},
		pod: "running", applies: "Running", over: "Releasing",
	}
	minRuntimeOfStartedJob = timeRule{
		name: "min runtime of a job started in the session",
		set: func(cluster *testCluster, _ metav1.Time, duration time.Duration) {
			// The started job gets the second GPU before the pending job can preempt for both.
			cluster.node.Status.Allocatable[constants.NvidiaGpuResource] = resource.MustParse("2")
			cluster.addJob("started", "")
			cluster.pendingPod.Spec.Containers[0].Resources.Requests[constants.NvidiaGpuResource] = resource.MustParse("2")
			cluster.pendingGroup.Spec.PriorityClassName = highPriorityClass
			cluster.queue.Spec.PreemptMinRuntime = &metav1.Duration{Duration: duration}
		},
		pod: "started", applies: "Binding", over: "Releasing",
	}
	preemptionDelayOfEvictedJob = timeRule{
		name: "preemption delay of a job evicted in the session",
		set: func(cluster *testCluster, _ metav1.Time, duration time.Duration) {
			// The pending job reclaims the running pod for its own queue. That starts the delay of the evicted job again,
			// before its other pod can preempt the low priority pod on the other node.
			ownQueue := newQueue("own-queue", "parent-queue")
			ownQueue.Spec.Resources.GPU.Quota, cluster.queue.Spec.Resources.GPU.Quota = 1, 1
			cluster.objects.Queues = append(cluster.objects.Queues, ownQueue)
			cluster.pendingGroup.Spec.Queue = ownQueue.Name
			cluster.pendingPod.Spec.NodeSelector = map[string]string{corev1.LabelHostname: "node"}

			cluster.objects.Nodes = append(cluster.objects.Nodes, newNode("other-node"))
			cluster.addJob("low-priority", "other-node")
			cluster.addPod("evicted-pending", "running", "").Spec.NodeSelector = map[string]string{corev1.LabelHostname: "other-node"}
			cluster.runningGroup.Spec.PriorityClassName = highPriorityClass
			cluster.runningGroup.Spec.PreemptionDelay = &metav1.Duration{Duration: duration}
		},
		pod: "evicted-pending", applies: "Pending", over: "Pipelined",
	}
)

func TestReplayDecidesAtCaptureTime(t *testing.T) {
	require.NoError(t, initScheduler())

	for _, rule := range []timeRule{stuckInReleasing, minRuntime, preemptionDelay, stalenessGracePeriod} {
		t.Run(rule.name, func(t *testing.T) {
			// Each time, the local clock is an hour off to the side where it would reverse the decision.
			hourAgo, inAnHour := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
			assert.Equal(t, rule.applies, replay(t, rule, longRule, &hourAgo), "the rule should still apply")
			assert.Equal(t, rule.over, replay(t, rule, shortRule, &inAnHour), "the rule should be over")
		})
	}
	for _, rule := range []timeRule{stalenessGracePeriodOfNewlyStaleJob, minRuntimeOfStartedJob, preemptionDelayOfEvictedJob} {
		t.Run(rule.name, func(t *testing.T) {
			// By the local clock, the rule would start an hour before the capture and be over at once.
			inAnHour := time.Now().Add(time.Hour)
			assert.Equal(t, rule.applies, replay(t, rule, longRule, &inAnHour), "the rule should apply")
			assert.Equal(t, rule.over, replay(t, rule, 0, &inAnHour), "the rule should not apply without a duration")
		})
	}
}

// Snapshots from before captureTime was added are still replayed as of the current time.
func TestReplayWithoutCaptureTime(t *testing.T) {
	require.NoError(t, initScheduler())

	// The first rule applies before the session opens, and the second one in the session. They read the time separately.
	for _, rule := range []timeRule{stuckInReleasing, preemptionDelay} {
		t.Run(rule.name, func(t *testing.T) {
			assert.Equal(t, rule.applies, replay(t, rule, longRule, nil), "the rule should still apply")
			assert.Equal(t, rule.over, replay(t, rule, shortRule, nil), "the rule should be over")
		})
	}
}

// initScheduler runs once per process, as it replaces the global loggers. The status updater of an earlier replay may
// still be using them: closing stopCh tells it to stop, but does not wait for it.
var initScheduler = sync.OnceValue(func() error {
	if err := log.InitLoggers(0, false); err != nil {
		return err
	}
	actions.InitDefaultActions()
	plugins.InitDefaultPlugins()
	return nil
})

// replay runs one session over a snapshot file with the given rule, and returns the status that the rule's pod ends with.
func replay(t *testing.T, rule timeRule, duration time.Duration, captureTime *time.Time) string {
	t.Helper()
	cluster := newTestCluster()
	rule.set(cluster, metav1.NewTime(ptr.Deref(captureTime, time.Now()).Add(-ruleAge)), duration)
	snapshot, err := loadSnapshot(writeSnapshotFile(t, cluster, captureTime))
	require.NoError(t, err)
	schedulerCache, err := newSchedulerCache(snapshot)
	require.NoError(t, err)
	stopCh := make(chan struct{})
	defer close(stopCh)
	schedulerCache.Run(stopCh)
	schedulerCache.WaitForCacheSync(stopCh)

	ssn, err := framework.OpenSession(schedulerCache, snapshot.Config, snapshot.SchedulerParams, "", http.NewServeMux())
	require.NoError(t, err)
	defer framework.CloseSession(ssn)
	configuredActions, err := conf_util.GetActionsFromConfig(snapshot.Config)
	require.NoError(t, err)
	for _, action := range configuredActions {
		action.Execute(ssn)
	}

	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		for _, task := range job.GetAllPodsMap() {
			if task.Name == rule.pod {
				return task.Status.String()
			}
		}
	}
	return "not in the session"
}

// writeSnapshotFile writes the JSON fields by name, as the format is shared with other versions of the tool.
func writeSnapshotFile(t *testing.T, cluster *testCluster, captureTime *time.Time) string {
	t.Helper()
	config, err := conf_util.GetDefaultSchedulerConf()
	require.NoError(t, err)
	fields := map[string]any{"config": config, "schedulerParams": cluster.params, "rawObjects": cluster.objects}
	if captureTime != nil {
		fields["captureTime"] = captureTime
	}

	path := filepath.Join(t.TempDir(), "snapshot.zip")
	file, err := os.Create(path)
	require.NoError(t, err)
	defer file.Close()
	zipWriter := zip.NewWriter(file)
	jsonWriter, err := zipWriter.Create(snapshot.SnapshotFileName)
	require.NoError(t, err)
	require.NoError(t, json.NewEncoder(jsonWriter).Encode(fields))
	require.NoError(t, zipWriter.Close())
	return path
}

// testCluster has a single GPU, held by the running pod and wanted by the pending one.
type testCluster struct {
	params                     *conf.SchedulerParams
	objects                    *snapshot.RawKubernetesObjects
	node                       *corev1.Node
	queue                      *enginev2.Queue
	runningGroup, pendingGroup *enginev2alpha2.PodGroup
	runningPod, pendingPod     *corev1.Pod
}

func newTestCluster() *testCluster {
	cluster := &testCluster{
		params: &conf.SchedulerParams{
			PartitionParams:             &conf.SchedulingNodePoolParams{},
			NumOfStatusRecordingWorkers: 1,
		},
		node:  newNode("node"),
		queue: newQueue("queue", "parent-queue"),
	}
	cluster.objects = &snapshot.RawKubernetesObjects{
		Nodes:  []*corev1.Node{cluster.node},
		Queues: []*enginev2.Queue{newQueue("parent-queue", ""), cluster.queue},
		PriorityClasses: []*schedulingv1.PriorityClass{{
			ObjectMeta: metav1.ObjectMeta{Name: highPriorityClass},
			Value:      constants.DefaultPodGroupPriority + 1,
		}},
	}
	cluster.runningGroup, cluster.runningPod = cluster.addJob("running", "node")
	cluster.pendingGroup, cluster.pendingPod = cluster.addJob("pending", "")
	return cluster
}

// addJob adds a job with one pod.
func (cluster *testCluster) addJob(name, nodeName string) (*enginev2alpha2.PodGroup, *corev1.Pod) {
	podGroup := &enginev2alpha2.PodGroup{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", Annotations: map[string]string{}},
		Spec:       enginev2alpha2.PodGroupSpec{Queue: "queue"},
	}
	cluster.objects.PodGroups = append(cluster.objects.PodGroups, podGroup)
	return podGroup, cluster.addPod(name, name, nodeName)
}

// addPod adds a pod that uses one GPU. It runs on the given node, or is pending without one.
func (cluster *testCluster) addPod(name, podGroupName, nodeName string) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "default", UID: types.UID(name),
			Annotations: map[string]string{constants.PodGroupAnnotationForPod: podGroupName},
		},
		Spec: corev1.PodSpec{
			SchedulerName: constants.DefaultSchedulerName,
			NodeName:      nodeName,
			Containers: []corev1.Container{{Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{constants.NvidiaGpuResource: resource.MustParse("1")},
			}}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodPending},
	}
	if nodeName != "" {
		pod.Status.Phase = corev1.PodRunning
	}
	cluster.objects.Pods = append(cluster.objects.Pods, pod)
	return pod
}

func newQueue(name, parent string) *enginev2.Queue {
	return &enginev2.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: enginev2.QueueSpec{
			ParentQueue: parent,
			Resources:   &enginev2.QueueResources{GPU: enginev2.QueueResource{Quota: -1, Limit: -1}},
		},
	}
}

func newNode(name string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{corev1.LabelHostname: name}},
		Status: corev1.NodeStatus{Allocatable: corev1.ResourceList{
			corev1.ResourcePods:         resource.MustParse("110"),
			constants.NvidiaGpuResource: resource.MustParse("1"),
		}},
	}
}
