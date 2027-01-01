// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package patcher

import (
	"context"
	"reflect"
	"testing"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/kai-scheduler/KAI-scheduler/pkg/podgroupcontroller/controllers/metadata"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func TestShouldUpdatePodGroupStatus(t *testing.T) {
	type args struct {
		podGroup         *v2alpha2.PodGroup
		podGroupMetadata *metadata.PodGroupMetadata
	}
	tests := []struct {
		name string
		args args
		want bool
	}{
		{
			"Should update",
			args{
				podGroup: &v2alpha2.PodGroup{
					Status: v2alpha2.PodGroupStatus{
						ResourcesStatus: v2alpha2.PodGroupResourcesStatus{
							Requested: map[v1.ResourceName]resource.Quantity{
								"cpu": resource.MustParse("1"),
							},
							Allocated:               map[v1.ResourceName]resource.Quantity{},
							AllocatedNonPreemptible: map[v1.ResourceName]resource.Quantity{},
						},
					},
				},
				podGroupMetadata: &metadata.PodGroupMetadata{
					Preemptibility: v2alpha2.Preemptible,
					Requested:      map[v1.ResourceName]resource.Quantity{"cpu": resource.MustParse("1")},
					Allocated:      map[v1.ResourceName]resource.Quantity{"cpu": resource.MustParse("1")},
				},
			},
			true,
		},
		{
			"Should not update",
			args{
				podGroup: &v2alpha2.PodGroup{
					Status: v2alpha2.PodGroupStatus{
						ResourcesStatus: v2alpha2.PodGroupResourcesStatus{
							Requested: map[v1.ResourceName]resource.Quantity{
								"cpu": resource.MustParse("1"),
							},
							Allocated: map[v1.ResourceName]resource.Quantity{
								"cpu": resource.MustParse("1"),
							},
							AllocatedNonPreemptible: map[v1.ResourceName]resource.Quantity{},
						},
					},
				},
				podGroupMetadata: &metadata.PodGroupMetadata{
					Preemptibility: v2alpha2.Preemptible,
					Requested:      map[v1.ResourceName]resource.Quantity{"cpu": resource.MustParse("1")},
					Allocated:      map[v1.ResourceName]resource.Quantity{"cpu": resource.MustParse("1")},
				},
			},
			false,
		},
		{
			"Should not update - extra data in status",
			args{
				podGroup: &v2alpha2.PodGroup{
					Status: v2alpha2.PodGroupStatus{
						Conditions: []v2alpha2.PodGroupCondition{{Type: "c1"}},
						ResourcesStatus: v2alpha2.PodGroupResourcesStatus{
							Requested: map[v1.ResourceName]resource.Quantity{
								"cpu": resource.MustParse("1"),
							},
							Allocated: map[v1.ResourceName]resource.Quantity{
								"cpu": resource.MustParse("1"),
							},
							AllocatedNonPreemptible: map[v1.ResourceName]resource.Quantity{},
						},
					},
				},
				podGroupMetadata: &metadata.PodGroupMetadata{
					Preemptibility: v2alpha2.Preemptible,
					Requested:      map[v1.ResourceName]resource.Quantity{"cpu": resource.MustParse("1")},
					Allocated:      map[v1.ResourceName]resource.Quantity{"cpu": resource.MustParse("1")},
				},
			},
			false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ShouldUpdatePodGroupStatus(tt.args.podGroup, tt.args.podGroupMetadata); got != tt.want {
				t.Errorf("ShouldUpdatePodGroupStatus() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestShouldUpdatePodGroupStatusAfterRoundTrip(t *testing.T) {
	resourceList := func(cpu, memory string) v1.ResourceList {
		return v1.ResourceList{"cpu": resource.MustParse(cpu), "memory": resource.MustParse(memory)}
	}
	runningPod := func(cpu, memory string) *metadata.PodMetadata {
		return &metadata.PodMetadata{
			RequestedResources: resourceList(cpu, memory),
			AllocatedResources: resourceList(cpu, memory),
		}
	}
	tests := map[string][]*metadata.PodMetadata{
		"no active pods": nil,
		"pending pod":    {{RequestedResources: resourceList("1", "1Gi"), AllocatedResources: v1.ResourceList{}}},
		"running pod":    {runningPod("1", "1Gi")},
		"running gang":   {runningPod("250m", "1Gi"), runningPod("250m", "1Gi")},
	}
	for name, pods := range tests {
		t.Run(name, func(t *testing.T) {
			podGroupMetadata := metadata.NewPodGroupMetadata()
			podGroupMetadata.Preemptibility = v2alpha2.Preemptible
			for _, pod := range pods {
				podGroupMetadata.AddPodMetadata(pod, false)
			}
			podGroup := &v2alpha2.PodGroup{ObjectMeta: metav1.ObjectMeta{Namespace: "n1", Name: "m1"}}
			kubeClient := fake.NewClientBuilder().
				WithScheme(createScheme(t)).
				WithStatusSubresource(podGroup).
				WithObjects(podGroup).Build()
			if err := UpdatePodGroupStatus(context.TODO(), podGroup, podGroupMetadata, kubeClient); err != nil {
				t.Fatalf("UpdatePodGroupStatus() error = %v", err)
			}

			stored := &v2alpha2.PodGroup{}
			if err := kubeClient.Get(context.TODO(), types.NamespacedName{Namespace: "n1", Name: "m1"}, stored); err != nil {
				t.Fatalf("failed to get pod group: %v", err)
			}
			if ShouldUpdatePodGroupStatus(stored, podGroupMetadata) {
				t.Errorf("status that was already written must not be updated again")
			}
		})
	}
}

func TestUpdatePodGroupStatusPatchesOnlyStatus(t *testing.T) {
	podGroup := &v2alpha2.PodGroup{
		ObjectMeta: metav1.ObjectMeta{Namespace: "n1", Name: "m1"},
		Spec:       v2alpha2.PodGroupSpec{Queue: "q1", PriorityClassName: "train"},
	}
	var patchBody string
	kubeClient := fake.NewClientBuilder().
		WithScheme(createScheme(t)).
		WithStatusSubresource(podGroup).
		WithObjects(podGroup).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, subResource string, obj client.Object,
				patch client.Patch, opts ...client.SubResourcePatchOption) error {
				data, err := patch.Data(obj)
				patchBody = string(data)
				return err
			},
		}).Build()
	podGroupMetadata := metadata.NewPodGroupMetadata()
	podGroupMetadata.Requested = v1.ResourceList{"cpu": resource.MustParse("1")}

	if err := UpdatePodGroupStatus(context.TODO(), podGroup, podGroupMetadata, kubeClient); err != nil {
		t.Fatalf("UpdatePodGroupStatus() error = %v", err)
	}
	if expected := `{"status":{"resourcesStatus":{"requested":{"cpu":"1"}}}}`; patchBody != expected {
		t.Errorf("patch body = %s, want %s", patchBody, expected)
	}
}

func TestUpdatePodGroupStatus(t *testing.T) {
	type args struct {
		podGroup         *v2alpha2.PodGroup
		podGroupMetadata *metadata.PodGroupMetadata
	}
	tests := []struct {
		name         string
		args         args
		wantErr      bool
		wantedStatus *v2alpha2.PodGroupStatus
	}{
		{
			"Add request",
			args{
				&v2alpha2.PodGroup{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: "n1",
						Name:      "m1",
					},
					Status: v2alpha2.PodGroupStatus{
						Conditions: []v2alpha2.PodGroupCondition{{Type: "c1"}},
					},
				},
				&metadata.PodGroupMetadata{
					Requested: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("1"),
					},
				},
			},
			false,
			&v2alpha2.PodGroupStatus{
				Conditions: []v2alpha2.PodGroupCondition{{Type: "c1"}},
				ResourcesStatus: v2alpha2.PodGroupResourcesStatus{
					Requested: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("1"),
					},
				},
			},
		},
		{
			"Add request + allocated + preemptible",
			args{
				&v2alpha2.PodGroup{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: "n1",
						Name:      "m1",
					},
					Status: v2alpha2.PodGroupStatus{
						Conditions: []v2alpha2.PodGroupCondition{{Type: "c1"}},
					},
				},
				&metadata.PodGroupMetadata{
					Preemptibility: v2alpha2.Preemptible,
					Requested: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("1"),
						"gpu": resource.MustParse("3"),
					},
					Allocated: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("500m"),
					},
				},
			},
			false,
			&v2alpha2.PodGroupStatus{
				Conditions: []v2alpha2.PodGroupCondition{{Type: "c1"}},
				ResourcesStatus: v2alpha2.PodGroupResourcesStatus{
					Requested: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("1"),
						"gpu": resource.MustParse("3"),
					},
					Allocated: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("500m"),
					},
				},
			},
		},
		{
			"Add request + allocated + non preemptible",
			args{
				&v2alpha2.PodGroup{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: "n1",
						Name:      "m1",
					},
					Status: v2alpha2.PodGroupStatus{
						Conditions: []v2alpha2.PodGroupCondition{{Type: "c1"}},
					},
				},
				&metadata.PodGroupMetadata{
					Preemptibility: v2alpha2.NonPreemptible,
					Requested: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("1"),
						"gpu": resource.MustParse("3"),
					},
					Allocated: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("500m"),
					},
				},
			},
			false,
			&v2alpha2.PodGroupStatus{
				Conditions: []v2alpha2.PodGroupCondition{{Type: "c1"}},
				ResourcesStatus: v2alpha2.PodGroupResourcesStatus{
					Requested: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("1"),
						"gpu": resource.MustParse("3"),
					},
					AllocatedNonPreemptible: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("500m"),
					},
					Allocated: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("500m"),
					},
				},
			},
		},
		{
			"Semi preemptible reports only the core as non preemptible",
			args{
				&v2alpha2.PodGroup{
					ObjectMeta: metav1.ObjectMeta{Namespace: "n1", Name: "m1"},
				},
				&metadata.PodGroupMetadata{
					Preemptibility: v2alpha2.SemiPreemptible,
					Requested: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("2"),
					},
					Allocated: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("2"),
					},
					CoreAllocated: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("500m"),
					},
				},
			},
			false,
			&v2alpha2.PodGroupStatus{
				ResourcesStatus: v2alpha2.PodGroupResourcesStatus{
					Requested: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("2"),
					},
					Allocated: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("2"),
					},
					AllocatedNonPreemptible: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("500m"),
					},
				},
			},
		},
		{
			"Becoming preemptible clears a previously reported non preemptible allocation",
			args{
				&v2alpha2.PodGroup{
					ObjectMeta: metav1.ObjectMeta{Namespace: "n1", Name: "m1"},
					Status: v2alpha2.PodGroupStatus{
						ResourcesStatus: v2alpha2.PodGroupResourcesStatus{
							AllocatedNonPreemptible: map[v1.ResourceName]resource.Quantity{
								"cpu": resource.MustParse("2"),
							},
						},
					},
				},
				&metadata.PodGroupMetadata{
					Preemptibility: v2alpha2.Preemptible,
					Requested: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("2"),
					},
					Allocated: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("2"),
					},
				},
			},
			false,
			&v2alpha2.PodGroupStatus{
				ResourcesStatus: v2alpha2.PodGroupResourcesStatus{
					Requested: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("2"),
					},
					Allocated: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("2"),
					},
				},
			},
		},
		{
			"Semi preemptible with no published core reports nothing as non preemptible",
			args{
				&v2alpha2.PodGroup{
					ObjectMeta: metav1.ObjectMeta{Namespace: "n1", Name: "m1"},
				},
				&metadata.PodGroupMetadata{
					Preemptibility: v2alpha2.SemiPreemptible,
					Requested: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("2"),
					},
					Allocated: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("2"),
					},
					CoreAllocated: map[v1.ResourceName]resource.Quantity{},
				},
			},
			false,
			&v2alpha2.PodGroupStatus{
				ResourcesStatus: v2alpha2.PodGroupResourcesStatus{
					Requested: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("2"),
					},
					Allocated: map[v1.ResourceName]resource.Quantity{
						"cpu": resource.MustParse("2"),
					},
					// An empty core set round-trips through the API server as unset.
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := createScheme(t)
			kubeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(&v2alpha2.PodGroup{}).
				WithObjects(tt.args.podGroup).Build()

			if err := UpdatePodGroupStatus(
				context.TODO(), tt.args.podGroup, tt.args.podGroupMetadata, kubeClient,
			); (err != nil) != tt.wantErr {
				t.Errorf("UpdatePodGroupStatus() error = %v, wantErr %v", err, tt.wantErr)
			}

			originalPodGroup := v2alpha2.PodGroup{}
			err := kubeClient.Get(
				context.TODO(),
				types.NamespacedName{Namespace: tt.args.podGroup.Namespace, Name: tt.args.podGroup.Name},
				&originalPodGroup,
			)
			if err != nil {
				t.Errorf("handlePodGroupStatus() failed to retrieve original pod-group with error = %v", err)
				return
			}

			if !reflect.DeepEqual(&originalPodGroup.Status, tt.wantedStatus) {
				t.Errorf("Status after update - originalPodGroup.Status = %v, wantedStatus %v",
					&originalPodGroup.Status, tt.wantedStatus)
			}
		})
	}
}

func createScheme(t *testing.T) *runtime.Scheme {
	scheme := runtime.NewScheme()

	err := v2alpha2.AddToScheme(scheme)
	if err != nil {
		t.Fatal(err)
	}
	return scheme
}
