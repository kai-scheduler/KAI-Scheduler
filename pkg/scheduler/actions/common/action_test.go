// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/queue_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

func TestTaskAllocationModeForPipelining(t *testing.T) {
	preemptor := podgroup_info.NewPodGroupInfo("preemptor")
	victim := podgroup_info.NewPodGroupInfo("victim")

	require.Equal(t, podgroup_info.SimulatedTaskAllocation,
		taskAllocationModeForPipelining(preemptor, preemptor, podgroup_info.SimulatedTaskAllocation))
	require.Equal(t, podgroup_info.PartialTaskAllocation,
		taskAllocationModeForPipelining(preemptor, preemptor, podgroup_info.PartialTaskAllocation))
	require.Equal(t, podgroup_info.VictimReallocation,
		taskAllocationModeForPipelining(victim, preemptor, podgroup_info.PartialTaskAllocation))
}

func TestGetJobsToAllocateUsesScenarioRepresentative(t *testing.T) {
	first := &pod_info.PodInfo{UID: "first", Job: "reclaimer", Status: pod_status.Pending}
	second := &pod_info.PodInfo{UID: "second", Job: "reclaimer", Status: pod_status.Pending}
	reclaimer := podgroup_info.NewPodGroupInfo("reclaimer", first, second)
	reclaimer.Queue = "q"
	partial := reclaimer.CloneWithTasks([]*pod_info.PodInfo{second})

	victimFirst := &pod_info.PodInfo{UID: "victim-first", Job: "victim", Status: pod_status.Releasing}
	victimSecond := &pod_info.PodInfo{UID: "victim-second", Job: "victim", Status: pod_status.Releasing}
	victim := podgroup_info.NewPodGroupInfo("victim", victimFirst, victimSecond)
	victim.Queue = "q"
	ssn := &framework.Session{ClusterInfo: api.NewClusterInfo()}
	ssn.ClusterInfo.Queues["q"] = &queue_info.QueueInfo{UID: "q"}
	ssn.ClusterInfo.PodGroupInfos[reclaimer.UID] = reclaimer
	ssn.ClusterInfo.PodGroupInfos[victim.UID] = victim

	order := GetJobsToAllocate(ssn, []*pod_info.PodInfo{victimFirst, victimSecond}, partial)
	require.Same(t, partial, order.PopNextJob())
	require.Same(t, victim, order.PopNextJob())
	require.Nil(t, order.PopNextJob())
}
