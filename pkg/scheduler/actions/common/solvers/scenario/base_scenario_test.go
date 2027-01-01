// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scenario

import (
	"fmt"
	"reflect"
	"testing"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	commonconstants "github.com/kai-scheduler/api/constants"
)

func TestPodSimpleScenario_AddPotentialVictimsTasks(t *testing.T) {
	type fields struct {
		session               *framework.Session
		pendingJob            *podgroup_info.PodGroupInfo
		potentialVictimsTasks []*pod_info.PodInfo
		recordedVictimsJobs   []*podgroup_info.PodGroupInfo
	}
	type args struct {
		tasks []*pod_info.PodInfo
	}
	type expected struct {
		potentialVictimsTasks []*pod_info.PodInfo
		victimsJobsTaskGroups map[common_info.PodGroupID][]*podgroup_info.PodGroupInfo
	}
	tests := []struct {
		name     string
		fields   fields
		args     args
		expected expected
	}{
		{
			name: "victims in ctor",
			fields: fields{
				session: &framework.Session{
					ClusterInfo: &api.ClusterInfo{PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
						"n1/pg1": podgroup_info.NewPodGroupInfo("n1/pg1"),
					}},
				},
				pendingJob: podgroup_info.NewPodGroupInfo("123"),
				potentialVictimsTasks: []*pod_info.PodInfo{
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name1",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg1",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
				},
				recordedVictimsJobs: []*podgroup_info.PodGroupInfo{},
			},
			args: args{
				tasks: make([]*pod_info.PodInfo, 0),
			},
			expected: expected{
				potentialVictimsTasks: []*pod_info.PodInfo{
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name1",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg1",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
				},
				victimsJobsTaskGroups: map[common_info.PodGroupID][]*podgroup_info.PodGroupInfo{
					"n1/pg1": {
						podgroup_info.NewPodGroupInfo("n1/pg1"),
					},
				},
			},
		},
		{
			name: "victims in ctor and AddPotentialVictimsTasks",
			fields: fields{
				session: &framework.Session{
					ClusterInfo: &api.ClusterInfo{PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
						"n1/pg1": podgroup_info.NewPodGroupInfo("n1/pg1"),
						"n1/pg2": podgroup_info.NewPodGroupInfo("n1/pg2"),
					}},
				},
				pendingJob: podgroup_info.NewPodGroupInfo("123"),
				potentialVictimsTasks: []*pod_info.PodInfo{
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name1",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg1",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
				},
				recordedVictimsJobs: []*podgroup_info.PodGroupInfo{},
			},
			args: args{
				tasks: []*pod_info.PodInfo{
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name2",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg2",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
				},
			},
			expected: expected{
				potentialVictimsTasks: []*pod_info.PodInfo{
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name1",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg1",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name2",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg2",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
				},
				victimsJobsTaskGroups: map[common_info.PodGroupID][]*podgroup_info.PodGroupInfo{
					"n1/pg1": {
						podgroup_info.NewPodGroupInfo("n1/pg1"),
					},
					"n1/pg2": {
						podgroup_info.NewPodGroupInfo("n1/pg2"),
					},
				},
			},
		},
		{
			name: "recorded victims update victimsJobsTaskGroups field",
			fields: fields{
				session: &framework.Session{
					ClusterInfo: &api.ClusterInfo{PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
						"n1/pg1": podgroup_info.NewPodGroupInfo("n1/pg1"),
						"n1/pg2": podgroup_info.NewPodGroupInfo("n1/pg2"),
					}},
				},
				pendingJob: podgroup_info.NewPodGroupInfo("123"),
				potentialVictimsTasks: []*pod_info.PodInfo{
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name1",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg1",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
				},
				recordedVictimsJobs: []*podgroup_info.PodGroupInfo{
					podgroup_info.NewPodGroupInfo("n1/pg2", pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name2",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg2",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap())),
				},
			},
			args: args{
				tasks: make([]*pod_info.PodInfo, 0),
			},
			expected: expected{
				potentialVictimsTasks: []*pod_info.PodInfo{
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name1",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg1",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
				},
				victimsJobsTaskGroups: map[common_info.PodGroupID][]*podgroup_info.PodGroupInfo{
					"n1/pg1": {
						podgroup_info.NewPodGroupInfo("n1/pg1"),
					},
					"n1/pg2": {
						podgroup_info.NewPodGroupInfo("n1/pg2"),
					},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pendingTasks := []*pod_info.PodInfo{}
			for _, task := range tt.fields.pendingJob.GetAllPodsMap() {
				pendingTasks = append(pendingTasks, task)
			}
			s := NewBaseScenario(
				tt.fields.session, tt.fields.pendingJob, pendingTasks, tt.fields.potentialVictimsTasks,
				tt.fields.recordedVictimsJobs)
			s.AddPotentialVictimsTasks(tt.args.tasks)
			if !reflect.DeepEqual(s.potentialVictimsTasks, tt.expected.potentialVictimsTasks) {
				t.Errorf("potentialVictimsTasks = %v, want %v", s.potentialVictimsTasks,
					tt.expected.potentialVictimsTasks)
			}
			for jobId := range s.victimsJobsTaskGroups {
				if !reflect.DeepEqual(
					len(s.victimsJobsTaskGroups[jobId]), len(tt.expected.victimsJobsTaskGroups[jobId])) {
					t.Errorf(
						"victimsJobsTaskGroups-job id %v has different amount of jobs under the Id= %v, want %v",
						jobId, s.victimsJobsTaskGroups, tt.expected.victimsJobsTaskGroups)
				}
			}

		})
	}
}

func TestPodSimpleScenario_GetVictimJobRepresentativeById(t *testing.T) {
	type fields struct {
		session               *framework.Session
		pendingJob            *podgroup_info.PodGroupInfo
		potentialVictimsTasks []*pod_info.PodInfo
		recordedVictimsJobs   []*podgroup_info.PodGroupInfo
	}
	type args struct {
		victimPodInfo *pod_info.PodInfo
		tasks         []*pod_info.PodInfo
	}
	tests := []struct {
		name   string
		fields fields
		args   args
		want   *podgroup_info.PodGroupInfo
	}{
		{
			name: "Single task for job",
			fields: fields{
				session: &framework.Session{
					ClusterInfo: &api.ClusterInfo{PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
						"n1/pg1": podgroup_info.NewPodGroupInfo("n1/pg1", pod_info.NewTaskInfo(&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "name1",
								Namespace: "n1",
								Annotations: map[string]string{
									commonconstants.PodGroupAnnotationForPod: "pg1",
								},
							},
							Spec: v1.PodSpec{},
						}, resource_info.NewResourceVectorMap())),
						"n1/pg2": podgroup_info.NewPodGroupInfo("n1/pg2", pod_info.NewTaskInfo(&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "name2",
								Namespace: "n1",
								Annotations: map[string]string{
									commonconstants.PodGroupAnnotationForPod: "pg2",
								},
							},
							Spec: v1.PodSpec{},
						}, resource_info.NewResourceVectorMap())),
					}},
				},
				pendingJob: podgroup_info.NewPodGroupInfo("123"),
				potentialVictimsTasks: []*pod_info.PodInfo{
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name1",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg1",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
				},
				recordedVictimsJobs: []*podgroup_info.PodGroupInfo{
					podgroup_info.NewPodGroupInfo("n1/pg2", pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name2",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg2",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap())),
				},
			},
			args: args{
				victimPodInfo: pod_info.NewTaskInfo(&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "name1",
						Namespace: "n1",
						Annotations: map[string]string{
							commonconstants.PodGroupAnnotationForPod: "pg1",
						},
					},
					Spec: v1.PodSpec{},
				}, resource_info.NewResourceVectorMap()),
				tasks: make([]*pod_info.PodInfo, 0),
			},
			want: podgroup_info.NewPodGroupInfo("n1/pg1", pod_info.NewTaskInfo(&v1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "name1",
					Namespace: "n1",
					Annotations: map[string]string{
						commonconstants.PodGroupAnnotationForPod: "pg1",
					},
				},
				Spec: v1.PodSpec{},
			}, resource_info.NewResourceVectorMap())),
		},
		{
			name: "Task not given to the scenario",
			fields: fields{
				session: &framework.Session{
					ClusterInfo: &api.ClusterInfo{PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
						"n1/pg1": podgroup_info.NewPodGroupInfo("n1/pg1", pod_info.NewTaskInfo(&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "name1",
								Namespace: "n1",
								Annotations: map[string]string{
									commonconstants.PodGroupAnnotationForPod: "pg1",
								},
							},
							Spec: v1.PodSpec{},
						}, resource_info.NewResourceVectorMap())),
						"n1/pg2": podgroup_info.NewPodGroupInfo("n1/pg2", pod_info.NewTaskInfo(&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "name2",
								Namespace: "n1",
								Annotations: map[string]string{
									commonconstants.PodGroupAnnotationForPod: "pg2",
								},
							},
							Spec: v1.PodSpec{},
						}, resource_info.NewResourceVectorMap())),
					}},
				},
				pendingJob: podgroup_info.NewPodGroupInfo("123"),
				potentialVictimsTasks: []*pod_info.PodInfo{
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name1",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg1",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
				},
				recordedVictimsJobs: []*podgroup_info.PodGroupInfo{
					podgroup_info.NewPodGroupInfo("n1/pg2", pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name2",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg2",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap())),
				},
			},
			args: args{
				victimPodInfo: pod_info.NewTaskInfo(&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "name3",
						Namespace: "n1",
						Annotations: map[string]string{
							commonconstants.PodGroupAnnotationForPod: "pg3",
						},
					},
					Spec: v1.PodSpec{},
				}, resource_info.NewResourceVectorMap()),
				tasks: make([]*pod_info.PodInfo, 0),
			},
			want: nil,
		},
		{
			name: "For elastic job, get only a single-task job representor",
			fields: fields{
				session: &framework.Session{
					ClusterInfo: &api.ClusterInfo{PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
						"n1/pg1": podgroup_info.NewPodGroupInfo("n1/pg1", pod_info.NewTaskInfo(&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "name1",
								Namespace: "n1",
								Annotations: map[string]string{
									commonconstants.PodGroupAnnotationForPod: "pg1",
								},
							},
							Spec: v1.PodSpec{},
						}, resource_info.NewResourceVectorMap())),
						"n1/pg2": podgroup_info.NewPodGroupInfo("n1/pg2", pod_info.NewTaskInfo(&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "name2",
								Namespace: "n1",
								Annotations: map[string]string{
									commonconstants.PodGroupAnnotationForPod: "pg2",
								},
							},
							Spec: v1.PodSpec{},
						}, resource_info.NewResourceVectorMap())),
					}},
				},
				pendingJob: podgroup_info.NewPodGroupInfo("123"),
				potentialVictimsTasks: []*pod_info.PodInfo{
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name1",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg1",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
				},
				recordedVictimsJobs: []*podgroup_info.PodGroupInfo{
					podgroup_info.NewPodGroupInfo("n1/pg2", pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name2",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg2",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap())),
				},
			},
			args: args{
				victimPodInfo: pod_info.NewTaskInfo(&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "name1",
						Namespace: "n1",
						Annotations: map[string]string{
							commonconstants.PodGroupAnnotationForPod: "pg1",
						},
					},
					Spec: v1.PodSpec{},
				}, resource_info.NewResourceVectorMap()),
				tasks: []*pod_info.PodInfo{
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name1.2",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg1",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
				},
			},
			want: podgroup_info.NewPodGroupInfo("n1/pg1", pod_info.NewTaskInfo(&v1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "name1",
					Namespace: "n1",
					Annotations: map[string]string{
						commonconstants.PodGroupAnnotationForPod: "pg1",
					},
				},
				Spec: v1.PodSpec{},
			}, resource_info.NewResourceVectorMap())),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pendingTasks := []*pod_info.PodInfo{}
			for _, task := range tt.fields.pendingJob.GetAllPodsMap() {
				pendingTasks = append(pendingTasks, task)
			}
			s := NewBaseScenario(
				tt.fields.session, tt.fields.pendingJob, pendingTasks, tt.fields.potentialVictimsTasks,
				tt.fields.recordedVictimsJobs)
			s.AddPotentialVictimsTasks(tt.args.tasks)
			got := s.GetVictimJobRepresentativeById(tt.args.victimPodInfo)
			if got != nil {
				_ = got.GetAllPodsMap()
			}
			if tt.want != nil {
				tt.want.GetAllPodsMap()
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("GetVictimJobRepresentativeById() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPodSimpleScenario_LatestPotentialVictim(t *testing.T) {
	type fields struct {
		session               *framework.Session
		pendingJob            *podgroup_info.PodGroupInfo
		potentialVictimsTasks []*pod_info.PodInfo
	}
	type args struct {
		tasks []*pod_info.PodInfo
	}
	tests := []struct {
		name   string
		fields fields
		args   args
		want   *podgroup_info.PodGroupInfo
	}{
		{
			name: "tasks only in ctor",
			fields: fields{
				session: &framework.Session{
					ClusterInfo: &api.ClusterInfo{PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
						"n1/pg1": podgroup_info.NewPodGroupInfo("n1/pg1", pod_info.NewTaskInfo(&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "name1",
								Namespace: "n1",
								Annotations: map[string]string{
									commonconstants.PodGroupAnnotationForPod: "pg1",
								},
							},
							Spec: v1.PodSpec{},
						}, resource_info.NewResourceVectorMap())),
						"n1/pg2": podgroup_info.NewPodGroupInfo("n1/pg2", pod_info.NewTaskInfo(&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "name2",
								Namespace: "n1",
								Annotations: map[string]string{
									commonconstants.PodGroupAnnotationForPod: "pg2",
								},
							},
							Spec: v1.PodSpec{},
						}, resource_info.NewResourceVectorMap())),
					}},
				},
				pendingJob: podgroup_info.NewPodGroupInfo("123"),
				potentialVictimsTasks: []*pod_info.PodInfo{
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name1",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg1",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
				},
			},
			args: args{},
			want: podgroup_info.NewPodGroupInfo("n1/pg1", pod_info.NewTaskInfo(&v1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "name1",
					Namespace: "n1",
					Annotations: map[string]string{
						commonconstants.PodGroupAnnotationForPod: "pg1",
					},
				},
				Spec: v1.PodSpec{},
			}, resource_info.NewResourceVectorMap())),
		},
		{
			name: "return latest task from AddPotentialVictimsTasks",
			fields: fields{
				session: &framework.Session{
					ClusterInfo: &api.ClusterInfo{PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{
						"n1/pg1": podgroup_info.NewPodGroupInfo("n1/pg1", pod_info.NewTaskInfo(&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "name1",
								Namespace: "n1",
								Annotations: map[string]string{
									commonconstants.PodGroupAnnotationForPod: "pg1",
								},
							},
							Spec: v1.PodSpec{},
						}, resource_info.NewResourceVectorMap()), pod_info.NewTaskInfo(&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "name2",
								Namespace: "n1",
								Annotations: map[string]string{
									commonconstants.PodGroupAnnotationForPod: "pg1",
								},
							},
							Spec: v1.PodSpec{},
						}, resource_info.NewResourceVectorMap())),
						"n1/pg2": podgroup_info.NewPodGroupInfo("n1/pg2", pod_info.NewTaskInfo(&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "name2",
								Namespace: "n1",
								Annotations: map[string]string{
									commonconstants.PodGroupAnnotationForPod: "pg2",
								},
							},
							Spec: v1.PodSpec{},
						}, resource_info.NewResourceVectorMap())),
					}},
				},
				pendingJob: podgroup_info.NewPodGroupInfo("123"),
				potentialVictimsTasks: []*pod_info.PodInfo{
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name1",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg1",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
				},
			},
			args: args{
				tasks: []*pod_info.PodInfo{
					pod_info.NewTaskInfo(&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "name2",
							Namespace: "n1",
							Annotations: map[string]string{
								commonconstants.PodGroupAnnotationForPod: "pg1",
							},
						},
						Spec: v1.PodSpec{},
					}, resource_info.NewResourceVectorMap()),
				},
			},
			want: podgroup_info.NewPodGroupInfo("n1/pg1", pod_info.NewTaskInfo(&v1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "name1",
					Namespace: "n1",
					Annotations: map[string]string{
						commonconstants.PodGroupAnnotationForPod: "pg1",
					},
				},
				Spec: v1.PodSpec{},
			}, resource_info.NewResourceVectorMap()), pod_info.NewTaskInfo(&v1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "name2",
					Namespace: "n1",
					Annotations: map[string]string{
						commonconstants.PodGroupAnnotationForPod: "pg1",
					},
				},
				Spec: v1.PodSpec{},
			}, resource_info.NewResourceVectorMap())),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pendingTasks := []*pod_info.PodInfo{}
			for _, task := range tt.fields.pendingJob.GetAllPodsMap() {
				pendingTasks = append(pendingTasks, task)
			}
			s := NewBaseScenario(
				tt.fields.session, tt.fields.pendingJob, pendingTasks, tt.fields.potentialVictimsTasks,
				[]*podgroup_info.PodGroupInfo{})
			if tt.args.tasks != nil {
				s.AddPotentialVictimsTasks(tt.args.tasks)
			}
			if got := s.LatestPotentialVictim(); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("LatestPotentialVictim() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGetVictimJobRepresentativeByIdFindsTheBatchHoldingTheTask(t *testing.T) {
	job, tasks := newRepresentativeTestJob("n1", "elastic", 3)
	s := NewBaseScenario(newRepresentativeTestSession(job), podgroup_info.NewPodGroupInfo("pending"), nil, nil, nil)
	for _, task := range tasks {
		s.AddPotentialVictimsTasks([]*pod_info.PodInfo{task})
	}

	batches := s.victimsJobsTaskGroups[job.UID]
	if len(batches) != len(tasks) {
		t.Fatalf("got %d batches, want one per task", len(batches))
	}
	for i, task := range tasks {
		if got := s.GetVictimJobRepresentativeById(task); got != batches[i] {
			t.Errorf("task %s: got batch %v, want batch %d", task.Name, got, i)
		}
	}
}

func TestGetVictimJobRepresentativeByIdReturnsTheFirstBatchHoldingTheTask(t *testing.T) {
	job, tasks := newRepresentativeTestJob("n1", "elastic", 2)
	s := NewBaseScenario(newRepresentativeTestSession(job), podgroup_info.NewPodGroupInfo("pending"), nil, nil, nil)
	s.AddPotentialVictimsTasks(tasks)
	s.AddPotentialVictimsTasks(tasks[:1])

	first := s.victimsJobsTaskGroups[job.UID][0]
	if got := s.GetVictimJobRepresentativeById(tasks[0]); got != first {
		t.Errorf("got %v, want the first batch", got)
	}
}

func TestGetVictimJobRepresentativeByIdWithoutABatchForTheTask(t *testing.T) {
	job, tasks := newRepresentativeTestJob("n1", "elastic", 2)
	other, otherTasks := newRepresentativeTestJob("n1", "other", 1)
	s := NewBaseScenario(newRepresentativeTestSession(job, other), podgroup_info.NewPodGroupInfo("pending"), nil, nil, nil)
	s.AddPotentialVictimsTasks(tasks[:1])

	if got := s.GetVictimJobRepresentativeById(tasks[1]); got != nil {
		t.Errorf("a task no batch holds: got %v, want nil", got)
	}
	if got := s.GetVictimJobRepresentativeById(otherTasks[0]); got != nil {
		t.Errorf("a task of a job without batches: got %v, want nil", got)
	}
	sameUIDOtherJob := otherTasks[0].Clone()
	sameUIDOtherJob.UID = tasks[0].UID
	if got := s.GetVictimJobRepresentativeById(sameUIDOtherJob); got != nil {
		t.Errorf("a task of another job: got %v, want nil", got)
	}
}

// An elastic victim is added one task per batch; building a scenario's batches looks up every task.
func BenchmarkGetVictimJobRepresentativeById(b *testing.B) {
	job, tasks := newRepresentativeTestJob("n1", "elastic", 500)
	s := NewBaseScenario(newRepresentativeTestSession(job), podgroup_info.NewPodGroupInfo("pending"), nil, nil, nil)
	for _, task := range tasks {
		s.AddPotentialVictimsTasks([]*pod_info.PodInfo{task})
	}
	b.ResetTimer()
	for range b.N {
		for _, task := range tasks {
			if s.GetVictimJobRepresentativeById(task) == nil {
				b.Fatal("no representative")
			}
		}
	}
}

func newRepresentativeTestJob(namespace, name string, numTasks int) (*podgroup_info.PodGroupInfo, []*pod_info.PodInfo) {
	var tasks []*pod_info.PodInfo
	for i := range numTasks {
		tasks = append(tasks, pod_info.NewTaskInfo(&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:        fmt.Sprintf("%s-%d", name, i),
				Namespace:   namespace,
				UID:         types.UID(fmt.Sprintf("%s-%s-%d", namespace, name, i)),
				Annotations: map[string]string{commonconstants.PodGroupAnnotationForPod: name},
			},
		}, resource_info.NewResourceVectorMap()))
	}
	return podgroup_info.NewPodGroupInfo(common_info.PodGroupID(namespace+"/"+name), tasks...), tasks
}

func newRepresentativeTestSession(jobs ...*podgroup_info.PodGroupInfo) *framework.Session {
	podGroups := map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{}
	for _, job := range jobs {
		podGroups[job.UID] = job
	}
	return &framework.Session{ClusterInfo: &api.ClusterInfo{PodGroupInfos: podGroups}}
}
