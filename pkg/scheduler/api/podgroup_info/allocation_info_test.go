// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package podgroup_info

import (
	"fmt"
	"testing"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/scheduler_util"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func simpleTask(name string, subGroupName string, status pod_status.PodStatus) *pod_info.PodInfo {
	pod := common_info.BuildPod("test-namespace", name, "", v1.PodPending,
		common_info.BuildResourceList("1", "1G"),
		nil, nil, nil,
	)
	info := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap())
	info.Status = status
	info.SubGroupName = subGroupName
	return info
}

func tasksOrderFn(l, r interface{}) bool {
	lTask := l.(*pod_info.PodInfo)
	rTask := r.(*pod_info.PodInfo)
	return lTask.UID < rTask.UID
}

func subGroupOrderFn(l, r interface{}) bool {
	lSubGroup := l.(*subgroup_info.PodSet)
	rSubGroup := r.(*subgroup_info.PodSet)
	return lSubGroup.GetName() < rSubGroup.GetName()
}

func Test_HasTasksToAllocate(t *testing.T) {
	pg := NewPodGroupInfo("pg1")
	if HasTasksToAllocate(pg, RealTaskAllocation) {
		t.Error("expected false with zero tasks")
	}
	// Add one pending that ShouldAllocate
	task := simpleTask("p1", "", pod_status.Pending)
	pg.AddTaskInfo(task)
	if !HasTasksToAllocate(pg, RealTaskAllocation) {
		t.Error("expected true with allocatable task")
	}
	// Now set the status so ShouldAllocate returns false
	task.Status = pod_status.Succeeded
	if HasTasksToAllocate(pg, RealTaskAllocation) {
		t.Error("expected false with non-allocatable status")
	}
}

func Test_GetTasksToAllocate(t *testing.T) {
	type testCase struct {
		name          string
		subGroupTasks map[string][]*pod_info.PodInfo
		minAvailMap   map[string]int32
		wantTasks     []string
		wantNumTasks  int
	}
	tests := []testCase{
		{
			name: "single pending task",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"subGroup1": {
					simpleTask("task1", "subGroup1", pod_status.Pending),
				},
			},
			minAvailMap:  map[string]int32{"subGroup1": 1},
			wantTasks:    []string{"task1"},
			wantNumTasks: 1,
		},
		{
			name: "multiple pending tasks",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"subGroup2": {
					simpleTask("task1", "subGroup2", pod_status.Pending),
					simpleTask("task2", "subGroup2", pod_status.Pending),
				},
			},
			minAvailMap:  map[string]int32{"subGroup2": 2},
			wantTasks:    []string{"task1", "task2"},
			wantNumTasks: 2,
		},
		{
			name: "pending tasks below minAvailable",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"subGroup2": {
					simpleTask("task1", "subGroup2", pod_status.Pending),
				},
			},
			minAvailMap:  map[string]int32{"subGroup2": 2},
			wantTasks:    []string{},
			wantNumTasks: 0,
		},
		{
			name: "three pending tasks below minAvailable four",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"subGroup4": {
					simpleTask("task1", "subGroup4", pod_status.Pending),
					simpleTask("task2", "subGroup4", pod_status.Pending),
					simpleTask("task3", "subGroup4", pod_status.Pending),
				},
			},
			minAvailMap:  map[string]int32{"subGroup4": 4},
			wantTasks:    []string{},
			wantNumTasks: 0,
		},
		{
			name: "pending tasks below remaining minAvailable",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"subGroup4": {
					simpleTask("task1", "subGroup4", pod_status.Allocated),
					simpleTask("task2", "subGroup4", pod_status.Allocated),
					simpleTask("task3", "subGroup4", pod_status.Pending),
				},
			},
			minAvailMap:  map[string]int32{"subGroup4": 4},
			wantTasks:    []string{},
			wantNumTasks: 0,
		},
		{
			name: "one pending task completes minAvailable",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"subGroup4": {
					simpleTask("task1", "subGroup4", pod_status.Running),
					simpleTask("task2", "subGroup4", pod_status.Running),
					simpleTask("task3", "subGroup4", pod_status.Running),
					simpleTask("task4", "subGroup4", pod_status.Pending),
				},
			},
			minAvailMap:  map[string]int32{"subGroup4": 4},
			wantTasks:    []string{"task4"},
			wantNumTasks: 1,
		},
		{
			name: "one allocated and one pending",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"subGroup3": {
					simpleTask("task1", "subGroup3", pod_status.Allocated),
					simpleTask("task2", "subGroup3", pod_status.Pending),
				},
			},
			minAvailMap:  map[string]int32{"subGroup3": 1},
			wantTasks:    []string{"task2"},
			wantNumTasks: 1,
		},
		{
			name: "pending in multiple subgroups, subGroups below minAvailable",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"subGroup1": {
					simpleTask("task1", "subGroup1", pod_status.Pending),
				},
				"subGroup2": {
					simpleTask("task2", "subGroup2", pod_status.Pending),
				},
			},
			minAvailMap:  map[string]int32{"subGroup1": 1, "subGroup2": 1},
			wantTasks:    []string{"task1", "task2"},
			wantNumTasks: 2,
		},
		{
			name: "no allocatable tasks",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"subGroup4": {
					simpleTask("task1", "subGroup4", pod_status.Allocated),
				},
			},
			minAvailMap:  map[string]int32{"subGroup4": 1},
			wantTasks:    []string{},
			wantNumTasks: 0,
		},
		{
			name: "two subgroups, allocation left only in second",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"subGroup1": {
					simpleTask("task1", "subGroup1", pod_status.Running),
				},
				"subGroup2": {
					simpleTask("task2", "subGroup2", pod_status.Running),
					simpleTask("task3", "subGroup2", pod_status.Pending),
				},
			},
			minAvailMap: map[string]int32{
				"subGroup1": 1,
				"subGroup2": 1,
			},
			wantTasks:    []string{"task3"},
			wantNumTasks: 1,
		},
		{
			name: "three subgroups, last two are not gang satisfied",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"subGroup1": {
					simpleTask("task1", "subGroup1", pod_status.Running),
				},
				"subGroup2": {
					simpleTask("task2", "subGroup2", pod_status.Pending),
				},
				"subGroup3": {
					simpleTask("task3", "subGroup3", pod_status.Pending),
				},
			},
			minAvailMap: map[string]int32{
				"subGroup1": 1,
				"subGroup2": 1,
				"subGroup3": 1,
			},
			wantTasks:    []string{"task2", "task3"},
			wantNumTasks: 2,
		},
		{
			name: "three subgroups, all gang satisfied, allocation left in the last two",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"subGroup1": {
					simpleTask("task1", "subGroup1", pod_status.Running),
				},
				"subGroup2": {
					simpleTask("task2", "subGroup2", pod_status.Running),
					simpleTask("task3", "subGroup2", pod_status.Pending),
				},
				"subGroup3": {
					simpleTask("task4", "subGroup3", pod_status.Running),
					simpleTask("task5", "subGroup3", pod_status.Pending),
				},
			},
			minAvailMap: map[string]int32{
				"subGroup1": 1,
				"subGroup2": 1,
				"subGroup3": 1,
			},
			wantTasks:    []string{"task3"},
			wantNumTasks: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pg := NewPodGroupInfo("pg")
			// Replace the default root so only the test's PodSets are members.
			root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
			pg.RootSubGroupSet = root
			pg.PodSets = make(map[string]*subgroup_info.PodSet)
			for subGroupName, pods := range tt.subGroupTasks {
				ps := subgroup_info.NewPodSet(subGroupName, tt.minAvailMap[subGroupName], nil)
				root.AddPodSet(ps)
				pg.PodSets[subGroupName] = ps
				for _, pod := range pods {
					pg.AddTaskInfo(pod)
				}
			}
			gotTasks := GetTasksToAllocate(pg, subGroupOrderFn, tasksOrderFn, RealTaskAllocation)
			if len(gotTasks) != tt.wantNumTasks {
				t.Errorf("expected %d tasks to allocate, got %d", tt.wantNumTasks, len(gotTasks))
			}
			for i, want := range tt.wantTasks {
				if i < len(gotTasks) && gotTasks[i].Pod.Name != want {
					t.Errorf("at %d: want task name=%q, got=%q", i, want, gotTasks[i].Pod.Name)
				}
			}
		})
	}
}

func Test_GetTasksToAllocate_SkipsUnreadyChildInGangPhase(t *testing.T) {
	pg := NewPodGroupInfo("pg")
	root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	minSubGroup := int32(1)
	root.SetMinSubGroup(&minSubGroup)
	pg.RootSubGroupSet = root
	pg.PodSets = make(map[string]*subgroup_info.PodSet)

	unreadyPodSet := subgroup_info.NewPodSet("a", 2, nil)
	readyPodSet := subgroup_info.NewPodSet("b", 1, nil)
	root.AddPodSet(unreadyPodSet)
	root.AddPodSet(readyPodSet)
	pg.PodSets[unreadyPodSet.GetName()] = unreadyPodSet
	pg.PodSets[readyPodSet.GetName()] = readyPodSet
	pg.AddTaskInfo(simpleTask("task-a", "a", pod_status.Pending))
	pg.AddTaskInfo(simpleTask("task-b", "b", pod_status.Pending))

	tasks := GetTasksToAllocate(pg, subGroupOrderFn, tasksOrderFn, RealTaskAllocation)
	if len(tasks) != 1 || tasks[0].Pod.Name != "task-b" {
		t.Fatalf("GetTasksToAllocate() = %v, want task-b", tasks)
	}
}

// Semi-preemptible jobs grow an elastic subgroup exactly like every other mode: a subgroup below its
// own minMember is completed in one batch or not at all, and only above that floor does it grow one
// pod at a time. Dribbling into a partial gang would hold resources for work that cannot run.
func Test_GetTasksToAllocate_SemiPreemptibleElasticSubGroup(t *testing.T) {
	// Root minSubGroup 1 over leaves "a" and "b", both minMember 3. "a" is always satisfied with no
	// spare pods, so the elastic phase falls through to "b".
	newJob := func(bAllocated, bPending int) *PodGroupInfo {
		pg := NewPodGroupInfo("pg")
		pg.Preemptibility = enginev2alpha2.SemiPreemptible
		root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
		root.SetMinSubGroup(ptr.To(int32(1)))
		pg.RootSubGroupSet = root
		pg.PodSets = make(map[string]*subgroup_info.PodSet)
		for _, name := range []string{"a", "b"} {
			podSet := subgroup_info.NewPodSet(name, 3, nil)
			root.AddPodSet(podSet)
			pg.PodSets[name] = podSet
		}
		for i := 0; i < 3; i++ {
			pg.AddTaskInfo(simpleTask(fmt.Sprintf("a-%d", i), "a", pod_status.Running))
		}
		for i := 0; i < bAllocated; i++ {
			pg.AddTaskInfo(simpleTask(fmt.Sprintf("b-%d", i), "b", pod_status.Running))
		}
		for i := 0; i < bPending; i++ {
			pg.AddTaskInfo(simpleTask(fmt.Sprintf("b-pending-%d", i), "b", pod_status.Pending))
		}
		return pg
	}

	tests := []struct {
		name       string
		bAllocated int
		bPending   int
		wantTasks  int
	}{
		{name: "empty subgroup takes its whole gang at once", bAllocated: 0, bPending: 3, wantTasks: 3},
		{name: "empty subgroup that cannot complete takes nothing", bAllocated: 0, bPending: 2, wantTasks: 0},
		{name: "satisfied subgroup grows one pod at a time", bAllocated: 3, bPending: 2, wantTasks: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tasks := GetTasksToAllocate(newJob(tt.bAllocated, tt.bPending), subGroupOrderFn, tasksOrderFn,
				RealTaskAllocation)
			if len(tasks) != tt.wantTasks {
				t.Fatalf("GetTasksToAllocate() returned %d tasks, want %d", len(tasks), tt.wantTasks)
			}
			for _, task := range tasks {
				if task.SubGroupName != "b" {
					t.Fatalf("GetTasksToAllocate() returned task %q from subgroup %q, want b",
						task.Pod.Name, task.SubGroupName)
				}
			}
		})
	}
}

func Test_GetTasksToAllocate_VictimReallocationBelowMinAvailable(t *testing.T) {
	pg := NewPodGroupInfo("pg")
	pg.GetAllPodSets()[DefaultSubGroup].SetMinAvailable(4)
	for i := 1; i <= 3; i++ {
		task := simpleTask(fmt.Sprintf("task-%d", i), "", pod_status.Releasing)
		task.IsVirtualStatus = true
		pg.AddTaskInfo(task)
	}

	tasks := GetTasksToAllocate(pg, subGroupOrderFn, tasksOrderFn, VictimReallocation)
	if len(tasks) != 3 {
		t.Fatalf("GetTasksToAllocate() returned %d tasks, want 3", len(tasks))
	}
}

func Test_GetTasksToAllocate_PartialModeBelowMinAvailable(t *testing.T) {
	pg := NewPodGroupInfo("pg")
	pg.GetAllPodSets()[DefaultSubGroup].SetMinAvailable(2)
	pg.AddTaskInfo(simpleTask("task-1", "", pod_status.Pending))

	tasks := GetTasksToAllocate(pg, subGroupOrderFn, tasksOrderFn, PartialTaskAllocation)
	if len(tasks) != 1 {
		t.Fatalf("GetTasksToAllocate() returned %d probe tasks, want 1", len(tasks))
	}
}

func Test_GetTasksToAllocate_SimulatedPendingAdmissionRespectsMinAvailable(t *testing.T) {
	pg := NewPodGroupInfo("pg")
	pg.GetAllPodSets()[DefaultSubGroup].SetMinAvailable(2)
	pg.AddTaskInfo(simpleTask("task-1", "", pod_status.Pending))

	tasks := GetTasksToAllocate(pg, subGroupOrderFn, tasksOrderFn, SimulatedTaskAllocation)
	if len(tasks) != 0 {
		t.Fatalf("GetTasksToAllocate() returned %d pending tasks, want 0", len(tasks))
	}
}

func Test_GetTasksToAllocate_SimulatedAdmissionSkipsUnreadyChild(t *testing.T) {
	pg := NewPodGroupInfo("pg")
	root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	root.SetMinSubGroup(ptr.To(int32(1)))
	pg.RootSubGroupSet = root
	pg.PodSets = make(map[string]*subgroup_info.PodSet)

	unreadyPodSet := subgroup_info.NewPodSet("a", 2, nil)
	readyPodSet := subgroup_info.NewPodSet("b", 1, nil)
	root.AddPodSet(unreadyPodSet)
	root.AddPodSet(readyPodSet)
	pg.PodSets = root.GetDescendantPodSets()
	pg.AddTaskInfo(simpleTask("task-a", "a", pod_status.Pending))
	pg.AddTaskInfo(simpleTask("task-b", "b", pod_status.Pending))

	tasks := GetTasksToAllocate(pg, subGroupOrderFn, tasksOrderFn, SimulatedTaskAllocation)
	if len(tasks) != 1 || tasks[0].Name != "task-b" {
		t.Fatalf("GetTasksToAllocate() = %v, want task-b", tasks)
	}
}

func Test_GetTasksToAllocate_CachesByAdmissionSemantics(t *testing.T) {
	pg := NewPodGroupInfo("pg")
	pg.GetAllPodSets()[DefaultSubGroup].SetMinAvailable(4)
	for i := 1; i <= 3; i++ {
		pg.AddTaskInfo(simpleTask(fmt.Sprintf("task-%d", i), "", pod_status.Pending))
	}

	partialTasks := GetTasksToAllocate(pg, subGroupOrderFn, tasksOrderFn, PartialTaskAllocation)
	if len(partialTasks) != 3 {
		t.Fatalf("partial GetTasksToAllocate() returned %d tasks, want 3", len(partialTasks))
	}

	realTasks := GetTasksToAllocate(pg, subGroupOrderFn, tasksOrderFn, RealTaskAllocation)
	if len(realTasks) != 0 {
		t.Fatalf("real GetTasksToAllocate() returned %d tasks after partial lookup, want 0", len(realTasks))
	}

	simulatedTasks := GetTasksToAllocate(pg, subGroupOrderFn, tasksOrderFn, SimulatedTaskAllocation)
	if len(simulatedTasks) != 0 {
		t.Fatalf("simulated GetTasksToAllocate() returned %d tasks after partial lookup, want 0", len(simulatedTasks))
	}

	pg = NewPodGroupInfo("pg-reverse")
	pg.GetAllPodSets()[DefaultSubGroup].SetMinAvailable(1)
	releasingTask := simpleTask("a-releasing", "", pod_status.Releasing)
	releasingTask.IsVirtualStatus = true
	pg.AddTaskInfo(releasingTask)
	pg.AddTaskInfo(simpleTask("b-pending", "", pod_status.Pending))

	realTasks = GetTasksToAllocate(pg, subGroupOrderFn, tasksOrderFn, RealTaskAllocation)
	if len(realTasks) != 1 || realTasks[0].Name != "b-pending" {
		t.Fatalf("real GetTasksToAllocate() = %v, want b-pending", realTasks)
	}

	victimTasks := GetTasksToAllocate(pg, subGroupOrderFn, tasksOrderFn, VictimReallocation)
	if len(victimTasks) != 1 || victimTasks[0].Name != "a-releasing" {
		t.Fatalf("victim GetTasksToAllocate() after real lookup = %v, want a-releasing", victimTasks)
	}
}

func Test_GetTasksToAllocateInitResourceVector_CachesByAdmissionSemantics(t *testing.T) {
	vectorMap := resource_info.NewResourceVectorMap()
	pg := NewPodGroupInfoWithVectorMap("pg", vectorMap)
	pg.GetAllPodSets()[DefaultSubGroup].SetMinAvailable(2)

	task := simpleTask("task-1", "", pod_status.Pending)
	task.ResReqVector = resource_info.NewResourceRequirements(0, 1000, 0).ToVector(vectorMap)
	task.VectorMap = vectorMap
	pg.AddTaskInfo(task)

	partialVector := GetTasksToAllocateInitResourceVector(pg, subGroupOrderFn, tasksOrderFn, PartialTaskAllocation, nil)
	if got := partialVector.Get(resource_info.CPUIndex); got != 1000 {
		t.Fatalf("partial resource vector CPU = %v, want 1000", got)
	}

	realVector := GetTasksToAllocateInitResourceVector(pg, subGroupOrderFn, tasksOrderFn, RealTaskAllocation, nil)
	if got := realVector.Get(resource_info.CPUIndex); got != 0 {
		t.Fatalf("real resource vector CPU after partial lookup = %v, want 0", got)
	}

	simulatedVector := GetTasksToAllocateInitResourceVector(pg, subGroupOrderFn, tasksOrderFn, SimulatedTaskAllocation, nil)
	if got := simulatedVector.Get(resource_info.CPUIndex); got != 0 {
		t.Fatalf("simulated resource vector CPU after partial lookup = %v, want 0", got)
	}
}

func Test_GetTasksToAllocate_MinSubGroupZero(t *testing.T) {
	tests := []struct {
		name          string
		subGroupTasks map[string][]*pod_info.PodInfo
		minAvailMap   map[string]int32
		wantNumTasks  int
	}{
		{
			name: "root minSubGroup=0, all children unsatisfied: gang skipped, elastic returns one child's tasks",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"sgA": {
					simpleTask("taskA1", "sgA", pod_status.Pending),
				},
				"sgB": {
					simpleTask("taskB1", "sgB", pod_status.Pending),
				},
			},
			minAvailMap:  map[string]int32{"sgA": 1, "sgB": 1},
			wantNumTasks: 1,
		},
		{
			name: "root minSubGroup=0, all children satisfied: elastic returns no tasks",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"sgA": {
					simpleTask("taskA1", "sgA", pod_status.Running),
				},
				"sgB": {
					simpleTask("taskB1", "sgB", pod_status.Running),
				},
			},
			minAvailMap:  map[string]int32{"sgA": 1, "sgB": 1},
			wantNumTasks: 0,
		},
		{
			name: "root minSubGroup=0, one satisfied + one with elastic surplus: returns one elastic task",
			subGroupTasks: map[string][]*pod_info.PodInfo{
				"sgA": {
					simpleTask("taskA1", "sgA", pod_status.Running),
				},
				"sgB": {
					simpleTask("taskB1", "sgB", pod_status.Running),
					simpleTask("taskB2", "sgB", pod_status.Pending),
				},
			},
			minAvailMap:  map[string]int32{"sgA": 1, "sgB": 1},
			wantNumTasks: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pg := NewPodGroupInfo("pg")
			root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
			min := int32(0)
			root.SetMinSubGroup(&min)
			pg.RootSubGroupSet = root
			pg.PodSets = make(map[string]*subgroup_info.PodSet)
			for subGroupName, pods := range tt.subGroupTasks {
				ps := subgroup_info.NewPodSet(subGroupName, tt.minAvailMap[subGroupName], nil)
				root.AddPodSet(ps)
				pg.PodSets[subGroupName] = ps
				for _, pod := range pods {
					pg.AddTaskInfo(pod)
				}
			}
			gotTasks := GetTasksToAllocate(pg, subGroupOrderFn, tasksOrderFn, RealTaskAllocation)
			if len(gotTasks) != tt.wantNumTasks {
				t.Errorf("GetTasksToAllocate len = %d, want %d", len(gotTasks), tt.wantNumTasks)
			}
		})
	}
}

func Test_GetTasksToAllocateRequestedGPUs(t *testing.T) {
	pg := NewPodGroupInfo("test-podgroup")
	pg.GetAllPodSets()[DefaultSubGroup].SetMinAvailable(1)
	task := simpleTask("p1", "", pod_status.Pending)
	// manually set up a fake GpuRequirement that returns 2 for GPUs
	task.GpuRequirement = *resource_info.NewGpuResourceRequirementWithGpus(2, 0)
	pg.AddTaskInfo(task)
	gpus, _ := GetTasksToAllocateRequestedGPUs(pg, subGroupOrderFn, tasksOrderFn, RealTaskAllocation)
	if gpus != 2 {
		t.Errorf("expected gpus=2, got %v", gpus)
	}
}

func Test_GetTasksToAllocateInitResourceVector(t *testing.T) {
	// Nil case
	res := GetTasksToAllocateInitResourceVector(nil, subGroupOrderFn, tasksOrderFn, RealTaskAllocation, nil)
	if res != nil {
		t.Error("nil expected for nil pg")
	}

	vectorMap := resource_info.NewResourceVectorMap()
	pg := NewPodGroupInfoWithVectorMap("ri-vec", vectorMap)
	pg.GetAllPodSets()[DefaultSubGroup].SetMinAvailable(2)

	task1 := simpleTask("p1", "", pod_status.Pending)
	req1 := resource_info.NewResourceRequirements(1, 2000, 4000)
	task1.GpuRequirement = req1.GpuResourceRequirement
	task1.ResReqVector = req1.ToVector(vectorMap)
	task1.VectorMap = vectorMap
	pg.AddTaskInfo(task1)

	task2 := simpleTask("p2", "", pod_status.Pending)
	req2 := resource_info.NewResourceRequirements(2, 3000, 5000)
	task2.GpuRequirement = req2.GpuResourceRequirement
	task2.ResReqVector = req2.ToVector(vectorMap)
	task2.VectorMap = vectorMap
	pg.AddTaskInfo(task2)

	vec := GetTasksToAllocateInitResourceVector(pg, subGroupOrderFn, tasksOrderFn, RealTaskAllocation, nil)
	cpuIdx := resource_info.CPUIndex
	memIdx := resource_info.MemoryIndex
	gpuIdx := resource_info.GPUIndex

	if vec.Get(cpuIdx) != 5000 {
		t.Errorf("want cpu=5000, got %v", vec.Get(cpuIdx))
	}
	if vec.Get(memIdx) != 9000 {
		t.Errorf("want mem=9000, got %v", vec.Get(memIdx))
	}
	if vec.Get(gpuIdx) != 3 {
		t.Errorf("want gpu=3, got %v", vec.Get(gpuIdx))
	}

	// Caching: second call should return same slice
	vec2 := GetTasksToAllocateInitResourceVector(pg, subGroupOrderFn, tasksOrderFn, RealTaskAllocation, nil)
	if len(vec) != len(vec2) {
		t.Fatal("cached vector length mismatch")
	}
	for i := range vec {
		if vec[i] != vec2[i] {
			t.Errorf("cached vector mismatch at index %d: %v != %v", i, vec[i], vec2[i])
		}
	}
}

func Test_getTasksFromQueue(t *testing.T) {
	type testCase struct {
		name        string
		podNames    []string
		maxNumTasks int
		wantTasks   []string
	}
	tests := []testCase{
		{
			name:        "get one from queue with two tasks",
			podNames:    []string{"task1", "task2"},
			maxNumTasks: 1,
			wantTasks:   []string{"task1"},
		},
		{
			name:        "get all from queue (less than maxNumTasks)",
			podNames:    []string{"task1", "task2"},
			maxNumTasks: 5,
			wantTasks:   []string{"task1", "task2"},
		},
		{
			name:        "get all from queue (exact limit)",
			podNames:    []string{"task1", "task2", "task3"},
			maxNumTasks: 3,
			wantTasks:   []string{"task1", "task2", "task3"},
		},
		{
			name:        "get zero from empty queue",
			podNames:    []string{},
			maxNumTasks: 2,
			wantTasks:   nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := scheduler_util.NewPriorityQueue(tasksOrderFn, 10)
			for _, name := range tt.podNames {
				q.Push(simpleTask(name, "", pod_status.Pending))
			}
			tasks := getTasksFromQueue(q, tt.maxNumTasks)
			if len(tasks) != len(tt.wantTasks) {
				t.Errorf("expected %d tasks from queue, got %d", len(tt.wantTasks), len(tasks))
			}
			for i, want := range tt.wantTasks {
				if i < len(tasks) && tasks[i].Pod.Name != want {
					t.Errorf("at %d: want task name=%q, got=%q", i, want, tasks[i].Pod.Name)
				}
			}
		})
	}
}

func Test_getTasksPriorityQueue(t *testing.T) {
	tests := []struct {
		name              string
		tasks             []*pod_info.PodInfo
		isRealAllocation  bool
		wantLen           int
		wantFirstTaskName string
	}{
		{
			name: "one pending task",
			tasks: []*pod_info.PodInfo{
				simpleTask("task1", "subGroup1", pod_status.Pending),
			},
			isRealAllocation:  true,
			wantLen:           1,
			wantFirstTaskName: "task1",
		},
		{
			name: "one allocated and one pending task, only allocatable",
			tasks: []*pod_info.PodInfo{
				simpleTask("task1", "subGroup1", pod_status.Allocated),
				simpleTask("task2", "subGroup1", pod_status.Pending),
			},
			isRealAllocation:  true,
			wantLen:           1,
			wantFirstTaskName: "task2",
		},
		{
			name: "only allocated tasks",
			tasks: []*pod_info.PodInfo{
				simpleTask("task1", "subGroup1", pod_status.Allocated),
				simpleTask("task2", "subGroup1", pod_status.Allocated),
			},
			isRealAllocation: true,
			wantLen:          0,
		},
		{
			name: "releasing and pending tasks",
			tasks: []*pod_info.PodInfo{
				simpleTask("task1", "subGroup1", pod_status.Releasing),
				simpleTask("task2", "subGroup1", pod_status.Pending),
			},
			isRealAllocation:  true,
			wantLen:           1,
			wantFirstTaskName: "task2",
		},
		{
			name: "releasing and pending tasks (virtual allocation)",
			tasks: []*pod_info.PodInfo{
				simpleTask("task1", "subGroup1", pod_status.Releasing),
				simpleTask("task2", "subGroup1", pod_status.Pending),
			},
			isRealAllocation:  false,
			wantLen:           2,
			wantFirstTaskName: "task1",
		},
		{
			name:             "empty queue",
			tasks:            []*pod_info.PodInfo{},
			isRealAllocation: true,
			wantLen:          0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sg := subgroup_info.NewPodSet("subGroup1", 1, nil)
			for _, task := range tt.tasks {
				if task.Status == pod_status.Releasing && !tt.isRealAllocation {
					task.IsVirtualStatus = true
				}
				sg.AssignTask(task)
			}
			tasksQueue := getTasksPriorityQueue(sg, tasksOrderFn, tt.isRealAllocation)
			if tasksQueue.Len() != tt.wantLen {
				t.Errorf("want Len=%d, got %d", tt.wantLen, tasksQueue.Len())
			}
			if tt.wantFirstTaskName != "" && tasksQueue.Len() > 0 {
				val := tasksQueue.Pop().(*pod_info.PodInfo)
				if val.Pod.Name != tt.wantFirstTaskName {
					t.Errorf("first task name want=%q, got=%q", tt.wantFirstTaskName, val.Pod.Name)
				}
			}
		})
	}
}

func Test_getNumTasksToAllocate(t *testing.T) {
	tests := []struct {
		name             string
		minAvailable     int
		taskStatuses     []pod_status.PodStatus
		isRealAllocation bool
		want             int
	}{
		{
			name:             "pending equal to minAvailable",
			minAvailable:     3,
			taskStatuses:     []pod_status.PodStatus{pod_status.Pending, pod_status.Pending, pod_status.Pending},
			isRealAllocation: true,
			want:             3, // needs 3, has 0 allocated
		},
		{
			name:             "allocated equal to minAvailable, plus pending",
			minAvailable:     2,
			taskStatuses:     []pod_status.PodStatus{pod_status.Allocated, pod_status.Allocated, pod_status.Pending},
			isRealAllocation: true,
			want:             1, // can allocate at most 1 when minAvailable is reached
		},
		{
			name:             "allocated above minAvailable, extra allocatable pending",
			minAvailable:     2,
			taskStatuses:     []pod_status.PodStatus{pod_status.Allocated, pod_status.Allocated, pod_status.Allocated, pod_status.Pending},
			isRealAllocation: true,
			want:             1, // at most 1 after minAvailable reached
		},
		{
			name:             "allocated less than minAvailable, rest pending",
			minAvailable:     4,
			taskStatuses:     []pod_status.PodStatus{pod_status.Allocated, pod_status.Allocated, pod_status.Pending, pod_status.Pending},
			isRealAllocation: true,
			want:             2, // need 4 - 2 = 2 more
		},
		{
			name:             "all allocated, at minAvailable",
			minAvailable:     3,
			taskStatuses:     []pod_status.PodStatus{pod_status.Allocated, pod_status.Allocated, pod_status.Allocated},
			isRealAllocation: true,
			want:             0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sg := subgroup_info.NewPodSet("sg", int32(tt.minAvailable), nil)
			for i, status := range tt.taskStatuses {
				task := simpleTask(
					fmt.Sprintf("task-%d", i),
					"sg",
					status,
				)
				if task.Status == pod_status.Releasing && !tt.isRealAllocation {
					task.IsVirtualStatus = true
				}
				sg.AssignTask(task)
			}
			got := getNumTasksToAllocate(sg, tt.isRealAllocation)
			if got != tt.want {
				t.Errorf("getNumTasksToAllocate() = %d, want %d", got, tt.want)
			}
		})
	}
}

// One VictimReallocation step places back at most MaxTasksReallocatedInOneStep of a PodSet's evicted tasks:
// the consolidation search skips the scenarios that evict more, so the bound must match what the step selects.
func Test_MaxTasksReallocatedInOneStep(t *testing.T) {
	tests := []struct {
		name         string
		minAvailable int
		running      int
		evicted      int
		want         int
	}{
		{name: "elastic, one of four evicted", minAvailable: 1, running: 4, evicted: 1, want: 1},
		{name: "elastic, three of four evicted", minAvailable: 1, running: 4, evicted: 3, want: 1},
		{name: "elastic, all evicted", minAvailable: 1, running: 4, evicted: 4, want: 1},
		{name: "gang, all evicted", minAvailable: 4, running: 4, evicted: 4, want: 4},
		{name: "gang, half evicted", minAvailable: 4, running: 4, evicted: 2, want: 2},
		{name: "above minAvailable, evicted to one below it", minAvailable: 2, running: 5, evicted: 4, want: 1},
		{name: "above minAvailable, all evicted", minAvailable: 2, running: 5, evicted: 5, want: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pg := NewPodGroupInfo("pg")
			podSet := pg.GetAllPodSets()[DefaultSubGroup]
			podSet.SetMinAvailable(int32(tt.minAvailable))
			var tasks []*pod_info.PodInfo
			for i := 0; i < tt.running; i++ {
				task := simpleTask(fmt.Sprintf("task-%d", i), "", pod_status.Running)
				pg.AddTaskInfo(task)
				tasks = append(tasks, task)
			}

			if got := MaxTasksReallocatedInOneStep(podSet, tt.evicted); got != tt.want {
				t.Errorf("MaxTasksReallocatedInOneStep() = %d, want %d", got, tt.want)
			}

			for _, task := range tasks[:tt.evicted] {
				task.IsVirtualStatus = true
				if err := pg.UpdateTaskStatus(task, pod_status.Releasing); err != nil {
					t.Fatal(err)
				}
			}
			selected := GetTasksToAllocate(pg, subGroupOrderFn, tasksOrderFn, VictimReallocation)
			if len(selected) != tt.want {
				t.Errorf("a VictimReallocation step selects %d tasks, want %d", len(selected), tt.want)
			}
		})
	}
}

func Test_getNumAllocatableTasks(t *testing.T) {
	tests := []struct {
		name             string
		taskStatuses     []pod_status.PodStatus
		isRealAllocation bool
		want             int
	}{
		{
			name:             "no tasks",
			taskStatuses:     nil,
			isRealAllocation: true,
			want:             0,
		},
		{
			name:             "all pending",
			taskStatuses:     []pod_status.PodStatus{pod_status.Pending, pod_status.Pending},
			isRealAllocation: true,
			want:             2,
		},
		{
			name:             "pending and running",
			taskStatuses:     []pod_status.PodStatus{pod_status.Pending, pod_status.Running},
			isRealAllocation: true,
			want:             1, // assuming only Pending is allocatable
		},
		{
			name:             "pending and releasing - real allocation",
			taskStatuses:     []pod_status.PodStatus{pod_status.Pending, pod_status.Releasing},
			isRealAllocation: true,
			want:             1, // only Pending is allocatable with real allocation
		},
		{
			name:             "pending and releasing - non-real allocation",
			taskStatuses:     []pod_status.PodStatus{pod_status.Pending, pod_status.Releasing},
			isRealAllocation: false,
			want:             2, // assuming both Pending and Releasing are allocatable
		},
		{
			name:             "allocated and succeeded",
			taskStatuses:     []pod_status.PodStatus{pod_status.Allocated, pod_status.Succeeded},
			isRealAllocation: true,
			want:             0,
		},
		{
			name:             "all succeeded",
			taskStatuses:     []pod_status.PodStatus{pod_status.Succeeded, pod_status.Succeeded},
			isRealAllocation: true,
			want:             0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sg := subgroup_info.NewPodSet("test-subgroup", 1, nil)
			for i, status := range tt.taskStatuses {
				p := simpleTask(
					fmt.Sprintf("test-task-%d", i),
					"test-subgroup",
					status,
				)
				p.Pod.UID = types.UID(fmt.Sprintf("test-pod-%d", i))
				if p.Status == pod_status.Releasing && !tt.isRealAllocation {
					p.IsVirtualStatus = true
				}
				sg.AssignTask(p)
			}
			got := getNumAllocatableTasks(sg, tt.isRealAllocation)
			if got != tt.want {
				t.Errorf("getNumAllocatableTasks() = %d, want %d", got, tt.want)
			}
		})
	}
}

func Test_getNumOfAllocatedTasks(t *testing.T) {
	type args struct {
		pods             []*v1.Pod
		overridingStatus []pod_status.PodStatus
	}
	tests := []struct {
		name string
		args args
		want int
	}{
		{
			name: "single pod pending",
			args: args{
				pods: []*v1.Pod{
					common_info.BuildPod("n1", "p1", "", v1.PodPending,
						common_info.BuildResourceList("1000m", "1G"),
						nil, nil, nil),
				},
			},
			want: 0,
		},
		{
			name: "single pod running",
			args: args{
				pods: []*v1.Pod{
					common_info.BuildPod("n1", "p1", "", v1.PodRunning,
						common_info.BuildResourceList("1000m", "1G"),
						nil, nil, nil),
				},
			},
			want: 1,
		},
		{
			name: "single pod releasing",
			args: args{
				pods: []*v1.Pod{
					common_info.BuildPod("n1", "p1", "", v1.PodFailed,
						common_info.BuildResourceList("1000m", "1G"),
						nil, nil, nil),
				},
				overridingStatus: []pod_status.PodStatus{pod_status.Releasing},
			},
			want: 0,
		},
		{
			name: "two pods running",
			args: args{
				pods: []*v1.Pod{
					common_info.BuildPod("n1", "p1", "", v1.PodRunning,
						common_info.BuildResourceList("1000m", "1G"),
						nil, nil, nil),
					common_info.BuildPod("n1", "p2", "", v1.PodRunning,
						common_info.BuildResourceList("1000m", "1G"),
						nil, nil, nil),
				},
			},
			want: 2,
		},
		{
			name: "one pending one running",
			args: args{
				pods: []*v1.Pod{
					common_info.BuildPod("n1", "p1", "", v1.PodPending,
						common_info.BuildResourceList("1000m", "1G"),
						nil, nil, nil),
					common_info.BuildPod("n1", "p2", "", v1.PodRunning,
						common_info.BuildResourceList("1000m", "1G"),
						nil, nil, nil),
				},
			},
			want: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pg := NewPodGroupInfo("u1")
			for i, pod := range tt.args.pods {
				pi := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap())
				pg.AddTaskInfo(pi)

				if tt.args.overridingStatus != nil {
					pi.Status = tt.args.overridingStatus[i]
				}
			}

			if got := pg.GetActiveAllocatedTasksCount(); got != tt.want {
				t.Errorf("getNumOfAllocatedTasks() = %v, want %v", got, tt.want)
			}
		})
	}
}
