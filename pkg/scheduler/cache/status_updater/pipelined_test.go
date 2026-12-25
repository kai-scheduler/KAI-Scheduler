// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package status_updater

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

const pipelinedMessage = "Pod ns/pod was pipelined to node node-a"

// newQueueOnlyStatusUpdater returns a status updater whose update queue is buffered and never
// drained, so a test can inspect what would have been written without running workers.
func newQueueOnlyStatusUpdater() (*defaultStatusUpdater, *record.FakeRecorder) {
	recorder := record.NewFakeRecorder(100)
	return &defaultStatusUpdater{
		recorder:      recorder,
		updateQueueIn: make(chan *updatePayload, 100),
	}, recorder
}

func podScheduledCondition(t *testing.T, pod *v1.Pod) v1.PodCondition {
	t.Helper()
	for _, condition := range pod.Status.Conditions {
		if condition.Type == v1.PodScheduled {
			return condition
		}
	}
	require.Fail(t, "pod has no PodScheduled condition")
	return v1.PodCondition{}
}

// queuedPodStatusPatch returns the PodScheduled condition in the pod status patch queued for the
// pod, or nil when none is queued.
func queuedPodStatusPatch(t *testing.T, su *defaultStatusUpdater, pod *v1.Pod) *v1.PodCondition {
	t.Helper()
	value, found := su.inFlightPods.Load(su.keyForPodStatusPayload(pod.Name, pod.Namespace, pod.UID))
	if !found {
		return nil
	}
	update := value.(*inflightUpdate)
	require.Equal(t, []string{"status"}, update.subResources)

	var patch struct {
		Status v1.PodStatus `json:"status"`
	}
	require.NoError(t, json.Unmarshal(update.patchData, &patch))
	require.Len(t, patch.Status.Conditions, 1)
	return &patch.Status.Conditions[0]
}

func newPendingPod(conditions ...v1.PodCondition) *v1.Pod {
	return &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "ns", UID: "pod-uid"},
		Status:     v1.PodStatus{Phase: v1.PodPending, Conditions: conditions},
	}
}

func TestPipelinedSetsPodScheduledReason(t *testing.T) {
	unschedulable := v1.PodCondition{
		Type:    v1.PodScheduled,
		Status:  v1.ConditionFalse,
		Reason:  v1.PodReasonUnschedulable,
		Message: "0/3 nodes are available",
	}
	pipelined := v1.PodCondition{
		Type:    v1.PodScheduled,
		Status:  v1.ConditionFalse,
		Reason:  PodReasonPipelined,
		Message: pipelinedMessage,
	}
	pipelinedElsewhere := *pipelined.DeepCopy()
	pipelinedElsewhere.Message = "Pod ns/pod was pipelined to node node-b"

	for _, test := range []struct {
		name              string
		conditions        []v1.PodCondition
		markUnschedulable *bool
		nilPodGroup       bool
		expectedReason    string
		expectedMessage   string
		expectPatch       bool
	}{
		{
			name:            "pod without a condition is marked pipelined",
			expectedReason:  PodReasonPipelined,
			expectedMessage: pipelinedMessage,
			expectPatch:     true,
		},
		{
			name:            "unschedulable pod is marked pipelined",
			conditions:      []v1.PodCondition{unschedulable},
			expectedReason:  PodReasonPipelined,
			expectedMessage: pipelinedMessage,
			expectPatch:     true,
		},
		{
			name:            "pod pipelined to the same node again is not patched",
			conditions:      []v1.PodCondition{pipelined},
			expectedReason:  PodReasonPipelined,
			expectedMessage: pipelinedMessage,
			expectPatch:     false,
		},
		{
			name:            "pod pipelined to another node gets the new node",
			conditions:      []v1.PodCondition{pipelinedElsewhere},
			expectedReason:  PodReasonPipelined,
			expectedMessage: pipelinedMessage,
			expectPatch:     true,
		},
		{
			name:            "missing pod group uses the MarkUnschedulable default",
			nilPodGroup:     true,
			expectedReason:  PodReasonPipelined,
			expectedMessage: pipelinedMessage,
			expectPatch:     true,
		},
		{
			name:              "pod group that opts out of MarkUnschedulable keeps its condition",
			conditions:        []v1.PodCondition{unschedulable},
			markUnschedulable: ptr.To(false),
			expectedReason:    v1.PodReasonUnschedulable,
			expectedMessage:   unschedulable.Message,
			expectPatch:       false,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			su, recorder := newQueueOnlyStatusUpdater()
			pod := newPendingPod(test.conditions...)
			var podGroup *enginev2alpha2.PodGroup
			if !test.nilPodGroup {
				podGroup = &enginev2alpha2.PodGroup{
					Spec: enginev2alpha2.PodGroupSpec{MarkUnschedulable: test.markUnschedulable},
				}
			}

			su.Pipelined(pod, podGroup, pipelinedMessage)

			require.Len(t, recorder.Events, 1)
			assert.Equal(t, "Normal Pipelined "+pipelinedMessage, <-recorder.Events)

			condition := podScheduledCondition(t, pod)
			assert.Equal(t, v1.ConditionFalse, condition.Status)
			assert.Equal(t, test.expectedReason, condition.Reason)
			assert.Equal(t, test.expectedMessage, condition.Message)

			patched := queuedPodStatusPatch(t, su, pod)
			if !test.expectPatch {
				assert.Nil(t, patched)
				return
			}
			require.NotNil(t, patched)
			assert.Equal(t, v1.PodScheduled, patched.Type)
			assert.Equal(t, v1.ConditionFalse, patched.Status)
			assert.Equal(t, PodReasonPipelined, patched.Reason)
			assert.Equal(t, pipelinedMessage, patched.Message)
		})
	}
}

// Consolidation, preempt and reclaim pipeline a relocated victim to its new node, but the victim
// is a bound pod that is evicted and replaced, so its PodScheduled condition must not change.
func TestPipelinedLeavesBoundPodCondition(t *testing.T) {
	su, recorder := newQueueOnlyStatusUpdater()
	scheduled := v1.PodCondition{Type: v1.PodScheduled, Status: v1.ConditionTrue}
	pod := newPendingPod(scheduled)
	pod.Spec.NodeName = "node-old"
	pod.Status.Phase = v1.PodRunning

	su.Pipelined(pod, &enginev2alpha2.PodGroup{}, pipelinedMessage)

	require.Len(t, recorder.Events, 1)
	assert.Equal(t, "Normal Pipelined "+pipelinedMessage, <-recorder.Events)
	assert.Equal(t, []v1.PodCondition{scheduled}, pod.Status.Conditions)
	assert.Nil(t, queuedPodStatusPatch(t, su, pod))
}

func TestPipelinedPodReturnsToUnschedulable(t *testing.T) {
	su, _ := newQueueOnlyStatusUpdater()
	pod := newPendingPod(v1.PodCondition{
		Type:    v1.PodScheduled,
		Status:  v1.ConditionFalse,
		Reason:  PodReasonPipelined,
		Message: pipelinedMessage,
	})

	require.NoError(t, su.markTaskUnschedulable(pod, "0/3 nodes are available", true))

	condition := podScheduledCondition(t, pod)
	assert.Equal(t, v1.PodReasonUnschedulable, condition.Reason)
	patched := queuedPodStatusPatch(t, su, pod)
	require.NotNil(t, patched)
	assert.Equal(t, v1.PodReasonUnschedulable, patched.Reason)
}

// A task pipelined in a session is no longer Pending when the session records job statuses, so
// marking the job's pending tasks unschedulable must leave its Pipelined reason in place.
func TestRecordJobStatusEventKeepsPipelinedReason(t *testing.T) {
	jobs, _, _ := jobs_fake.BuildJobsAndTasksMaps([]*jobs_fake.TestJobBasic{{
		Name:      "job",
		Namespace: "ns",
		QueueName: "queue",
		Tasks: []*tasks_fake.TestTaskBasic{
			{Name: "pipelined", State: pod_status.Pipelined, NodeName: "node-a"},
			{Name: "pending", State: pod_status.Pending},
		},
	}}, resource_info.NewResourceVectorMap())
	job := jobs[common_info.NewPodGroupID("ns", "job")]
	require.NotNil(t, job)

	var pipelinedPod, pendingPod *v1.Pod
	for _, task := range job.GetAllPodsMap() {
		switch task.Status {
		case pod_status.Pipelined:
			pipelinedPod = task.Pod
		case pod_status.Pending:
			pendingPod = task.Pod
		}
	}
	require.NotNil(t, pipelinedPod)
	require.NotNil(t, pendingPod)
	// The fake sets spec.nodeName from the task's node; a pipelined pod is not bound yet.
	pipelinedPod.Spec.NodeName = ""

	su, _ := newQueueOnlyStatusUpdater()
	su.Pipelined(pipelinedPod, job.PodGroup, pipelinedMessage)
	require.NoError(t, su.RecordJobStatusEvent(job, nil))

	assert.Equal(t, PodReasonPipelined, podScheduledCondition(t, pipelinedPod).Reason)
	patched := queuedPodStatusPatch(t, su, pipelinedPod)
	require.NotNil(t, patched)
	assert.Equal(t, PodReasonPipelined, patched.Reason)

	assert.Equal(t, v1.PodReasonUnschedulable, podScheduledCondition(t, pendingPod).Reason)
}
