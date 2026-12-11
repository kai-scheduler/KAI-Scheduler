// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solver_comparison_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/contractcheck"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/solver_comparison"
)

func TestCaptureScoresClaimOnlyReservationRelocation(t *testing.T) {
	ssn, pending, victim, task := reconstructionFixture(t)
	require.NoError(t, victim.UpdateTaskStatus(task, pod_status.Pipelined))
	task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{UID: types.UID("claim-before")}
	before := solver_comparison.Capture(ssn, nil)
	task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{UID: types.UID("claim-after")}
	after := solver_comparison.Capture(ssn, nil)
	require.NotEqual(t, before, after)
	var selected []string
	for index, state := range after.Tasks {
		if state.JobUID == string(pending.UID) {
			selected = append(selected, state.UID)
			after.Tasks[index].Status = "pipelined"
			after.Tasks[index].Active = true
			after.Tasks[index].Location.Node = "other"
		}
	}
	ref, err := contractcheck.Freeze(contractcheck.ComparisonCase{Initial: before, PendingJobUID: string(pending.UID), RequiredTasks: selected, Mode: contractcheck.Admission, VictimOrder: []string{string(victim.UID)}})
	require.NoError(t, err)
	score, err := ref.Validate(contractcheck.Outcome{Solved: true, LiveStatement: true, PolicyAccepted: true, Final: after})
	require.NoError(t, err)
	require.Equal(t, 1, score.DisruptedJobs)
	require.Equal(t, 1, score.Relocations)
	require.Zero(t, score.PodEvictions)
}

func TestCaptureNormalizesOnlyPendingScratch(t *testing.T) {
	for _, test := range []struct {
		name    string
		pending bool
		mutate  func(*pod_info.PodInfo)
		equal   bool
	}{
		{"pending with node accepted", true, func(p *pod_info.PodInfo) { p.AcceptedResourceVector[0]++ }, true},
		{"pending with node groups", true, func(p *pod_info.PodInfo) { p.SetGPUGroupIDs([]string{"changed"}) }, false},
		{"pending with node NUMA", true, func(p *pod_info.PodInfo) {
			p.NUMAPlacement = pod_info.NUMAPlacement{Zones: []pod_info.ZonePlacement{{ZoneIndex: 0}}}
		}, false},
		{"pending with node rawnode", true, func(p *pod_info.PodInfo) { p.NodeName = "other" }, false},
		{"pending accepted", true, func(p *pod_info.PodInfo) { p.AcceptedResourceVector[0]++ }, true},
		{"pending groups", true, func(p *pod_info.PodInfo) { p.SetGPUGroupIDs([]string{"scratch"}) }, true},
		{"pending NUMA", true, func(p *pod_info.PodInfo) {
			p.NUMAPlacement = pod_info.NUMAPlacement{Zones: []pod_info.ZonePlacement{{ZoneIndex: 0}}}
		}, true},
		{"pending virtual", true, func(p *pod_info.PodInfo) { p.IsVirtualStatus = !p.IsVirtualStatus }, false},
		{"pending claims", true, func(p *pod_info.PodInfo) { p.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{UID: "changed"} }, false},
		{"pending node", true, func(p *pod_info.PodInfo) { p.NodeName = "unexpected" }, false},
		{"pending status", true, func(p *pod_info.PodInfo) { p.Status = pod_status.Gated }, false},
		{"pending requested", true, func(p *pod_info.PodInfo) { p.ResReqVector[0]++ }, false},
		{"reservation accepted", false, func(p *pod_info.PodInfo) { p.AcceptedResourceVector[0]++ }, false},
		{"reservation groups", false, func(p *pod_info.PodInfo) { p.SetGPUGroupIDs([]string{"changed"}) }, false},
		{"reservation NUMA", false, func(p *pod_info.PodInfo) {
			p.NUMAPlacement = pod_info.NUMAPlacement{Zones: []pod_info.ZonePlacement{{ZoneIndex: 0}}}
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ssn, pending, victim, task := reconstructionFixture(t)
			if test.pending {
				for _, p := range pending.GetAllPodsMap() {
					task = p
				}
			} else {
				require.NoError(t, victim.UpdateTaskStatus(task, pod_status.Pipelined))
			}
			if strings.HasPrefix(test.name, "pending with node") {
				task.NodeName = "original"
			}
			before := solver_comparison.Capture(ssn, nil)
			raw := solver_comparison.PendingScratch(ssn)
			test.mutate(task)
			after := solver_comparison.Capture(ssn, nil)
			if test.equal {
				require.Equal(t, before, after)
				require.NotEqual(t, raw, solver_comparison.PendingScratch(ssn))
			} else {
				require.NotEqual(t, before, after)
			}
		})
	}
}
