// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package consolidation_test

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	. "go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

// Moving both replicas of the elastic job would free node0 for the pending job, and node1 and node2 have room
// for them, but the simulation places back one replica per victim job, so no such scenario solves. The search
// rejects those scenarios without simulating them: every simulated scenario is one the pending job does not fit.
func TestConsolidationRejectsScenariosThatMoveTwoReplicasOfAnElasticJobWithoutSimulating(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	controller := NewController(t)
	defer controller.Finish()

	ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
		Name: "two replicas of an elastic job hold the node a pending job needs",
		Jobs: []*jobs_fake.TestJobBasic{
			{
				Name:                "elastic-job",
				RequiredGPUsPerTask: 1,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "queue0",
				RootSubGroupSet:     jobs_fake.DefaultSubGroup(1),
				Tasks: []*tasks_fake.TestTaskBasic{
					{NodeName: "node0", State: pod_status.Running},
					{NodeName: "node0", State: pod_status.Running},
				},
			},
			{
				Name:                "build-job",
				RequiredGPUsPerTask: 1,
				Priority:            constants.PriorityBuildNumber,
				QueueName:           "queue0",
				Tasks: []*tasks_fake.TestTaskBasic{
					{NodeName: "node1", State: pod_status.Running},
				},
			},
			{
				Name:                "pending-job",
				RequiredGPUsPerTask: 2,
				Priority:            constants.PriorityTrainNumber,
				QueueName:           "queue0",
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
				},
			},
		},
		Nodes: map[string]nodes_fake.TestNodeBasic{
			"node0": {GPUs: 2},
			"node1": {GPUs: 2},
			"node2": {GPUs: 1},
		},
		Queues: []test_utils.TestQueueBasic{{
			Name:         "queue0",
			DeservedGPUs: 5,
		}},
	}, controller)
	simulatedBefore := consolidationScenarioCount(t, "scenario_search_scenarios_total", "state", "simulated")
	rejectedBefore := consolidationScenarioCount(t, "scenario_search_scenarios_total", "state", "validator_rejected")
	unsolvedBefore := consolidationScenarioCount(t, "scenario_search_duration_seconds", "result", "unsolved")

	consolidation.New().Execute(ssn)

	for _, task := range ssn.ClusterInfo.PodGroupInfos["pending-job"].GetAllPodsMap() {
		require.Equal(t, pod_status.Pending, task.Status)
	}
	for _, task := range ssn.ClusterInfo.PodGroupInfos["elastic-job"].GetAllPodsMap() {
		require.Equal(t, pod_status.Running, task.Status)
	}
	simulated := consolidationScenarioCount(t, "scenario_search_scenarios_total", "state", "simulated") -
		simulatedBefore
	rejected := consolidationScenarioCount(t, "scenario_search_scenarios_total", "state", "validator_rejected") -
		rejectedBefore
	unsolved := consolidationScenarioCount(t, "scenario_search_duration_seconds", "result", "unsolved") - unsolvedBefore
	require.Positive(t, rejected, "no scenario moved both replicas")
	require.Equal(t, unsolved, simulated, "a simulated scenario was rejected by the validator")
}

// consolidationScenarioCount sums a scenario-search counter, or a histogram's sample count, over the
// consolidation series whose label has the given value.
func consolidationScenarioCount(t *testing.T, name, label, value string) float64 {
	t.Helper()

	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	total := 0.0
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := map[string]string{}
			for _, pair := range metric.GetLabel() {
				labels[pair.GetName()] = pair.GetValue()
			}
			if labels["action"] != "consolidation" || labels[label] != value {
				continue
			}
			if metric.GetCounter() != nil {
				total += metric.GetCounter().GetValue()
			}
			if metric.GetHistogram() != nil {
				total += float64(metric.GetHistogram().GetSampleCount())
			}
		}
	}
	return total
}
