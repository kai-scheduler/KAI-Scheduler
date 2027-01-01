// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package topology

import (
	"fmt"
	"testing"

	kaiv1alpha1 "github.com/kai-scheduler/api/kai/v1alpha1"
	"golang.org/x/exp/maps"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/topology_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

const (
	benchRacks        = 64
	benchHostsPerRack = 8
	benchGPUsPerHost  = 2
)

// BenchmarkSubSetNodesFn runs a gang that requires a rack and prefers a host against 64 racks of 8 hosts,
// where no single host fits the gang. Uniform tasks use representor pod accounting; mixed tasks do not.
func BenchmarkSubSetNodesFn(b *testing.B) {
	rackGPUs := benchHostsPerRack * benchGPUsPerHost
	for _, tc := range []struct {
		name  string
		tasks int
		mixed bool
		fits  bool
	}{
		{"uniform/fits-rack", rackGPUs, false, true},
		{"uniform/fits-none", rackGPUs + 1, false, false},
		{"mixed/fits-rack", rackGPUs - 1, true, true},
		{"mixed/fits-none", rackGPUs, true, false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			benchmarkSubSetNodesFn(b, tc.tasks, tc.mixed, tc.fits)
		})
	}
}

func benchmarkSubSetNodesFn(b *testing.B, numTasks int, mixed, fits bool) {
	nodes := map[string]nodes_fake.TestNodeBasic{}
	for r := 0; r < benchRacks; r++ {
		for h := 0; h < benchHostsPerRack; h++ {
			host := fmt.Sprintf("rack-%d-host-%d", r, h)
			nodes[host] = nodes_fake.TestNodeBasic{
				GPUs: benchGPUsPerHost, CPUMillis: 64000, MaxTaskNum: ptr.To(100),
				Labels: map[string]string{"rack": fmt.Sprintf("rack-%d", r), "kubernetes.io/hostname": host},
			}
		}
	}
	tasks := make([]*tasks_fake.TestTaskBasic, numTasks)
	for i := range tasks {
		tasks[i] = &tasks_fake.TestTaskBasic{State: pod_status.Pending}
	}
	if mixed {
		tasks[0].RequiredGPUs = ptr.To(int64(2))
	}
	job := &jobs_fake.TestJobBasic{
		Name: "job", RequiredGPUsPerTask: 1,
		RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
			&topology_info.TopologyConstraintInfo{
				Topology: "t", RequiredLevel: "rack", PreferredLevel: "kubernetes.io/hostname"}),
		Tasks: tasks,
	}
	vectorMap := resource_info.NewResourceVectorMap()
	jobs, tasksToNodes, _ := jobs_fake.BuildJobsAndTasksMaps([]*jobs_fake.TestJobBasic{job}, vectorMap)
	nodeInfos := nodes_fake.BuildNodesInfoMap(nodes, tasksToNodes, nil, vectorMap)
	j := jobs["job"]
	plugin := &topologyPlugin{TopologyTrees: map[string]*Info{}, subGroupNodeScores: map[subgroupName]map[string]float64{}}
	plugin.initializeTopologyTree([]*kaiv1alpha1.Topology{{
		ObjectMeta: metav1.ObjectMeta{Name: "t"},
		Spec: kaiv1alpha1.TopologySpec{Levels: []kaiv1alpha1.TopologyLevel{
			{NodeLabel: "rack"}, {NodeLabel: "kubernetes.io/hostname"}}},
	}}, nodeInfos, vectorMap)
	subGroup := &j.RootSubGroupSet.SubGroupInfo
	podSets := j.RootSubGroupSet.GetDescendantPodSets()
	tasksToAllocate := podgroup_info.GetTasksToAllocate(j, nil, nil, podgroup_info.RealTaskAllocation)
	nodeSet := maps.Values(nodeInfos)

	subsets, err := plugin.subSetNodesFn(j, subGroup, podSets, tasksToAllocate, nodeSet)
	if err != nil {
		b.Fatal(err)
	}
	if (len(subsets) > 0) != fits {
		b.Fatalf("got %d node sets, want fits=%v", len(subsets), fits)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		j.JobFitErrors = make([]common_info.JobFitError, 0)
		if _, err := plugin.subSetNodesFn(j, subGroup, podSets, tasksToAllocate, nodeSet); err != nil {
			b.Fatal(err)
		}
	}
}
