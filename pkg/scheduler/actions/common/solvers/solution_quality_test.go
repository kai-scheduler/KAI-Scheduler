// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/contractcheck"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func TestQualityFinalEffects(t *testing.T) {
	for _, initial := range []pod_status.PodStatus{pod_status.Allocated, pod_status.Binding, pod_status.Bound, pod_status.Running, pod_status.Pipelined} {
		for _, change := range []string{"unchanged", "evict", "node", "device", "mode", "claim", "extended", "numa", "memory", "reservation", "accepted cache", "undone"} {
			t.Run(initial.String()+"/"+change, func(t *testing.T) {
				ssn, tasks, job := qualityTestSession(1)
				task := tasks[0]
				task.Status = initial
				task.FractionalGpuGroups = []schedulingv1alpha2.FractionalGpuGroup{{ID: "gpu-0"}}
				task.ResourceClaimInfo = bindrequest_info.ResourceClaimInfo{"claim": {Name: "old"}}
				task.ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{UID: "old"}
				task.NUMAPlacement.Zones = []pod_info.ZonePlacement{{ZoneIndex: 0, Amount: v1.ResourceList{v1.ResourceCPU: resource.MustParse("1")}}}
				task.NUMAPlacement.MemoryGroups = []pod_info.MemoryGroupPlacement{{Mask: 1}}
				ranks := map[common_info.PodGroupID]int{job.UID: 7}
				state := captureQualityState(ssn, "target", ranks)
				ranks[job.UID] = 99
				switch change {
				case "evict":
					task.Status = pod_status.Releasing
				case "node":
					task.NodeName = "other"
				case "device":
					task.FractionalGpuGroups[0].ID = "gpu-1"
				case "mode":
					task.FractionalGpuGroups[0].ComputeSharingMode = "MPS"
				case "claim":
					task.ResourceClaimInfo["claim"].Name = "new"
				case "extended":
					task.ExtendedResourceClaim.UID = "new"
				case "numa":
					task.NUMAPlacement.Zones[0].Amount[v1.ResourceCPU] = resource.MustParse("2")
				case "memory":
					task.NUMAPlacement.MemoryGroups[0].Mask = 3
				case "reservation":
					task.Status = pod_status.Pipelined
				case "accepted cache":
					task.AcceptedGpuRequirement = *tasks[0].GpuRequirement.Clone()
				case "undone":
					task.NodeName = "other"
					task.Status = pod_status.Releasing
					task.NodeName = "node"
					task.Status = initial
				}
				want := solutionQuality{}
				if change != "unchanged" && change != "accepted cache" && change != "undone" && !(change == "reservation" && initial == pod_status.Pipelined) {
					want.DisruptedJobs, want.DescendingRanks = 1, []int{7}
					if initial != pod_status.Pipelined {
						want.PodEvictions = 1
					}
					if change != "evict" && change != "reservation" {
						want.Relocations = 1
					}
				}
				require.Equal(t, want, state.Score())
			})
		}
	}
}

func TestQualityDistinctJobsAndIndependentScore(t *testing.T) {
	ssn, tasks, job := qualityTestSession(2)
	state := captureQualityState(ssn, "target", map[common_info.PodGroupID]int{job.UID: 2})
	before := contractcheck.Snapshot{Tasks: []contractcheck.TaskState{
		{UID: "pending", JobUID: "target"},
		{UID: "one", JobUID: string(job.UID), Status: "running", Active: true, Running: true, Location: contractcheck.Location{Node: "node"}},
		{UID: "two", JobUID: string(job.UID), Status: "running", Active: true, Running: true, Location: contractcheck.Location{Node: "node"}},
	}}
	reference, err := contractcheck.Freeze(contractcheck.ComparisonCase{Initial: before, PendingJobUID: "target", Mode: contractcheck.Admission,
		RequiredTasks: []string{"pending"}, VictimOrder: []string{"elastic", "elastic", string(job.UID)}})
	require.NoError(t, err)
	final := contractcheck.Snapshot{Tasks: append([]contractcheck.TaskState(nil), before.Tasks...)}
	final.Tasks[0].Active, final.Tasks[0].Location.Node = true, "outside"
	final.Tasks[1].Running, final.Tasks[1].Status = false, "reservation"
	final.Tasks[2].Running, final.Tasks[2].Status, final.Tasks[2].Location.Node = false, "reservation", "other"
	observed, err := reference.Validate(contractcheck.Outcome{Solved: true, LiveStatement: true, PolicyAccepted: true, Final: final, Evicted: []string{"one", "two"}})
	require.NoError(t, err)
	tasks[0].Status = pod_status.Pipelined
	tasks[1].Status, tasks[1].NodeName = pod_status.Pipelined, "other"
	score := state.Score()
	require.Equal(t, observed, contractcheck.Score{DirectRanks: score.DirectRanks, DisruptedJobs: score.DisruptedJobs, PodEvictions: score.PodEvictions, Relocations: score.Relocations, DescendingRanks: score.DescendingRanks})
}

func TestQualityCompareMatchesIndependentComparator(t *testing.T) {
	scores := []solutionQuality{
		{}, {nil, 1, 0, 1, []int{8}}, {nil, 1, 1, 0, []int{0}}, {nil, 1, 1, 1, []int{0}},
		{nil, 2, 2, 0, []int{8, 1}}, {nil, 2, 2, 0, []int{5, 3}},
	}
	independent := func(score solutionQuality) contractcheck.Score {
		return contractcheck.Score{DirectRanks: score.DirectRanks, DisruptedJobs: score.DisruptedJobs, PodEvictions: score.PodEvictions, Relocations: score.Relocations, DescendingRanks: score.DescendingRanks}
	}
	for _, a := range scores {
		for _, b := range scores {
			require.Equal(t, independent(a).Compare(independent(b)), a.Compare(b))
		}
	}
}

func TestQualityPlacementOrderingAndExcludedTarget(t *testing.T) {
	ssn, tasks, job := qualityTestSession(1)
	task := tasks[0]
	task.FractionalGpuGroups = []schedulingv1alpha2.FractionalGpuGroup{{ID: "a"}, {ID: "b"}}
	task.NUMAPlacement.Zones = []pod_info.ZonePlacement{{ZoneIndex: 0}, {ZoneIndex: 1}}
	state := captureQualityState(ssn, "target", nil)
	excluded := captureQualityState(ssn, job.UID, nil)
	task.FractionalGpuGroups[0], task.FractionalGpuGroups[1] = task.FractionalGpuGroups[1], task.FractionalGpuGroups[0]
	task.NUMAPlacement.Zones[0], task.NUMAPlacement.Zones[1] = task.NUMAPlacement.Zones[1], task.NUMAPlacement.Zones[0]
	require.Equal(t, solutionQuality{}, state.Score())
	task.NodeName = "other"
	require.Equal(t, solutionQuality{}, excluded.Score())
}

func BenchmarkQualityState(b *testing.B) {
	ssn, _, job := qualityTestSession(1000)
	ranks := map[common_info.PodGroupID]int{job.UID: 0}
	b.Run("freeze-1000", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			captureQualityState(ssn, "target", ranks)
		}
	})
	state := captureQualityState(ssn, "target", ranks)
	b.Run("score-1000", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			state.Score()
		}
	})
}

func qualityTestSession(count int) (*framework.Session, []*pod_info.PodInfo, *podgroup_info.PodGroupInfo) {
	job, tasks := createJobWithTasks(count, 1, "default", v1.PodRunning, []v1.ResourceRequirements{requireOneGPU()})
	for _, task := range tasks {
		task.NodeName = "node"
	}
	ssn := &framework.Session{ClusterInfo: &api.ClusterInfo{PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{job.UID: job}}}
	return ssn, tasks, job
}
