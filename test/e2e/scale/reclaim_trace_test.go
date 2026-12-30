// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale

import (
	"context"
	"encoding/json"
	"github.com/prometheus/common/model"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings"
	testcontext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	"github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func TestReclaimTrace(t *testing.T) {
	r := startReclaimTrace("test")
	defer currentReclaim.CompareAndSwap(r, nil)
	r.observe("controller_deleted", r.start.Add(3*time.Second))
	pod := v1.Pod{}
	pod.Annotations = map[string]string{bindings.AllocatedAt: r.start.Add(7 * time.Second).Format(time.RFC3339)}
	pod.Status.Conditions = []v1.PodCondition{{Type: v1.PodScheduled, Status: v1.ConditionTrue, LastTransitionTime: metav1.NewTime(r.start.Add(11 * time.Second))}}
	other := pod.DeepCopy()
	other.Annotations = nil
	r.scheduled([]v1.Pod{pod, *other})
	malformed := stampedPodGroup(r.start)
	malformed.Annotations[constants.LastStartTimeStamp] = "invalid"
	r.poll([]v2alpha2.PodGroup{stampedPodGroup(r.start), {}, malformed}, nil)
	r.poll(nil, context.DeadlineExceeded)
	d := r.details(t.Context(), &testcontext.TestContext{ControllerClient: fake.NewClientBuilder().Build()})
	r.observe("controller_deleted", r.start.Add(3*time.Second))
	events := d["events_by_second"].(map[string]map[int64]int)
	require.Equal(t, 1, events["controller_deleted"][3])
	require.Equal(t, 1, events["allocated"][7])
	require.Equal(t, 2, events["scheduled"][11])
	require.Equal(t, 1, r.lag[4])
	require.Equal(t, 1, r.stamped[0])
	histogram := r.eventTimes([]v1.Event{{Reason: "Pipelined", FirstTimestamp: metav1.NewTime(r.start.Add(2 * time.Second))}, {Reason: "Ignored"}})
	require.Equal(t, map[string]map[int64]int{"Pipelined": {2: 1}}, histogram)
	data := r.compactMetrics(model.Matrix{&model.SampleStream{
		Metric: model.Metric{model.MetricNameLabel: "kai_action_scheduling_latency_seconds_sum", "pod": "ignored", "action": "reclaim"},
		Values: []model.SamplePair{{Timestamp: model.TimeFromUnix(r.start.Unix() + 10), Value: 5}, {Timestamp: model.TimeFromUnix(r.start.Unix() + 11), Value: model.SampleValue(math.NaN())}},
	}})
	require.Len(t, data, 1)
	require.Equal(t, map[string]string{"action": "reclaim"}, data[0].Labels)
	require.Equal(t, map[int64]float64{10: 5}, data[0].Values)
	require.Equal(t, 1, events["missing_allocation"][11])
	for _, k := range []string{"valid", "missing", "invalid"} {
		require.Equal(t, 1, r.polls[0][k])
	}
	require.Equal(t, 1, r.polls[1]["list_error"])
	require.Nil(t, currentReclaim.Load())
	_, err := json.Marshal(d)
	require.NoError(t, err)
}
