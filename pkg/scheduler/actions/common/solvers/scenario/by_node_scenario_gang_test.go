// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scenario

import (
	"reflect"
	"testing"

	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

func TestByNodeScenario_VictimsTasksFromNodes_CoreKeepsSurplusThatStillMeetsMin(t *testing.T) {
	surplusNode2 := newScenarioTestTask("surplus-node2", "elastic", "node2")
	coreNode1 := newScenarioTestTask("core-node1", "elastic", "node1")
	elasticJob := podgroup_info.NewPodGroupInfo("n1/elastic", surplusNode2, coreNode1)
	session := &framework.Session{
		ClusterInfo: &api.ClusterInfo{PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
			"n1/elastic": elasticJob,
		}},
	}
	bns := NewByNodeScenario(session, podgroup_info.NewPodGroupInfo("pending"), nil, nil, nil)
	bns.AddPotentialVictimsTasks([]*pod_info.PodInfo{surplusNode2})
	bns.AddPotentialVictimsTasks([]*pod_info.PodInfo{coreNode1})

	got := victimNames(bns.VictimsTasksFromNodes([]string{"node1"}))
	want := map[string]bool{"core-node1": true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestByNodeScenario_VictimsTasksFromNodes_OptionalSubGroupStaysNodeLocal(t *testing.T) {
	root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	root.SetMinSubGroup(ptr.To(int32(1)))
	root.AddPodSet(subgroup_info.NewPodSet("a", 1, nil))
	b := subgroup_info.NewSubGroupSet("b", nil)
	b.SetMinSubGroup(ptr.To(int32(0)))
	b.AddPodSet(subgroup_info.NewPodSet("b1", 1, nil))
	b.AddPodSet(subgroup_info.NewPodSet("b2", 1, nil))
	root.AddSubGroup(b)
	job := podgroup_info.NewPodGroupInfo("n1/hier")
	job.RootSubGroupSet = root
	job.PodSets = root.GetDescendantPodSets()

	newTask := func(name, subGroup, node string) *pod_info.PodInfo {
		task := newScenarioTestTask(name, "hier", node)
		task.SubGroupName = subGroup
		job.AddTaskInfo(task)
		return task
	}
	newTask("a-node3", "a", "node3")
	b1Node2 := newTask("b1-node2", "b1", "node2")
	b2Node1 := newTask("b2-node1", "b2", "node1")

	session := &framework.Session{
		ClusterInfo: &api.ClusterInfo{PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
			"n1/hier": job,
		}},
	}
	bns := NewByNodeScenario(session, podgroup_info.NewPodGroupInfo("pending"), nil, nil, nil)
	bns.AddPotentialVictimsTasks([]*pod_info.PodInfo{b1Node2})
	bns.AddPotentialVictimsTasks([]*pod_info.PodInfo{b2Node1})

	got := victimNames(bns.VictimsTasksFromNodes([]string{"node1"}))
	want := map[string]bool{"b2-node1": true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestByNodeScenario_VictimsTasksFromNodes_RecordedSurplusNotReturnedAgain(t *testing.T) {
	surplusNode2 := newScenarioTestTask("surplus-node2", "elastic", "node2")
	coreNode1a := newScenarioTestTask("core-node1-a", "elastic", "node1")
	coreNode1b := newScenarioTestTask("core-node1-b", "elastic", "node1")
	elasticJob := podgroup_info.NewPodGroupInfo("n1/elastic", surplusNode2, coreNode1a, coreNode1b)
	elasticJob.GetAllPodSets()[podgroup_info.DefaultSubGroup].SetMinAvailable(2)
	session := &framework.Session{
		ClusterInfo: &api.ClusterInfo{PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
			"n1/elastic": elasticJob,
		}},
	}
	recorded := elasticJob.CloneWithTasks([]*pod_info.PodInfo{surplusNode2})
	bns := NewByNodeScenario(session, podgroup_info.NewPodGroupInfo("pending"), nil, nil,
		[]*podgroup_info.PodGroupInfo{recorded})
	bns.AddPotentialVictimsTasks([]*pod_info.PodInfo{coreNode1a, coreNode1b})

	got := victimNames(bns.VictimsTasksFromNodes([]string{"node1"}))
	want := map[string]bool{"core-node1-a": true, "core-node1-b": true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestByNodeScenario_VictimsTasksFromNodes_RecordedOnNodeNotReturnedAgain(t *testing.T) {
	recordedNode1 := newScenarioTestTask("recorded-node1", "elastic", "node1")
	potentialNode1 := newScenarioTestTask("potential-node1", "elastic", "node1")
	elasticJob := podgroup_info.NewPodGroupInfo("n1/elastic", recordedNode1, potentialNode1)
	session := &framework.Session{
		ClusterInfo: &api.ClusterInfo{PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
			"n1/elastic": elasticJob,
		}},
	}
	recorded := elasticJob.CloneWithTasks([]*pod_info.PodInfo{recordedNode1})
	bns := NewByNodeScenario(session, podgroup_info.NewPodGroupInfo("pending"), nil, nil,
		[]*podgroup_info.PodGroupInfo{recorded})
	bns.AddPotentialVictimsTasks([]*pod_info.PodInfo{potentialNode1})

	got := victimNames(bns.VictimsTasksFromNodes([]string{"node1"}))
	want := map[string]bool{"potential-node1": true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
