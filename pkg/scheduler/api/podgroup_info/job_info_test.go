/*
Copyright 2017 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package podgroup_info

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/safe_to_disrupt"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/topology_info"
	commonconstants "github.com/kai-scheduler/api/constants"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func jobInfoEqual(l, r *PodGroupInfo) bool {
	// Create shallow copies to avoid modifying the original objects
	lCopy := *l
	rCopy := *r

	// Ignore vector fields for comparison (they're tested separately)
	lCopy.AllocatedVector = nil
	rCopy.AllocatedVector = nil
	lCopy.VectorMap = nil
	rCopy.VectorMap = nil
	lCopy.InvalidSubGroupTasks = nil
	rCopy.InvalidSubGroupTasks = nil

	if !reflect.DeepEqual(lCopy, rCopy) {
		return false
	}

	return true
}

func TestAddTaskInfo(t *testing.T) {
	// case1
	case01_uid := common_info.PodGroupID("uid")
	case01_ns := "c1"
	case01_owner := common_info.BuildOwnerReference("uid")

	podAnnotations := map[string]string{
		pod_info.ReceivedResourceTypeAnnotationName: string(pod_info.ReceivedTypeRegular),
		commonconstants.PodGroupAnnotationForPod:    common_info.FakePogGroupId,
	}
	vectorMap := resource_info.BuildResourceVectorMap([]v1.ResourceList{common_info.BuildResourceList("1000m", "1G")})
	case01_pod1 := common_info.BuildPod(case01_ns, "p1", "", v1.PodPending, common_info.BuildResourceList("1000m", "1G"), []metav1.OwnerReference{case01_owner}, make(map[string]string), podAnnotations)
	case01_task1 := pod_info.NewTaskInfo(case01_pod1, vectorMap)
	case01_pod2 := common_info.BuildPod(case01_ns, "p2", "n1", v1.PodRunning, common_info.BuildResourceList("2000m", "2G"), []metav1.OwnerReference{case01_owner}, make(map[string]string), podAnnotations)
	case01_task2 := pod_info.NewTaskInfo(case01_pod2, vectorMap)
	case01_pod3 := common_info.BuildPod(case01_ns, "p3", "n1", v1.PodPending, common_info.BuildResourceList("1000m", "1G"), []metav1.OwnerReference{case01_owner}, make(map[string]string), podAnnotations)
	case01_task3 := pod_info.NewTaskInfo(case01_pod3, vectorMap)
	case01_pod4 := common_info.BuildPod(case01_ns, "p4", "n1", v1.PodPending, common_info.BuildResourceList("1000m", "1G"), []metav1.OwnerReference{case01_owner}, make(map[string]string), podAnnotations)
	case01_task4 := pod_info.NewTaskInfo(case01_pod4, vectorMap)

	subGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	defaultSubGroup := subgroup_info.NewPodSet(DefaultSubGroup, 1, nil).WithPodInfos(pod_info.PodsMap{
		case01_task1.UID: case01_task1,
		case01_task2.UID: case01_task2,
		case01_task3.UID: case01_task3,
		case01_task4.UID: case01_task4,
	})
	subGroupSet.AddPodSet(defaultSubGroup)

	tests := []struct {
		name     string
		uid      common_info.PodGroupID
		pods     []*v1.Pod
		expected *PodGroupInfo
	}{
		{
			name: "add 1 pending owner pod, 1 running owner pod",
			uid:  case01_uid,
			pods: []*v1.Pod{case01_pod1, case01_pod2, case01_pod3, case01_pod4},
			expected: &PodGroupInfo{
				UID:             case01_uid,
				RootSubGroupSet: subGroupSet,
				PodSets:         map[string]*subgroup_info.PodSet{DefaultSubGroup: defaultSubGroup},
				PodStatusIndex: map[pod_status.PodStatus]pod_info.PodsMap{
					pod_status.Running: {
						case01_task2.UID: case01_task2,
					},
					pod_status.Pending: {
						case01_task1.UID: case01_task1,
					},
					pod_status.Bound: {
						case01_task3.UID: case01_task3,
						case01_task4.UID: case01_task4,
					},
				},
				activeAllocatedCount: ptr.To(3),
				hasRunningPod:        ptr.To(true),
				JobFitErrors:         make([]common_info.JobFitError, 0),
				TasksFitErrors:       map[common_info.PodID]*common_info.TasksFitErrors{},
			},
		},
	}

	for i, test := range tests {
		ps := NewPodGroupInfo(test.uid)

		for _, pod := range test.pods {
			pi := pod_info.NewTaskInfo(pod, vectorMap)
			ps.AddTaskInfo(pi)
		}

		if !jobInfoEqual(ps, test.expected) {
			t.Errorf("podset info %d: \n expected: %v, \n got: %v \n",
				i, test.expected, ps)
		}
	}
}

func TestAddTaskInfoTracksInvalidSubGroupTask(t *testing.T) {
	vectorMap := resource_info.BuildResourceVectorMap([]v1.ResourceList{common_info.BuildResourceList("1000m", "1G")})
	pod := common_info.BuildPod(
		"ns-1",
		"pod-1",
		"",
		v1.PodPending,
		common_info.BuildResourceList("1000m", "1G"),
		nil,
		map[string]string{commonconstants.SubGroupLabelKey: "missing-subgroup"},
		map[string]string{
			commonconstants.PodGroupAnnotationForPod: "group-1",
		},
	)
	task := pod_info.NewTaskInfo(pod, vectorMap)

	info := NewPodGroupInfoWithVectorMap("group-1", vectorMap)
	info.SetPodGroup(&enginev2alpha2.PodGroup{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "group-1",
			Namespace: "ns-1",
		},
		Spec: enginev2alpha2.PodGroupSpec{
			Queue: "queue-1",
			SubGroups: []enginev2alpha2.SubGroup{
				{
					Name:      "valid-subgroup",
					MinMember: ptr.To(int32(1)),
				},
			},
		},
	})

	info.AddTaskInfo(task)

	assert.Empty(t, info.GetAllPodsMap())
	assert.Len(t, info.GetInvalidSubGroupTasks(), 1)
	assert.Equal(t, task, info.GetInvalidSubGroupTasks()[task.UID])
	assert.Contains(t, info.TasksFitErrors[task.UID].Error(), `missing-subgroup`)
}

func TestSetPodGroupMinMember(t *testing.T) {
	tests := []struct {
		name             string
		minMember        *int32
		expectedMinAvail int32
	}{
		{"nil minMember defaults to 1", nil, 1},
		{"zero minMember is honored", ptr.To(int32(0)), 0},
		{"positive minMember is honored", ptr.To(int32(3)), 3},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			info := NewPodGroupInfo("group-1")
			info.SetPodGroup(&enginev2alpha2.PodGroup{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "group-1",
					Namespace: "ns-1",
				},
				Spec: enginev2alpha2.PodGroupSpec{
					Queue:     "queue-1",
					MinMember: test.minMember,
				},
			})

			assert.Equal(t, test.expectedMinAvail, info.PodSets[DefaultSubGroup].GetMinAvailable())
		})
	}
}

func TestDeleteTaskInfo(t *testing.T) {
	// case1
	case01_uid := common_info.PodGroupID("owner1")
	case01_ns := "c1"
	runningPodAnnotations := map[string]string{pod_info.ReceivedResourceTypeAnnotationName: string(pod_info.ReceivedTypeRegular)}
	pendingPodAnnotations := make(map[string]string)
	deleteVectorMap := resource_info.BuildResourceVectorMap([]v1.ResourceList{common_info.BuildResourceList("1000m", "1G")})

	case01_owner := common_info.BuildOwnerReference(string(case01_uid))
	case01_pod1 := common_info.BuildPod(case01_ns, "p1", "", v1.PodPending, common_info.BuildResourceList("1000m", "1G"), []metav1.OwnerReference{case01_owner}, make(map[string]string), pendingPodAnnotations)
	case01_task1 := pod_info.NewTaskInfo(case01_pod1, deleteVectorMap)
	case01_pod2 := common_info.BuildPod(case01_ns, "p2", "n1", v1.PodRunning, common_info.BuildResourceList("2000m", "2G"), []metav1.OwnerReference{case01_owner}, make(map[string]string), runningPodAnnotations)
	case01_task2 := pod_info.NewTaskInfo(case01_pod2, deleteVectorMap)
	case01_pod3 := common_info.BuildPod(case01_ns, "p3", "n1", v1.PodRunning, common_info.BuildResourceList("3000m", "3G"), []metav1.OwnerReference{case01_owner}, make(map[string]string), runningPodAnnotations)
	case01_task3 := pod_info.NewTaskInfo(case01_pod3, deleteVectorMap)
	// case2
	case02_uid := common_info.PodGroupID("owner2")
	case02_ns := "c2"

	case02_owner := common_info.BuildOwnerReference(string(case02_uid))
	case02_pod1 := common_info.BuildPod(case02_ns, "p1", "", v1.PodPending, common_info.BuildResourceList("1000m", "1G"), []metav1.OwnerReference{case02_owner}, make(map[string]string), pendingPodAnnotations)
	case02_task1 := pod_info.NewTaskInfo(case02_pod1, deleteVectorMap)
	case02_pod2 := common_info.BuildPod(case02_ns, "p2", "n1", v1.PodPending, common_info.BuildResourceList("2000m", "2G"), []metav1.OwnerReference{case02_owner}, make(map[string]string), pendingPodAnnotations)
	case02_task2 := pod_info.NewTaskInfo(case02_pod2, deleteVectorMap)
	case02_pod3 := common_info.BuildPod(case02_ns, "p3", "n1", v1.PodRunning, common_info.BuildResourceList("3000m", "3G"), []metav1.OwnerReference{case02_owner}, make(map[string]string), runningPodAnnotations)
	case02_task3 := pod_info.NewTaskInfo(case02_pod3, deleteVectorMap)

	tests := []struct {
		name     string
		uid      common_info.PodGroupID
		pods     []*v1.Pod
		rmPods   []*v1.Pod
		expected *PodGroupInfo
	}{
		{
			name:   "add 1 pending owner pod, 2 running owner pod, remove 1 running owner pod",
			uid:    case01_uid,
			pods:   []*v1.Pod{case01_pod1, case01_pod2, case01_pod3},
			rmPods: []*v1.Pod{case01_pod2},
			expected: func() *PodGroupInfo {
				subGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
				defaultSubGroup := subgroup_info.NewPodSet(DefaultSubGroup, 1, nil).
					WithPodInfos(pod_info.PodsMap{
						case01_task1.UID: case01_task1,
						case01_task2.UID: case01_task2,
						case01_task3.UID: case01_task3,
					})
				subGroupSet.AddPodSet(defaultSubGroup)

				return &PodGroupInfo{
					UID:             case01_uid,
					RootSubGroupSet: subGroupSet,
					PodSets:         map[string]*subgroup_info.PodSet{DefaultSubGroup: defaultSubGroup},
					PodStatusIndex: map[pod_status.PodStatus]pod_info.PodsMap{
						pod_status.Pending: {case01_task1.UID: case01_task1},
						pod_status.Running: {case01_task3.UID: case01_task3},
					},
					activeAllocatedCount: ptr.To(1),
					hasRunningPod:        ptr.To(true),
					JobFitErrors:         make([]common_info.JobFitError, 0),
					TasksFitErrors:       map[common_info.PodID]*common_info.TasksFitErrors{},
				}
			}(),
		},
		{
			name:   "add 2 pending owner pod, 1 running owner pod, remove 1 pending owner pod",
			uid:    case02_uid,
			pods:   []*v1.Pod{case02_pod1, case02_pod2, case02_pod3},
			rmPods: []*v1.Pod{case02_pod2},
			expected: func() *PodGroupInfo {
				subGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
				defaultSubGroup := subgroup_info.NewPodSet(DefaultSubGroup, 1, nil).
					WithPodInfos(pod_info.PodsMap{
						case02_task1.UID: case02_task1,
						case02_task2.UID: case02_task2,
						case02_task3.UID: case02_task3,
					})
				subGroupSet.AddPodSet(defaultSubGroup)

				return &PodGroupInfo{
					UID:             case02_uid,
					RootSubGroupSet: subGroupSet,
					PodSets:         map[string]*subgroup_info.PodSet{DefaultSubGroup: defaultSubGroup},
					PodStatusIndex: map[pod_status.PodStatus]pod_info.PodsMap{
						pod_status.Pending: {
							case02_task1.UID: case02_task1,
						},
						pod_status.Running: {
							case02_task3.UID: case02_task3,
						},
					},
					activeAllocatedCount: ptr.To(1),
					hasRunningPod:        ptr.To(true),
					JobFitErrors:         make([]common_info.JobFitError, 0),
					TasksFitErrors:       map[common_info.PodID]*common_info.TasksFitErrors{},
				}
			}(),
		},
	}

	for i, test := range tests {
		ps := NewPodGroupInfo(test.uid)

		for _, pod := range test.pods {
			pi := pod_info.NewTaskInfo(pod, deleteVectorMap)
			ps.AddTaskInfo(pi)
		}

		for _, pod := range test.rmPods {
			pi := pod_info.NewTaskInfo(pod, deleteVectorMap)
			//nolint:golint,errcheck
			ps.resetTaskState(pi)
		}

		if !jobInfoEqual(ps, test.expected) {
			t.Errorf("podset info %d: \n expected: %v, \n got: %v \n",
				i, test.expected, ps)
		}
	}
}

func TestPodGroupInfo_GetNumAliveTasks(t *testing.T) {
	tests := []struct {
		name     string
		job      *PodGroupInfo
		expected int
	}{
		{
			name:     "job without tasks",
			job:      NewPodGroupInfo("123"),
			expected: 0,
		},
		{
			name: "job with single pending task",
			job: NewPodGroupInfo("123",
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "111",
							Name:      "task1",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						}}, resource_info.NewResourceVectorMap())),
			expected: 1,
		},
		{
			name: "job with single completed task",
			job: NewPodGroupInfo("123",
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "111",
							Name:      "task1",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodSucceeded,
						}}, resource_info.NewResourceVectorMap())),
			expected: 0,
		},
		{
			name: "job with multiple tasks",
			job: NewPodGroupInfo("123",
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "111",
							Name:      "task1",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						}}, resource_info.NewResourceVectorMap()),
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "222",
							Name:      "task2",
							Namespace: "ns2",
						},
						Status: v1.PodStatus{
							Phase: v1.PodRunning,
						}}, resource_info.NewResourceVectorMap()),
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "333",
							Name:      "task3",
							Namespace: "ns3",
						},
						Status: v1.PodStatus{
							Phase: v1.PodFailed,
						}}, resource_info.NewResourceVectorMap()),
			),
			expected: 2,
		},
		{
			name: "job with multiple tasks, some gated",
			job: NewPodGroupInfo("123",
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "111",
							Name:      "task1",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						}}, resource_info.NewResourceVectorMap()),
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "222",
							Name:      "task2",
							Namespace: "ns2",
						},
						Status: v1.PodStatus{
							Phase: v1.PodRunning,
						}}, resource_info.NewResourceVectorMap()),
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "333",
							Name:      "task3",
							Namespace: "ns3",
						},
						Status: v1.PodStatus{
							Phase: v1.PodFailed,
						}}, resource_info.NewResourceVectorMap()),
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "444",
							Name:      "task4",
							Namespace: "ns4",
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						},
						Spec: v1.PodSpec{
							SchedulingGates: []v1.PodSchedulingGate{
								{
									Name: "gated",
								},
							},
						},
					}, resource_info.NewResourceVectorMap()),
			),
			expected: 3,
		},
	}

	for _, test := range tests {
		result := test.job.GetNumAliveTasks()
		if test.expected != result {
			t.Errorf("GetNumAliveTasks failed. test '%s'. expected: %v, actual: %v",
				test.name, test.expected, result)
		}
	}
}

func newPodGroupInfoWithRootPodSets(podsets ...*subgroup_info.PodSet) *PodGroupInfo {
	root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	for _, podset := range podsets {
		root.AddPodSet(podset)
	}
	return &PodGroupInfo{
		UID:             "test-pg",
		RootSubGroupSet: root,
		PodSets:         root.GetDescendantPodSets(),
	}
}

func TestPodGroupInfo_IsReadyForScheduling(t *testing.T) {
	tests := []struct {
		name         string
		job          *PodGroupInfo
		minAvailable *int32
		expected     bool
	}{
		{
			name: "job with pending task",
			job: NewPodGroupInfo("test-pg",
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "111",
							Name:      "task1",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						}}, resource_info.NewResourceVectorMap())),
			minAvailable: ptr.To(int32(1)),
			expected:     true,
		},
		{
			name: "job with gated task",
			job: NewPodGroupInfo("test-pg",
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "111",
							Name:      "task1",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						},
						Spec: v1.PodSpec{
							SchedulingGates: []v1.PodSchedulingGate{
								{
									Name: "gated",
								},
							},
						},
					},
					resource_info.NewResourceVectorMap(),
				),
			),
			minAvailable: ptr.To(int32(1)),
			expected:     false,
		},
		{
			name: "job with pending task, minAvailable 2",
			job: NewPodGroupInfo("test-pg",
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "111",
							Name:      "task1",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						}}, resource_info.NewResourceVectorMap())),
			minAvailable: ptr.To(int32(2)),
			expected:     false,
		},
		{
			name: "job with pending & gated tasks",
			job: NewPodGroupInfo("test-pg",
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "111",
							Name:      "task1",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						}},
					resource_info.NewResourceVectorMap(),
				),
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "222",
							Name:      "task2",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						}},
					resource_info.NewResourceVectorMap(),
				),
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "333",
							Name:      "task3",
							Namespace: "ns1",
						},
						Spec: v1.PodSpec{
							SchedulingGates: []v1.PodSchedulingGate{
								{
									Name: "gated",
								},
							},
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						}},
					resource_info.NewResourceVectorMap(),
				),
			),
			minAvailable: ptr.To(int32(2)),
			expected:     true,
		},
		{
			name: "job with pending & gated tasks",
			job: NewPodGroupInfo("test-pg",
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "111",
							Name:      "task1",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						}},
					resource_info.NewResourceVectorMap(),
				),
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "222",
							Name:      "task2",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						}},
					resource_info.NewResourceVectorMap(),
				),
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "333",
							Name:      "task3",
							Namespace: "ns1",
						},
						Spec: v1.PodSpec{
							SchedulingGates: []v1.PodSchedulingGate{
								{
									Name: "gated",
								},
							},
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						}},
					resource_info.NewResourceVectorMap(),
				),
			),
			minAvailable: ptr.To(int32(3)),
			expected:     false,
		},
		{
			name: "job with subgroups - all ready",
			job: newPodGroupInfoWithRootPodSets(
				subgroup_info.NewPodSet("sb-1", 2, nil).
					WithPodInfos(pod_info.PodsMap{
						"111": pod_info.NewTaskInfo(
							&v1.Pod{
								ObjectMeta: metav1.ObjectMeta{
									UID:       "111",
									Name:      "task1",
									Namespace: "ns1",
								},
								Status: v1.PodStatus{
									Phase: v1.PodPending,
								}},
							resource_info.NewResourceVectorMap(),
						),
						"222": pod_info.NewTaskInfo(
							&v1.Pod{
								ObjectMeta: metav1.ObjectMeta{
									UID:       "222",
									Name:      "task2",
									Namespace: "ns1",
								},
								Status: v1.PodStatus{
									Phase: v1.PodPending,
								}},
							resource_info.NewResourceVectorMap(),
						),
					}),
				subgroup_info.NewPodSet("sb-2", 1, nil).
					WithPodInfos(pod_info.PodsMap{
						"333": pod_info.NewTaskInfo(
							&v1.Pod{
								ObjectMeta: metav1.ObjectMeta{
									UID:       "333",
									Name:      "task3",
									Namespace: "ns1",
								},
								Status: v1.PodStatus{
									Phase: v1.PodPending,
								}},
							resource_info.NewResourceVectorMap(),
						),
					}),
			),
			expected: true,
		},
		{
			name: "job with subgroups - some already running",
			job: newPodGroupInfoWithRootPodSets(
				subgroup_info.NewPodSet("sb-1", 2, nil).
					WithPodInfos(pod_info.PodsMap{
						"111": pod_info.NewTaskInfo(
							&v1.Pod{
								ObjectMeta: metav1.ObjectMeta{
									UID:       "111",
									Name:      "task1",
									Namespace: "ns1",
								},
								Status: v1.PodStatus{
									Phase: v1.PodPending,
								}},
							resource_info.NewResourceVectorMap(),
						),
						"222": pod_info.NewTaskInfo(
							&v1.Pod{
								ObjectMeta: metav1.ObjectMeta{
									UID:       "222",
									Name:      "task2",
									Namespace: "ns1",
								},
								Status: v1.PodStatus{
									Phase: v1.PodPending,
								}},
							resource_info.NewResourceVectorMap(),
						),
					}),
				subgroup_info.NewPodSet("sb-2", 1, nil).
					WithPodInfos(pod_info.PodsMap{
						"333": pod_info.NewTaskInfo(
							&v1.Pod{
								ObjectMeta: metav1.ObjectMeta{
									UID:       "333",
									Name:      "task3",
									Namespace: "ns1",
								},
								Status: v1.PodStatus{
									Phase: v1.PodRunning,
								}},
							resource_info.NewResourceVectorMap(),
						),
					}),
			),
			expected: true,
		},
		{
			name: "job with subgroups - more then minAvailable",
			job: newPodGroupInfoWithRootPodSets(
				subgroup_info.NewPodSet("sb-1", 2, nil).
					WithPodInfos(pod_info.PodsMap{
						"111": pod_info.NewTaskInfo(
							&v1.Pod{
								ObjectMeta: metav1.ObjectMeta{
									UID:       "111",
									Name:      "task1",
									Namespace: "ns1",
								},
								Status: v1.PodStatus{
									Phase: v1.PodPending,
								}},
							resource_info.NewResourceVectorMap(),
						),
						"222": pod_info.NewTaskInfo(
							&v1.Pod{
								ObjectMeta: metav1.ObjectMeta{
									UID:       "222",
									Name:      "task2",
									Namespace: "ns1",
								},
								Status: v1.PodStatus{
									Phase: v1.PodPending,
								}},
							resource_info.NewResourceVectorMap(),
						),
						"333": pod_info.NewTaskInfo(
							&v1.Pod{
								ObjectMeta: metav1.ObjectMeta{
									UID:       "333",
									Name:      "task3",
									Namespace: "ns1",
								},
								Status: v1.PodStatus{
									Phase: v1.PodPending,
								}},
							resource_info.NewResourceVectorMap(),
						),
					}),
				subgroup_info.NewPodSet("sb-2", 1, nil).
					WithPodInfos(pod_info.PodsMap{
						"444": pod_info.NewTaskInfo(
							&v1.Pod{
								ObjectMeta: metav1.ObjectMeta{
									UID:       "444",
									Name:      "task4",
									Namespace: "ns1",
								},
								Status: v1.PodStatus{
									Phase: v1.PodPending,
								}},
							resource_info.NewResourceVectorMap(),
						),
					}),
			),
			expected: true,
		},
		{
			name: "job with subgroups - one is not ready",
			job: newPodGroupInfoWithRootPodSets(
				subgroup_info.NewPodSet("sb-1", 2, nil).
					WithPodInfos(pod_info.PodsMap{
						"111": pod_info.NewTaskInfo(
							&v1.Pod{
								ObjectMeta: metav1.ObjectMeta{
									UID:       "111",
									Name:      "task1",
									Namespace: "ns1",
								},
								Status: v1.PodStatus{
									Phase: v1.PodPending,
								}},
							resource_info.NewResourceVectorMap(),
						),
					}),
				subgroup_info.NewPodSet("sb-2", 1, nil).
					WithPodInfos(pod_info.PodsMap{
						"333": pod_info.NewTaskInfo(
							&v1.Pod{
								ObjectMeta: metav1.ObjectMeta{
									UID:       "333",
									Name:      "task3",
									Namespace: "ns1",
								},
								Status: v1.PodStatus{
									Phase: v1.PodPending,
								}},
							resource_info.NewResourceVectorMap(),
						),
					}),
			),
			expected: false,
		},
	}

	for _, test := range tests {
		if test.minAvailable != nil {
			test.job.GetAllPodSets()[DefaultSubGroup].SetMinAvailable(*test.minAvailable)
		}
		result := test.job.IsReadyForScheduling()
		if result != test.expected {
			t.Errorf("IsReadyForScheduling failed. test '%s'. expected: %v, actual: %v",
				test.name, test.expected, result)
		}
	}
}

func TestPodGroupInfo_GetNumPendingTasks(t *testing.T) {
	tests := []struct {
		name     string
		job      *PodGroupInfo
		expected int
	}{
		{
			name:     "job without tasks",
			job:      NewPodGroupInfo("123"),
			expected: 0,
		},
		{
			name: "job with single pending task",
			job: NewPodGroupInfo("123",
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "111",
							Name:      "task1",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						}}, resource_info.NewResourceVectorMap())),
			expected: 1,
		},
		{
			name: "job with single running task",
			job: NewPodGroupInfo("123",
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "111",
							Name:      "task1",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodRunning,
						}}, resource_info.NewResourceVectorMap())),
			expected: 0,
		},
		{
			name: "job with multiple tasks",
			job: NewPodGroupInfo("123",
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "111",
							Name:      "task1",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						}}, resource_info.NewResourceVectorMap()),
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "222",
							Name:      "task2",
							Namespace: "ns2",
						},
						Status: v1.PodStatus{
							Phase: v1.PodRunning,
						}}, resource_info.NewResourceVectorMap()),
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "333",
							Name:      "task3",
							Namespace: "ns3",
						},
						Status: v1.PodStatus{
							Phase: v1.PodFailed,
						}}, resource_info.NewResourceVectorMap()),
			),
			expected: 1,
		},
		{
			name: "job with multiple tasks, some gated",
			job: NewPodGroupInfo("123",
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "111",
							Name:      "task1",
							Namespace: "ns1",
						},
						Status: v1.PodStatus{
							Phase: v1.PodPending,
						}}, resource_info.NewResourceVectorMap()),
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "222",
							Name:      "task2",
							Namespace: "ns2",
						},
						Status: v1.PodStatus{
							Phase: v1.PodRunning,
						}}, resource_info.NewResourceVectorMap()),
				pod_info.NewTaskInfo(
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							UID:       "333",
							Name:      "task3",
							Namespace: "ns3",
						},
						Status: v1.PodStatus{
							Phase: v1.PodFailed,
						},
						Spec: v1.PodSpec{
							SchedulingGates: []v1.PodSchedulingGate{
								{
									Name: "gated",
								},
							},
						},
					}, resource_info.NewResourceVectorMap()),
			),
			expected: 1,
		},
	}

	for _, test := range tests {
		result := test.job.GetNumPendingTasks()
		if test.expected != result {
			t.Errorf("GetNumPendingTasks failed. test '%s'. expected: %v, actual: %v",
				test.name, test.expected, result)
		}
	}
}

func TestPodGroupInfo_GetSchedulingConstraintsSignature(t *testing.T) {
	// Helper function to create a pending pod task
	createPendingTask := func(uid string) *pod_info.PodInfo {
		return pod_info.NewTaskInfo(&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				UID:       "uid-" + types.UID(uid),
				Name:      uid,
				Namespace: "ns",
			},
			Status: v1.PodStatus{Phase: v1.PodPending},
		}, resource_info.NewResourceVectorMap())
	}

	// Helper function to create a running (allocated) pod task
	createRunningTask := func(uid string) *pod_info.PodInfo {
		return pod_info.NewTaskInfo(&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				UID:       "uid-" + types.UID(uid),
				Name:      uid,
				Namespace: "ns",
			},
			Spec:   v1.PodSpec{NodeName: "node-1"},
			Status: v1.PodStatus{Phase: v1.PodRunning},
		}, resource_info.NewResourceVectorMap())
	}

	tests := []struct {
		name        string
		podGroupA   func() *PodGroupInfo
		podGroupB   func() *PodGroupInfo
		expectEqual bool
	}{
		{
			// PodGroup A:              PodGroup B:
			// root [rack]              root [rack]
			//   └─ pod-1 (pending)       └─ pod-1 (pending)
			name: "flat podgroup with same topology constraint - expects equal",
			podGroupA: func() *PodGroupInfo {
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{Topology: "topo", RequiredLevel: "rack"})
				podSet := subgroup_info.NewPodSet(DefaultSubGroup, 1, &topology_info.TopologyConstraintInfo{})
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-1",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			podGroupB: func() *PodGroupInfo {
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{Topology: "topo", RequiredLevel: "rack"})
				podSet := subgroup_info.NewPodSet(DefaultSubGroup, 1, &topology_info.TopologyConstraintInfo{})
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-2",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			expectEqual: true,
		},
		{
			// PodGroup A:              PodGroup B:
			// root [rack]              root [zone] <--- DIFFERENT
			//   └─ pod-1 (pending)       └─ pod-1 (pending)
			name: "flat podgroup with different topology constraint - expects not equal",
			podGroupA: func() *PodGroupInfo {
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{Topology: "topo", RequiredLevel: "rack"})
				podSet := subgroup_info.NewPodSet(DefaultSubGroup, 1, &topology_info.TopologyConstraintInfo{})
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-1",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			podGroupB: func() *PodGroupInfo {
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{Topology: "topo", RequiredLevel: "zone"}) // Different
				podSet := subgroup_info.NewPodSet(DefaultSubGroup, 1, &topology_info.TopologyConstraintInfo{})
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-2",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			expectEqual: false,
		},
		{
			// PodGroup A:                    PodGroup B:
			// root []                        root []
			//   └─ podset-1 [node]             └─ podset-1 [node]
			//        └─ pod-1 (pending)            └─ pod-1 (pending)
			name: "same constraints - expects equal",
			podGroupA: func() *PodGroupInfo {
				topologyConstraint := &topology_info.TopologyConstraintInfo{
					Topology:      "topology",
					RequiredLevel: "node",
				}
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, &topology_info.TopologyConstraintInfo{})
				podSet := subgroup_info.NewPodSet("podset-1", 1, topologyConstraint)
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-1",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			podGroupB: func() *PodGroupInfo {
				topologyConstraint := &topology_info.TopologyConstraintInfo{
					Topology:      "topology",
					RequiredLevel: "node",
				}
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, &topology_info.TopologyConstraintInfo{})
				podSet := subgroup_info.NewPodSet("podset-1", 1, topologyConstraint)
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-2",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			expectEqual: true,
		},
		{
			// PodGroup A:                    PodGroup B:
			// root []                        root []
			//   └─ subgroup-alpha [node]       └─ subgroup-beta [node]
			//        └─ pod-1 (pending)             └─ pod-1 (pending)
			// Names differ, but constraints are identical
			name: "different subgroup names with same constraints - expects equal",
			podGroupA: func() *PodGroupInfo {
				topologyConstraint := &topology_info.TopologyConstraintInfo{
					Topology:      "topology",
					RequiredLevel: "node",
				}
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, &topology_info.TopologyConstraintInfo{})
				podSet := subgroup_info.NewPodSet("subgroup-alpha", 1, topologyConstraint)
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-1",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			podGroupB: func() *PodGroupInfo {
				topologyConstraint := &topology_info.TopologyConstraintInfo{
					Topology:      "topology",
					RequiredLevel: "node",
				}
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, &topology_info.TopologyConstraintInfo{})
				podSet := subgroup_info.NewPodSet("subgroup-beta", 1, topologyConstraint)
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-2",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			expectEqual: true,
		},
		{
			// PodGroup A:                    PodGroup B:
			// root []                        root []
			//   └─ podset-1 [node] <---        └─ podset-1 [rack] <--- DIFFERENT
			//        └─ pod-1 (pending)             └─ pod-1 (pending)
			name: "different bottom PodSet constraints - expects not equal",
			podGroupA: func() *PodGroupInfo {
				topologyConstraint := &topology_info.TopologyConstraintInfo{
					Topology:      "topology",
					RequiredLevel: "node",
				}
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, &topology_info.TopologyConstraintInfo{})
				podSet := subgroup_info.NewPodSet("podset-1", 1, topologyConstraint)
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-1",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			podGroupB: func() *PodGroupInfo {
				topologyConstraint := &topology_info.TopologyConstraintInfo{
					Topology:      "topology",
					RequiredLevel: "rack", // Different from "node"
				}
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, &topology_info.TopologyConstraintInfo{})
				podSet := subgroup_info.NewPodSet("podset-1", 1, topologyConstraint)
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-2",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			expectEqual: false,
		},
		{
			// PodGroup A:                      PodGroup B:
			// root []                          root []
			//   └─ middle [zone] <---            └─ middle [rack] <--- DIFFERENT
			//        └─ podset-1 []                   └─ podset-1 []
			//             └─ pod-1 (pending)               └─ pod-1 (pending)
			name: "different middle SubGroupSet constraints - expects not equal",
			podGroupA: func() *PodGroupInfo {
				// root -> middle -> podset
				middleConstraint := &topology_info.TopologyConstraintInfo{
					Topology:       "topology",
					PreferredLevel: "zone",
				}
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, &topology_info.TopologyConstraintInfo{})
				middleSubGroupSet := subgroup_info.NewSubGroupSet("middle", middleConstraint)
				podSet := subgroup_info.NewPodSet("podset-1", 1, &topology_info.TopologyConstraintInfo{})
				middleSubGroupSet.AddPodSet(podSet)
				rootSubGroupSet.AddSubGroup(middleSubGroupSet)

				pgi := &PodGroupInfo{
					UID:             "pg-1",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			podGroupB: func() *PodGroupInfo {
				// root -> middle -> podset
				middleConstraint := &topology_info.TopologyConstraintInfo{
					Topology:       "topology",
					PreferredLevel: "rack", // Different from "zone"
				}
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, &topology_info.TopologyConstraintInfo{})
				middleSubGroupSet := subgroup_info.NewSubGroupSet("middle", middleConstraint)
				podSet := subgroup_info.NewPodSet("podset-1", 1, &topology_info.TopologyConstraintInfo{})
				middleSubGroupSet.AddPodSet(podSet)
				rootSubGroupSet.AddSubGroup(middleSubGroupSet)

				pgi := &PodGroupInfo{
					UID:             "pg-2",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			expectEqual: false,
		},
		{
			// PodGroup A:                        PodGroup B:
			// root [node] <---                   root [rack] <--- DIFFERENT
			//   └─ middle []                       └─ middle []
			//        └─ podset-1 []                     └─ podset-1 []
			//             └─ pod-1 (pending)                 └─ pod-1 (pending)
			name: "different top SubGroupSet constraints - expects not equal",
			podGroupA: func() *PodGroupInfo {
				// root (with constraint) -> middle -> podset
				rootConstraint := &topology_info.TopologyConstraintInfo{
					Topology:      "topology",
					RequiredLevel: "node",
				}
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, rootConstraint)
				middleSubGroupSet := subgroup_info.NewSubGroupSet("middle", &topology_info.TopologyConstraintInfo{})
				podSet := subgroup_info.NewPodSet("podset-1", 1, &topology_info.TopologyConstraintInfo{})
				middleSubGroupSet.AddPodSet(podSet)
				rootSubGroupSet.AddSubGroup(middleSubGroupSet)

				pgi := &PodGroupInfo{
					UID:             "pg-1",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			podGroupB: func() *PodGroupInfo {
				// root (with different constraint) -> middle -> podset
				rootConstraint := &topology_info.TopologyConstraintInfo{
					Topology:      "topology",
					RequiredLevel: "rack", // Different from "node"
				}
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, rootConstraint)
				middleSubGroupSet := subgroup_info.NewSubGroupSet("middle", &topology_info.TopologyConstraintInfo{})
				podSet := subgroup_info.NewPodSet("podset-1", 1, &topology_info.TopologyConstraintInfo{})
				middleSubGroupSet.AddPodSet(podSet)
				rootSubGroupSet.AddSubGroup(middleSubGroupSet)

				pgi := &PodGroupInfo{
					UID:             "pg-2",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			expectEqual: false,
		},
		{
			// PodGroup A:                      PodGroup B:
			// root []                          root []
			//   └─ podset-1 []                   └─ podset-1 []
			//        ├─ pod-1 (pending)              └─ pod-1 (pending)
			//        └─ pod-2 (pending) <--- EXTRA
			// Extra pending pod affects signature
			name: "extra non-allocated pod - expects not equal",
			podGroupA: func() *PodGroupInfo {
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, &topology_info.TopologyConstraintInfo{})
				podSet := subgroup_info.NewPodSet("podset-1", 1, &topology_info.TopologyConstraintInfo{})
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-1",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				podSet.AssignTask(createPendingTask("pod-2")) // Extra pending pod
				return pgi
			},
			podGroupB: func() *PodGroupInfo {
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, &topology_info.TopologyConstraintInfo{})
				podSet := subgroup_info.NewPodSet("podset-1", 1, &topology_info.TopologyConstraintInfo{})
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-2",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			expectEqual: false,
		},
		{
			// PodGroup A:                        PodGroup B:
			// root []                            root []
			//   └─ podset-1 []                     └─ podset-1 []
			//        ├─ pod-1 (pending)                └─ pod-1 (pending)
			//        └─ pod-2 (running) <--- EXTRA (allocated, ignored in signature)
			// Extra allocated pod does NOT affect signature
			name: "extra allocated pod - expects equal",
			podGroupA: func() *PodGroupInfo {
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, &topology_info.TopologyConstraintInfo{})
				podSet := subgroup_info.NewPodSet("podset-1", 1, &topology_info.TopologyConstraintInfo{})
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-1",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				podSet.AssignTask(createRunningTask("pod-2")) // Extra allocated pod
				return pgi
			},
			podGroupB: func() *PodGroupInfo {
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, &topology_info.TopologyConstraintInfo{})
				podSet := subgroup_info.NewPodSet("podset-1", 1, &topology_info.TopologyConstraintInfo{})
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-2",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			expectEqual: true,
		},
		{
			// PodGroup A:                          PodGroup B:
			// root []                              root []
			//   ├─ podset-1 [rack]                   ├─ podset-1 [rack]
			//   │    └─ pod-1 (pending) <---         │    (empty)
			//   └─ podset-2 [zone]                   └─ podset-2 [zone]
			//        (empty)                              └─ pod-1 (pending) <--- DIFFERENT PODSET
			// Same pod in different PodSets with different topology constraints
			name: "same pod in different podsets - expects not equal",
			podGroupA: func() *PodGroupInfo {
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, &topology_info.TopologyConstraintInfo{})
				podSet1 := subgroup_info.NewPodSet("podset-1", 1,
					&topology_info.TopologyConstraintInfo{Topology: "topo", RequiredLevel: "rack"})
				podSet2 := subgroup_info.NewPodSet("podset-2", 1,
					&topology_info.TopologyConstraintInfo{Topology: "topo", RequiredLevel: "zone"})
				rootSubGroupSet.AddPodSet(podSet1)
				rootSubGroupSet.AddPodSet(podSet2)

				pgi := &PodGroupInfo{
					UID:             "pg-1",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet1.AssignTask(createPendingTask("pod-1")) // Pod in podset-1
				return pgi
			},
			podGroupB: func() *PodGroupInfo {
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, &topology_info.TopologyConstraintInfo{})
				podSet1 := subgroup_info.NewPodSet("podset-1", 1,
					&topology_info.TopologyConstraintInfo{Topology: "topo", RequiredLevel: "rack"})
				podSet2 := subgroup_info.NewPodSet("podset-2", 1,
					&topology_info.TopologyConstraintInfo{Topology: "topo", RequiredLevel: "zone"})
				rootSubGroupSet.AddPodSet(podSet1)
				rootSubGroupSet.AddPodSet(podSet2)

				pgi := &PodGroupInfo{
					UID:             "pg-2",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet2.AssignTask(createPendingTask("pod-1")) // Same pod but in podset-2
				return pgi
			},
			expectEqual: false,
		},
		{
			// PodGroup A:                          PodGroup B:
			// root [rack] <---                     root []
			//   └─ podset-1 []                       └─ podset-1 [rack] <---
			//        └─ pod-1 (pending)                   └─ pod-1 (pending)
			// Same constraint value but at different hierarchy levels
			name: "same topology constraint at different hierarchy levels - expects not equal",
			podGroupA: func() *PodGroupInfo {
				// Constraint at root level, empty at podset level
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{Topology: "topo", RequiredLevel: "rack"})
				podSet := subgroup_info.NewPodSet("podset-1", 1, nil)
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-1",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			podGroupB: func() *PodGroupInfo {
				// Empty at root level, constraint at podset level
				rootSubGroupSet := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
				podSet := subgroup_info.NewPodSet("podset-1", 1,
					&topology_info.TopologyConstraintInfo{Topology: "topo", RequiredLevel: "rack"})
				rootSubGroupSet.AddPodSet(podSet)

				pgi := &PodGroupInfo{
					UID:             "pg-2",
					RootSubGroupSet: rootSubGroupSet,
					PodSets:         rootSubGroupSet.GetDescendantPodSets(),
				}
				podSet.AssignTask(createPendingTask("pod-1"))
				return pgi
			},
			expectEqual: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pgiA := tt.podGroupA()
			pgiB := tt.podGroupB()

			sigA := pgiA.GetSchedulingConstraintsSignature()
			sigB := pgiB.GetSchedulingConstraintsSignature()

			if tt.expectEqual && sigA != sigB {
				t.Errorf("Expected signatures to be equal, but got sigA=%s, sigB=%s", sigA, sigB)
			}
			if !tt.expectEqual && sigA == sigB {
				t.Errorf("Expected signatures to be different, but both are %s", sigA)
			}
		})
	}
}

// addRunningTasks adds count Running pods labelled for subGroup.
func addRunningTasks(pgi *PodGroupInfo, subGroup string, count int) {
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("%s-%d", subGroup, i)
		pgi.AddTaskInfo(pod_info.NewTaskInfo(&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				UID:       types.UID(name),
				Namespace: "ns",
				Name:      name,
				Labels:    map[string]string{commonconstants.SubGroupLabelKey: subGroup},
			},
			Status: v1.PodStatus{Phase: v1.PodRunning},
		}, resource_info.NewResourceVectorMap()))
	}
}

// flatStaleTestJob builds a job of leaf PodSets under a root, deriving PodSets from the tree the way
// setSubGroups does. Assigning PodGroupInfo.PodSets directly leaves the tree behind and produces a
// shape production never creates.
func flatStaleTestJob(minSubGroup *int32, minAvailable int32, running map[string]int) *PodGroupInfo {
	pgi := NewPodGroupInfo("test-podgroup")
	root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
	root.SetMinSubGroup(minSubGroup)
	for name := range running {
		root.AddPodSet(subgroup_info.NewPodSet(name, minAvailable, nil))
	}
	pgi.RootSubGroupSet = root
	pgi.PodSets = root.GetDescendantPodSets()

	for name, count := range running {
		addRunningTasks(pgi, name, count)
	}
	return pgi
}

func TestPodGroupInfo_IsStale(t *testing.T) {
	tests := []struct {
		name     string
		job      *PodGroupInfo
		expected bool
	}{
		{
			name: "empty PodGroupInfo, not stale",
			job: func() *PodGroupInfo {
				pgi := NewPodGroupInfo("test-podgroup")
				pgi.GetAllPodSets()[DefaultSubGroup].SetMinAvailable(1)
				return pgi
			}(),
			expected: false,
		},
		{
			name: "no active used tasks, not stale",
			job: func() *PodGroupInfo {
				pod := &v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						UID:       "1",
						Namespace: "ns",
						Name:      "task1",
					},
					Status: v1.PodStatus{Phase: v1.PodPending},
				}
				task := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap())
				pgi := NewPodGroupInfo("test-podgroup", task)
				pgi.GetAllPodSets()[DefaultSubGroup].SetMinAvailable(1)
				return pgi
			}(),
			expected: false,
		},
		{
			name: "job has succeeded tasks, not stale",
			job: func() *PodGroupInfo {
				pod1 := &v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						UID:       "1",
						Namespace: "ns",
						Name:      "task1",
					},
					Status: v1.PodStatus{Phase: v1.PodSucceeded},
				}
				pod2 := &v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						UID:       "2",
						Namespace: "ns",
						Name:      "task2",
					},
					Status: v1.PodStatus{Phase: v1.PodRunning},
				}
				task1 := pod_info.NewTaskInfo(pod1, resource_info.NewResourceVectorMap())
				task2 := pod_info.NewTaskInfo(pod2, resource_info.NewResourceVectorMap())
				pgi := NewPodGroupInfo("test-podgroup", task1, task2)
				pgi.GetAllPodSets()[DefaultSubGroup].SetMinAvailable(2)
				return pgi
			}(),
			expected: false,
		},
		{
			name: "activeUsedTasks < minAvailable, stale",
			job: func() *PodGroupInfo {
				pod := &v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						UID:       "1",
						Namespace: "ns",
						Name:      "task1",
					},
					Status: v1.PodStatus{Phase: v1.PodRunning},
				}
				task := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap())
				pgi := NewPodGroupInfo("test-podgroup", task)
				pgi.GetAllPodSets()[DefaultSubGroup].SetMinAvailable(2)
				return pgi
			}(),
			expected: true,
		},
		{
			name: "activeUsedTasks >= minAvailable, no subgroups, not stale",
			job: func() *PodGroupInfo {
				pod := &v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						UID:       "1",
						Namespace: "ns",
						Name:      "task1",
					},
					Status: v1.PodStatus{Phase: v1.PodRunning},
				}
				task := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap())
				pgi := NewPodGroupInfo("test-podgroup", task)
				pgi.GetAllPodSets()[DefaultSubGroup].SetMinAvailable(1)
				return pgi
			}(),
			expected: false,
		},
		{
			name: "activeUsedTasks >= minAvailable, subgroups gang NOT satisfied, stale",
			job: func() *PodGroupInfo {
				pgi := NewPodGroupInfo("test-podgroup")
				root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)

				sg1 := subgroup_info.NewPodSet("sg1", 1, nil)
				sg2 := subgroup_info.NewPodSet("sg2", 1, nil)
				root.AddPodSet(sg1)
				root.AddPodSet(sg2)
				pgi.RootSubGroupSet = root
				pgi.PodSets = root.GetDescendantPodSets()

				task1 := pod_info.NewTaskInfo(&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						UID:       "1",
						Namespace: "ns",
						Name:      "task1",
						Labels: map[string]string{
							commonconstants.SubGroupLabelKey: "sg1",
						},
					},
					Status: v1.PodStatus{Phase: v1.PodRunning},
				}, resource_info.NewResourceVectorMap())

				task2 := pod_info.NewTaskInfo(&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						UID:       "2",
						Namespace: "ns",
						Name:      "task2",
						Labels: map[string]string{
							commonconstants.SubGroupLabelKey: "sg1",
						},
					},
					Status: v1.PodStatus{Phase: v1.PodRunning},
				}, resource_info.NewResourceVectorMap())

				pgi.AddTaskInfo(task1)
				pgi.AddTaskInfo(task2)

				return pgi
			}(),
			expected: true,
		},
		{
			name: "minSubGroup satisfied with unready optional subgroup, not stale",
			job: func() *PodGroupInfo {
				pgi := NewPodGroupInfo("test-podgroup")
				root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
				minSubGroup := int32(1)
				root.SetMinSubGroup(&minSubGroup)

				readyPodSet := subgroup_info.NewPodSet("ready", 1, nil)
				unreadyPodSet := subgroup_info.NewPodSet("unready", 2, nil)
				root.AddPodSet(readyPodSet)
				root.AddPodSet(unreadyPodSet)
				pgi.RootSubGroupSet = root
				pgi.PodSets = root.GetDescendantPodSets()

				pgi.AddTaskInfo(pod_info.NewTaskInfo(&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						UID:       "1",
						Namespace: "ns",
						Name:      "ready-task",
						Labels: map[string]string{
							commonconstants.SubGroupLabelKey: "ready",
						},
					},
					Status: v1.PodStatus{Phase: v1.PodRunning},
				}, resource_info.NewResourceVectorMap()))
				pgi.AddTaskInfo(pod_info.NewTaskInfo(&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						UID:       "2",
						Namespace: "ns",
						Name:      "unready-task",
						Labels: map[string]string{
							commonconstants.SubGroupLabelKey: "unready",
						},
					},
					Status: v1.PodStatus{Phase: v1.PodPending},
				}, resource_info.NewResourceVectorMap()))

				return pgi
			}(),
			expected: false,
		},
		{
			name: "nested minSubGroup satisfied with optional branch below leaf minimum, not stale",
			job: func() *PodGroupInfo {
				pgi := NewPodGroupInfo("test-podgroup")

				readyBranch := subgroup_info.NewSubGroupSet("ready-branch", nil)
				readyBranch.SetMinSubGroup(ptr.To(int32(1)))
				readyBranch.AddPodSet(subgroup_info.NewPodSet("ready-leaf", 1, nil))
				readyBranch.AddPodSet(subgroup_info.NewPodSet("optional-leaf", 2, nil))

				optionalBranch := subgroup_info.NewSubGroupSet("optional-branch", nil)
				optionalBranch.AddPodSet(subgroup_info.NewPodSet("incomplete-leaf", 2, nil))

				root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
				root.SetMinSubGroup(ptr.To(int32(1)))
				root.AddSubGroup(readyBranch)
				root.AddSubGroup(optionalBranch)
				pgi.RootSubGroupSet = root
				pgi.PodSets = root.GetDescendantPodSets()

				pgi.AddTaskInfo(simpleTask("ready-task", "ready-leaf", pod_status.Running))
				pgi.AddTaskInfo(simpleTask("optional-task", "optional-leaf", pod_status.Pending))
				pgi.AddTaskInfo(simpleTask("incomplete-task", "incomplete-leaf", pod_status.Running))
				return pgi
			}(),
			expected: false,
		},
		{
			name: "activeUsedTasks >= minAvailable, subgroups gang satisfied, not stale",
			job: func() *PodGroupInfo {
				pgi := NewPodGroupInfo("test-podgroup")
				root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)

				sg1 := subgroup_info.NewPodSet("sg1", 1, nil)
				sg2 := subgroup_info.NewPodSet("sg2", 1, nil)
				root.AddPodSet(sg1)
				root.AddPodSet(sg2)
				pgi.RootSubGroupSet = root
				pgi.PodSets = root.GetDescendantPodSets()

				task1 := pod_info.NewTaskInfo(&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						UID:       "1",
						Namespace: "ns",
						Name:      "task1",
						Labels: map[string]string{
							commonconstants.SubGroupLabelKey: "sg1",
						},
					},
					Status: v1.PodStatus{Phase: v1.PodRunning},
				}, resource_info.NewResourceVectorMap())

				task2 := pod_info.NewTaskInfo(&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						UID:       "2",
						Namespace: "ns",
						Name:      "task2",
						Labels: map[string]string{
							commonconstants.SubGroupLabelKey: "sg2",
						},
					},
					Status: v1.PodStatus{Phase: v1.PodRunning},
				}, resource_info.NewResourceVectorMap())

				pgi.AddTaskInfo(task1)
				pgi.AddTaskInfo(task2)

				return pgi
			}(),
			expected: false,
		},
		{
			// The demo's shape: minSubGroup 2 of 3, two subgroups formed. The job meets its
			// requirement, so the unformed third must not make it stale.
			name:     "minSubGroup satisfied with one subgroup short, not stale",
			job:      flatStaleTestJob(ptr.To(int32(2)), 2, map[string]int{"a": 2, "b": 2, "c": 1}),
			expected: false,
		},
		{
			name:     "minSubGroup not reached, stale",
			job:      flatStaleTestJob(ptr.To(int32(2)), 2, map[string]int{"a": 2, "b": 1, "c": 1}),
			expected: true,
		},
		{
			name:     "minSubGroup demands every child, stale",
			job:      flatStaleTestJob(ptr.To(int32(3)), 2, map[string]int{"a": 2, "b": 2, "c": 1}),
			expected: true,
		},
		{
			// Nested: x is satisfied by 2 of its 3 children, so the root sees 2 of 2 members.
			name: "nested minSubGroup satisfied, not stale",
			job: func() *PodGroupInfo {
				pgi := NewPodGroupInfo("test-podgroup")
				root := subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
				root.SetMinSubGroup(ptr.To(int32(2)))

				x := subgroup_info.NewSubGroupSet("x", nil)
				x.SetMinSubGroup(ptr.To(int32(2)))
				for _, name := range []string{"x0", "x1", "x2"} {
					x.AddPodSet(subgroup_info.NewPodSet(name, 2, nil))
				}
				root.AddSubGroup(x)
				root.AddPodSet(subgroup_info.NewPodSet("y", 2, nil))

				pgi.RootSubGroupSet = root
				pgi.PodSets = root.GetDescendantPodSets()

				for name, count := range map[string]int{"x0": 2, "x1": 2, "x2": 1, "y": 2} {
					addRunningTasks(pgi, name, count)
				}
				return pgi
			}(),
			expected: false,
		},
	}

	for _, tt := range tests {
		got := tt.job.IsStale()
		if got != tt.expected {
			t.Errorf("IsStale() for case '%s' got %v, want %v", tt.name, got, tt.expected)
		}
	}
}

func TestPreemptionDelayEnd(t *testing.T) {
	creation := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	eviction := creation.Add(30 * time.Minute)
	beforeCreation := creation.Add(-time.Hour)
	delay := &metav1.Duration{Duration: 10 * time.Minute}

	tests := []struct {
		name                  string
		podGroup              *enginev2alpha2.PodGroup
		lastEvictionTimestamp *time.Time
		expectedEnd           *time.Time
	}{
		{
			name:        "no podgroup",
			podGroup:    nil,
			expectedEnd: nil,
		},
		{
			name:        "no delay configured",
			podGroup:    &enginev2alpha2.PodGroup{},
			expectedEnd: nil,
		},
		{
			name: "zero delay",
			podGroup: &enginev2alpha2.PodGroup{
				Spec: enginev2alpha2.PodGroupSpec{PreemptionDelay: &metav1.Duration{}},
			},
			expectedEnd: nil,
		},
		{
			name: "anchored at creation",
			podGroup: &enginev2alpha2.PodGroup{
				Spec: enginev2alpha2.PodGroupSpec{PreemptionDelay: delay},
			},
			expectedEnd: ptr.To(creation.Add(delay.Duration)),
		},
		{
			name: "anchored at later eviction",
			podGroup: &enginev2alpha2.PodGroup{
				Spec: enginev2alpha2.PodGroupSpec{PreemptionDelay: delay},
			},
			lastEvictionTimestamp: &eviction,
			expectedEnd:           ptr.To(eviction.Add(delay.Duration)),
		},
		{
			name: "eviction before creation is ignored",
			podGroup: &enginev2alpha2.PodGroup{
				Spec: enginev2alpha2.PodGroupSpec{PreemptionDelay: delay},
			},
			lastEvictionTimestamp: &beforeCreation,
			expectedEnd:           ptr.To(creation.Add(delay.Duration)),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pgi := &PodGroupInfo{
				CreationTimestamp:     metav1.NewTime(creation),
				PodGroup:              tt.podGroup,
				LastEvictionTimestamp: tt.lastEvictionTimestamp,
			}

			end := pgi.PreemptionDelayEnd()
			assert.Equal(t, tt.expectedEnd, end)

			if tt.expectedEnd != nil {
				assert.True(t, pgi.IsWithinPreemptionDelay(tt.expectedEnd.Add(-time.Second)))
				assert.False(t, pgi.IsWithinPreemptionDelay(*tt.expectedEnd))
			} else {
				assert.False(t, pgi.IsWithinPreemptionDelay(creation))
			}
		})
	}
}

func TestIsSafeToDisrupt(t *testing.T) {
	tests := []struct {
		name     string
		podGroup *enginev2alpha2.PodGroup
		expected bool
	}{
		{name: "no podgroup", podGroup: nil, expected: true},
		{name: "not set", podGroup: &enginev2alpha2.PodGroup{}, expected: true},
		{
			name:     "set to true",
			podGroup: podGroupWithSafeToDisrupt("true"),
			expected: true,
		},
		{
			name:     "set to false",
			podGroup: podGroupWithSafeToDisrupt("false"),
			expected: false,
		},
		{
			name:     "invalid value is ignored",
			podGroup: podGroupWithSafeToDisrupt("never"),
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pgi := &PodGroupInfo{PodGroup: tt.podGroup}
			assert.Equal(t, tt.expected, pgi.IsSafeToDisrupt())
		})
	}
}

func podGroupWithSafeToDisrupt(value string) *enginev2alpha2.PodGroup {
	return &enginev2alpha2.PodGroup{
		ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{safe_to_disrupt.AnnotationKey: value}},
	}
}

func TestSetPodGroupLastEvictionTimestamp(t *testing.T) {
	eviction := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name       string
		annotation string
		expected   *time.Time
	}{
		{name: "valid annotation", annotation: eviction.Format(time.RFC3339), expected: &eviction},
		{name: "invalid annotation", annotation: "not-a-time", expected: nil},
		{name: "missing annotation", annotation: "", expected: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pg := &enginev2alpha2.PodGroup{}
			if tt.annotation != "" {
				pg.Annotations = map[string]string{commonconstants.LastEvictionTimeStamp: tt.annotation}
			}

			pgi := NewPodGroupInfo("test-uid")
			pgi.SetPodGroup(pg)

			assert.Equal(t, tt.expected, pgi.LastEvictionTimestamp)
		})
	}
}

func TestPodGroupInfo_GetSearchShapeKey(t *testing.T) {
	task := func(name string, phase v1.PodPhase, gpus string, modify ...func(*v1.Pod)) *pod_info.PodInfo {
		pod := &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:        name,
				Namespace:   "ns",
				UID:         types.UID(name),
				Annotations: map[string]string{commonconstants.PodGroupAnnotationForPod: "pg"},
			},
			Spec: v1.PodSpec{Containers: []v1.Container{{Resources: v1.ResourceRequirements{
				Requests: v1.ResourceList{resource_info.GPUResourceName: resource.MustParse(gpus)},
			}}}},
			Status: v1.PodStatus{Phase: phase},
		}
		if phase == v1.PodRunning {
			pod.Spec.NodeName = "node"
		}
		for _, m := range modify {
			m(pod)
		}
		return pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap())
	}
	job := func(podGroupUID, queue string, tasks ...*pod_info.PodInfo) *PodGroupInfo {
		pgi := NewPodGroupInfo("pg", tasks...)
		pgi.PodGroupUID = types.UID(podGroupUID)
		pgi.Queue = common_info.QueueID(queue)
		return pgi
	}
	pendingA := func() *pod_info.PodInfo { return task("a", v1.PodPending, "1") }
	pendingB := func() *pod_info.PodInfo { return task("b", v1.PodPending, "2") }
	withNodeSelector := func(pod *v1.Pod) { pod.Spec.NodeSelector = map[string]string{"zone": "a"} }
	withNodeName := func(pod *v1.Pod) { pod.Spec.NodeName = "node" }
	withGate := func(pod *v1.Pod) { pod.Spec.SchedulingGates = []v1.PodSchedulingGate{{Name: "gate"}} }
	withDeletion := func(pod *v1.Pod) { pod.DeletionTimestamp = &metav1.Time{} }
	withCPU := func(pod *v1.Pod) { pod.Spec.Containers[0].Resources.Requests[v1.ResourceCPU] = resource.MustParse("2") }
	base := job("uid", "queue", pendingA(), pendingB())
	modified := func(modify func(*PodGroupInfo)) *PodGroupInfo {
		pgi := job("uid", "queue", pendingA(), pendingB())
		modify(pgi)
		return pgi
	}

	tests := []struct {
		name  string
		other *PodGroupInfo
		equal bool
	}{
		{"the same job, rebuilt", job("uid", "queue", pendingA(), pendingB()), true},
		{"pending pods added in another order", job("uid", "queue", pendingB(), pendingA()), true},
		{"a pod that is not pending", job("uid", "queue", pendingA(), pendingB(), task("c", v1.PodRunning, "4")), true},
		{"a pod that failed unbound", job("uid", "queue", pendingA(), pendingB(), task("c", v1.PodFailed, "4")), true},
		{"a bound pod that is not running yet", job("uid", "queue", pendingA(), pendingB(),
			task("c", v1.PodPending, "4", withNodeName)), true},
		{"a gated pod", job("uid", "queue", pendingA(), pendingB(), task("c", v1.PodPending, "4", withGate)), true},
		{"a pending pod being deleted", job("uid", "queue", pendingA(), pendingB(),
			task("c", v1.PodPending, "4", withDeletion)), true},
		{"another PodGroup of the same spec", job("other-uid", "queue", pendingA(), pendingB()), true},
		{"another queue", job("uid", "other-queue", pendingA(), pendingB()), false},
		{"another namespace", modified(func(pgi *PodGroupInfo) { pgi.Namespace = "other-ns" }), false},
		{"another priority", modified(func(pgi *PodGroupInfo) { pgi.Priority = 100 }), false},
		{"another preemptibility", modified(func(pgi *PodGroupInfo) {
			pgi.Preemptibility = enginev2alpha2.NonPreemptible
		}), false},
		{"one more pending pod like one already waiting", job("uid", "queue", pendingA(), pendingB(),
			task("c", v1.PodPending, "1")), true},
		{"one more pending pod of another shape", job("uid", "queue", pendingA(), pendingB(),
			task("c", v1.PodPending, "4")), false},
		{"a pending pod requesting more GPUs", job("uid", "queue", pendingA(), task("b", v1.PodPending, "3")), false},
		{"a pending pod requesting more CPU", job("uid", "queue", pendingA(), task("b", v1.PodPending, "2", withCPU)), false},
		{"a pending pod with a node selector", job("uid", "queue", pendingA(),
			task("b", v1.PodPending, "2", withNodeSelector)), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.equal, base.GetSearchShapeKey() == tt.other.GetSearchShapeKey())
		})
	}

	t.Run("a pending pod requesting more GPU memory", func(t *testing.T) {
		withGPUMemory := func(mib string) func(*v1.Pod) {
			return func(pod *v1.Pod) { pod.Annotations[commonconstants.GpuMemory] = mib }
		}
		less := job("uid", "queue", task("a", v1.PodPending, "0", withGPUMemory("1024")))
		more := job("uid", "queue", task("a", v1.PodPending, "0", withGPUMemory("2048")))
		assert.NotEqual(t, less.GetSearchShapeKey(), more.GetSearchShapeKey())
	})

	t.Run("a PodGroup update that changes nothing a search reads", func(t *testing.T) {
		other := job("uid", "queue", pendingA(), pendingB())
		other.PodGroup = &enginev2alpha2.PodGroup{ObjectMeta: metav1.ObjectMeta{Generation: 2}}
		assert.Equal(t, base.GetSearchShapeKey(), other.GetSearchShapeKey())
	})

	// A search places a gang's missing members together, or one more pod once the gang is complete, so
	// the key follows that batch rather than how many identical replicas wait or run.
	gang := func(minMember int32, tasks ...*pod_info.PodInfo) *PodGroupInfo {
		pgi := NewPodGroupInfo("pg", tasks...)
		pgi.SetPodGroup(&enginev2alpha2.PodGroup{
			ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "ns", UID: "uid"},
			Spec:       enginev2alpha2.PodGroupSpec{MinMember: ptr.To(minMember), Queue: "queue"},
		})
		return pgi
	}
	replicas := func(running, waiting int) []*pod_info.PodInfo {
		var tasks []*pod_info.PodInfo
		for i := range running {
			tasks = append(tasks, task(fmt.Sprintf("running-%d", i), v1.PodRunning, "1"))
		}
		for i := range waiting {
			tasks = append(tasks, task(fmt.Sprintf("waiting-%d", i), v1.PodPending, "1"))
		}
		return tasks
	}

	t.Run("replicas of a complete gang come and go", func(t *testing.T) {
		assert.Equal(t, gang(1, replicas(2, 3)...).GetSearchShapeKey(), gang(1, replicas(4, 1)...).GetSearchShapeKey())
		assert.Equal(t, gang(2, replicas(2, 2)...).GetSearchShapeKey(), gang(2, replicas(3, 1)...).GetSearchShapeKey())
	})

	t.Run("another topology constraint", func(t *testing.T) {
		inTopology := func(requiredLevel string) *PodGroupInfo {
			pgi := NewPodGroupInfo("pg", replicas(0, 2)...)
			pgi.SetPodGroup(&enginev2alpha2.PodGroup{
				ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "ns", UID: "uid"},
				Spec: enginev2alpha2.PodGroupSpec{MinMember: ptr.To(int32(2)), Queue: "queue",
					TopologyConstraint: enginev2alpha2.TopologyConstraint{
						Topology: "network", RequiredTopologyLevel: requiredLevel}},
			})
			return pgi
		}
		assert.NotEqual(t, gang(2, replicas(0, 2)...).GetSearchShapeKey(), inTopology("rack").GetSearchShapeKey())
		assert.NotEqual(t, inTopology("rack").GetSearchShapeKey(), inTopology("zone").GetSearchShapeKey())
	})

	t.Run("a gang one member short searches like a complete one", func(t *testing.T) {
		assert.Equal(t, gang(4, replicas(3, 1)...).GetSearchShapeKey(), gang(4, replicas(4, 1)...).GetSearchShapeKey())
	})

	t.Run("a gang member bound or lost", func(t *testing.T) {
		assert.NotEqual(t, gang(4, replicas(0, 4)...).GetSearchShapeKey(), gang(4, replicas(1, 3)...).GetSearchShapeKey())
		assert.NotEqual(t, gang(4, replicas(4, 1)...).GetSearchShapeKey(), gang(4, replicas(2, 3)...).GetSearchShapeKey())
	})

	// Only the members KAI counts toward the minimum: bound and alive, as the API shows them.
	t.Run("a gang member that no longer counts", func(t *testing.T) {
		withPhase := func(phase v1.PodPhase) func(*v1.Pod) { return func(pod *v1.Pod) { pod.Status.Phase = phase } }
		gone := map[string]*pod_info.PodInfo{
			"being deleted": task("gone", v1.PodRunning, "1", withDeletion),
			"succeeded":     task("gone", v1.PodSucceeded, "1", withNodeName),
			"failed":        task("gone", v1.PodFailed, "1", withNodeName),
			"unknown":       task("gone", v1.PodPending, "1", withNodeName, withPhase(v1.PodUnknown)),
		}
		for name, member := range gone {
			t.Run(name, func(t *testing.T) {
				assert.Equal(t, gang(4, replicas(2, 2)...).GetSearchShapeKey(),
					gang(4, append(replicas(2, 2), member)...).GetSearchShapeKey())
			})
		}
	})

	t.Run("the session's own placements in a gang", func(t *testing.T) {
		placed := gang(4, replicas(0, 4)...)
		before := placed.GetSearchShapeKey()
		for _, task := range placed.GetAllPodsMap() {
			task.NodeName = "node"
			assert.NoError(t, placed.UpdateTaskStatus(task, pod_status.Pipelined))
		}
		assert.Equal(t, before, placed.GetSearchShapeKey())
	})

	t.Run("another snapshot's resource vector layout", func(t *testing.T) {
		withRDMA := func(pod *v1.Pod) {
			pod.Spec.Containers[0].Resources.Requests["rdma/hca_shared_devices_a"] = resource.MustParse("8")
		}
		layout := func(names ...v1.ResourceName) *resource_info.ResourceVectorMap {
			vectorMap := resource_info.NewResourceVectorMap()
			for _, name := range names {
				vectorMap.AddResource(name)
			}
			return vectorMap
		}
		inLayout := func(vectorMap *resource_info.ResourceVectorMap) string {
			pod := task("a", v1.PodPending, "8", withRDMA).Pod
			return job("uid", "queue", pod_info.NewTaskInfo(pod, vectorMap)).GetSearchShapeKey()
		}
		key := inLayout(layout("rdma/hca_shared_devices_a", "example.com/fpga"))
		assert.Equal(t, key, inLayout(layout("example.com/fpga", "rdma/hca_shared_devices_a")), "reordered")
		assert.Equal(t, key, inLayout(layout("example.com/fpga", "rdma/hca_shared_devices_a", "example.com/nic")),
			"one more resource type")
	})

	t.Run("the session's own placements", func(t *testing.T) {
		placed := job("uid", "queue", pendingA(), pendingB())
		before := placed.GetSearchShapeKey()
		for _, task := range placed.GetAllPodsMap() {
			task.NodeName = "node"
			assert.NoError(t, placed.UpdateTaskStatus(task, pod_status.Pipelined))
		}
		assert.Equal(t, before, placed.GetSearchShapeKey())
	})
}

func TestIsResizeStandIn(t *testing.T) {
	standIn := &pod_info.PodInfo{UID: "stand-in", Status: pod_status.Pending, IsResizeStandIn: true}
	pending := &pod_info.PodInfo{UID: "pending", Status: pod_status.Pending}
	running := &pod_info.PodInfo{UID: "running", Status: pod_status.Running}
	tests := []struct {
		name  string
		tasks []*pod_info.PodInfo
		want  bool
	}{
		{name: "stand-in with running siblings", tasks: []*pod_info.PodInfo{standIn, running}, want: true},
		{name: "regular pending pod", tasks: []*pod_info.PodInfo{pending, running}, want: false},
		{name: "stand-in with a regular pending pod", tasks: []*pod_info.PodInfo{standIn, pending}, want: false},
		{name: "no pending pods", tasks: []*pod_info.PodInfo{running}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			job := &PodGroupInfo{PodStatusIndex: map[pod_status.PodStatus]pod_info.PodsMap{}}
			for _, task := range tt.tasks {
				if job.PodStatusIndex[task.Status] == nil {
					job.PodStatusIndex[task.Status] = pod_info.PodsMap{}
				}
				job.PodStatusIndex[task.Status][task.UID] = task
			}
			assert.Equal(t, tt.want, job.IsResizeStandIn())
		})
	}
}
