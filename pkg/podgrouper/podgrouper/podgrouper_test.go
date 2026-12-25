// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package podgrouper_test

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	argov1alpha1 "github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/assert"
	"go.uber.org/multierr"
	batchv1 "k8s.io/api/batch/v1"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/log"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/kai-scheduler/KAI-scheduler/pkg/podgrouper/podgroup"
	"github.com/kai-scheduler/KAI-scheduler/pkg/podgrouper/podgrouper"
	pluginshub "github.com/kai-scheduler/KAI-scheduler/pkg/podgrouper/podgrouper/hub"
	"github.com/kai-scheduler/KAI-scheduler/pkg/podgrouper/podgrouper/plugins/grouper"
	commonconsts "github.com/kai-scheduler/api/constants"
)

const (
	queueLabelKey    = "kai.scheduler/queue"
	nodePoolLabelKey = "kai.scheduler/node-pool"
)

var pod = v1.Pod{
	TypeMeta: metav1.TypeMeta{
		Kind:       "Pod",
		APIVersion: "v1",
	},
	ObjectMeta: metav1.ObjectMeta{
		Name:      "pod",
		Namespace: "namespace",
		OwnerReferences: []metav1.OwnerReference{{
			APIVersion: "run.ai/v1",
			Kind:       "RunaiJob",
			Name:       "job",
		}},
	},
	Spec:   v1.PodSpec{},
	Status: v1.PodStatus{},
}

var podJob = v1.Pod{
	TypeMeta: metav1.TypeMeta{
		Kind:       "Pod",
		APIVersion: "v1",
	},
	ObjectMeta: metav1.ObjectMeta{
		Name:      "pod-job",
		Namespace: "namespace",
	},
	Spec:   v1.PodSpec{},
	Status: v1.PodStatus{},
}

var podJobSpawn = v1.Pod{
	TypeMeta: metav1.TypeMeta{
		Kind:       "Pod",
		APIVersion: "v1",
	},
	ObjectMeta: metav1.ObjectMeta{
		Name:      "pod-job-spawn",
		Namespace: "namespace",
		OwnerReferences: []metav1.OwnerReference{{
			APIVersion: "v1",
			Kind:       "Pod",
			Name:       "pod-job",
		}},
	},
	Spec:   v1.PodSpec{},
	Status: v1.PodStatus{},
}

var testResources = []runtime.Object{
	&unstructured.Unstructured{
		Object: map[string]interface{}{
			"kind":       "RunaiJob",
			"apiVersion": "run.ai/v1",
			"metadata": map[string]interface{}{
				"name":      "job",
				"namespace": "namespace",
			},
			"Spec":   map[string]interface{}{},
			"Status": map[string]interface{}{},
		},
	},
	&unstructured.Unstructured{
		Object: map[string]interface{}{
			"kind":       "RunaiJob",
			"apiVersion": "run.ai/v1",
			"metadata": map[string]interface{}{
				"name":      "job-2",
				"namespace": "namespace",
			},
			"Spec":   map[string]interface{}{},
			"Status": map[string]interface{}{},
		},
	},
}

var nativeK8sTestResources = []runtime.Object{
	&pod,
	&podJob,
	&podJobSpawn,
}

func TestNewPodgrouper(t *testing.T) {
	scheme := runtime.NewScheme()
	err := v1.AddToScheme(scheme)
	if err != nil {
		t.Fail()
	}

	resources := append(nativeK8sTestResources, testResources...)
	client := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(resources...).Build()

	pluginsHub := pluginshub.NewDefaultPluginsHub(client, false, true, false, false,
		queueLabelKey, nodePoolLabelKey, "", "")
	grouper := podgrouper.NewPodgrouper(client, client, pluginsHub)

	topOwner, owners, err := grouper.GetPodOwners(context.Background(), &pod)
	assert.Nil(t, err)
	_, err = grouper.GetPGMetadata(context.Background(), &pod, topOwner, owners)
	assert.Nil(t, err)

	topOwner, owners, err = grouper.GetPodOwners(context.Background(), &podJob)
	assert.Nil(t, err)
	podGroup, err := grouper.GetPGMetadata(context.Background(), &podJob, topOwner, owners)
	assert.Nil(t, err)
	assert.Equal(t, podJob.Name, podGroup.Owner.Name)
	assert.Equal(t, podJob.Kind, podGroup.Owner.Kind)

	topOwner, owners, err = grouper.GetPodOwners(context.Background(), &podJob)
	assert.Nil(t, err)
	podGroup, err = grouper.GetPGMetadata(context.Background(), &podJobSpawn, topOwner, owners)
	assert.Nil(t, err)
	assert.Equal(t, podJob.Name, podGroup.Owner.Name)
	assert.Equal(t, podJob.Kind, podGroup.Owner.Kind)
}

func Test_Podgrouper_Full_Flow(t *testing.T) {
	type podGrouperOptions struct {
		searchForLegacyPodGroups bool
		gangScheduleKnative      bool
	}

	tests := []struct {
		name              string
		podGrouperOptions *podGrouperOptions
		resources         []runtime.Object
		reconciledPod     *v1.Pod
		expectedMetadata  *podgroup.Metadata
	}{
		{
			name: "sanity - pod job",
			resources: []runtime.Object{
				&v1.Pod{
					TypeMeta: metav1.TypeMeta{
						Kind:       "Pod",
						APIVersion: "v1",
					},
					ObjectMeta: metav1.ObjectMeta{
						Name:      "pod-job",
						Namespace: "namespace",
					},
					Spec:   v1.PodSpec{},
					Status: v1.PodStatus{},
				},
			},
			reconciledPod: &v1.Pod{
				TypeMeta: metav1.TypeMeta{
					Kind:       "Pod",
					APIVersion: "v1",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "pod-job",
					Namespace: "namespace",
				},
				Spec:   v1.PodSpec{},
				Status: v1.PodStatus{},
			},
			expectedMetadata: &podgroup.Metadata{
				Annotations: map[string]string{
					commonconsts.TopOwnerMetadataKey: `name: pod-job
uid: ""
group: ""
version: v1
kind: Pod
`,
				},
				Labels:            map[string]string{},
				PriorityClassName: "train",
				Queue:             "default-queue",
				Namespace:         "namespace",
				Name:              "pg-pod-job-",
				MinAvailable:      1,
				Owner: metav1.OwnerReference{
					APIVersion: "v1",
					Kind:       "Pod",
					Name:       "pod-job",
					UID:        "",
				},
				PluginName: "Default Grouper",
			},
		},
		{
			name: "argo - non gang schedule",
			podGrouperOptions: &podGrouperOptions{
				searchForLegacyPodGroups: false,
				gangScheduleKnative:      true,
			},
			resources: []runtime.Object{
				&v1.Pod{
					TypeMeta: metav1.TypeMeta{
						Kind:       "Pod",
						APIVersion: "v1",
					},
					ObjectMeta: metav1.ObjectMeta{
						Name:      "argo-pod",
						Namespace: "namespace",
						UID:       "uid-pod",
						OwnerReferences: []metav1.OwnerReference{{
							APIVersion: "argoproj.io/v1alpha1",
							Kind:       "Workflow",
							Name:       "hello-world-workflow",
							UID:        "uid",
						}},
					},
					Spec:   v1.PodSpec{},
					Status: v1.PodStatus{},
				},
				&argov1alpha1.Workflow{
					TypeMeta: metav1.TypeMeta{
						Kind:       "Workflow",
						APIVersion: "argoproj.io/v1alpha1",
					},
					ObjectMeta: metav1.ObjectMeta{
						Name:      "hello-world-workflow",
						Namespace: "namespace",
						UID:       "uid",
						Labels: map[string]string{
							queueLabelKey: "test",
						},
					},
					Spec:   argov1alpha1.WorkflowSpec{},
					Status: argov1alpha1.WorkflowStatus{},
				},
			},
			reconciledPod: &v1.Pod{
				TypeMeta: metav1.TypeMeta{
					Kind:       "Pod",
					APIVersion: "v1",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "argo-pod",
					Namespace: "namespace",
					UID:       "uid-pod",
					OwnerReferences: []metav1.OwnerReference{{
						APIVersion: "argoproj.io/v1alpha1",
						Kind:       "Workflow",
						Name:       "hello-world-workflow",
						UID:        "uid",
					}},
				},
				Spec:   v1.PodSpec{},
				Status: v1.PodStatus{},
			},
			expectedMetadata: &podgroup.Metadata{
				Annotations: map[string]string{
					commonconsts.TopOwnerMetadataKey: `name: argo-pod
uid: uid-pod
group: ""
version: v1
kind: Pod
`,
				},
				Labels: map[string]string{
					queueLabelKey: "test",
				},
				PriorityClassName: "train",
				Queue:             "test",
				Namespace:         "namespace",
				Name:              "pg-argo-pod-uid-pod",
				MinAvailable:      1,
				Owner: metav1.OwnerReference{
					APIVersion: "v1",
					Kind:       "Pod",
					Name:       "argo-pod",
					UID:        "uid-pod",
				},
				// The Workflow is skipped, so the metadata comes from the pod plugin, not the skip grouper.
				PluginName: "Default Grouper",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			err := v1.AddToScheme(scheme)
			if err != nil {
				t.Fail()
			}

			assert.Nil(t, argov1alpha1.AddToScheme(scheme))

			client := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(tt.resources...).Build()

			if tt.podGrouperOptions == nil {
				tt.podGrouperOptions = &podGrouperOptions{
					searchForLegacyPodGroups: false,
					gangScheduleKnative:      true,
				}
			}
			pluginsHub := pluginshub.NewDefaultPluginsHub(client,
				tt.podGrouperOptions.searchForLegacyPodGroups,
				tt.podGrouperOptions.gangScheduleKnative,
				false,
				false,
				queueLabelKey,
				nodePoolLabelKey,
				"",
				"",
			)
			grouper := podgrouper.NewPodgrouper(client, client, pluginsHub)

			topOwner, owners, err := grouper.GetPodOwners(context.Background(), tt.reconciledPod)
			assert.Nil(t, err)
			metadata, err := grouper.GetPGMetadata(context.Background(), tt.reconciledPod, topOwner, owners)
			assert.Nil(t, err)
			assert.Nil(t, compareMetadata(tt.expectedMetadata, metadata))
		})
	}
}

func compareMetadata(expected, got *podgroup.Metadata) error {
	var err error
	if !reflect.DeepEqual(expected.Annotations, got.Annotations) {
		err = multierr.Append(err, fmt.Errorf("annotations not equal:\n expected:\n%v\ngot:\n%v\n", expected.Annotations, got.Annotations))
	}

	if !reflect.DeepEqual(expected.Labels, got.Labels) {
		err = multierr.Append(err, fmt.Errorf("labels not equal:\n expected:\n%v\ngot:\n%v\n", expected.Labels, got.Labels))
	}

	if expected.PriorityClassName != got.PriorityClassName {
		err = multierr.Append(err, fmt.Errorf("priority class name not equal:\n expected:\n%v\ngot:\n%v\n", expected.PriorityClassName, got.PriorityClassName))
	}

	if expected.Queue != got.Queue {
		err = multierr.Append(err, fmt.Errorf("queue not equal:\n expected:\n%v\ngot:\n%v\n", expected.Queue, got.Queue))
	}

	if expected.Namespace != got.Namespace {
		err = multierr.Append(err, fmt.Errorf("namespace not equal:\n expected:\n%v\ngot:\n%v\n", expected.Namespace, got.Namespace))
	}

	if expected.Name != got.Name {
		err = multierr.Append(err, fmt.Errorf("name not equal:\n expected:\n%v\ngot:\n%v\n", expected.Name, got.Name))
	}

	if expected.MinAvailable != got.MinAvailable {
		err = multierr.Append(err, fmt.Errorf("min available not equal:\n expected:\n%v\ngot:\n%v\n", expected.MinAvailable, got.MinAvailable))
	}

	if !reflect.DeepEqual(expected.Owner, got.Owner) {
		err = multierr.Append(err, fmt.Errorf("owner not equal:\n expected:\n%v\ngot:\n%v\n", expected.Owner, got.Owner))
	}

	if !reflect.DeepEqual(expected, got) {
		err = multierr.Append(err, fmt.Errorf("metadata not equal:\n expected:\n%v\ngot:\n%v\n", expected, got))
	}

	return err
}

func TestGetPGMetadataLogsTopOwnerIdentityOnly(t *testing.T) {
	scheme := runtime.NewScheme()
	assert.NoError(t, v1.AddToScheme(scheme))
	resources := append(nativeK8sTestResources, testResources...)
	client := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(resources...).Build()
	pluginsHub := pluginshub.NewDefaultPluginsHub(client, false, true, false, false,
		queueLabelKey, nodePoolLabelKey, "", "")
	grouper := podgrouper.NewPodgrouper(client, client, pluginsHub)

	topOwner, owners, err := grouper.GetPodOwners(context.Background(), &pod)
	assert.Nil(t, err)
	topOwner.SetAnnotations(map[string]string{"kubectl.kubernetes.io/last-applied-configuration": "owner-manifest"})

	var logs strings.Builder
	ctx := log.IntoContext(context.Background(), funcr.New(func(_, args string) {
		logs.WriteString(args + "\n")
	}, funcr.Options{Verbosity: 1}))
	_, err = grouper.GetPGMetadata(ctx, &pod, topOwner, owners)
	assert.Nil(t, err)

	assert.Contains(t, logs.String(), `"topOwner"="namespace/job"`)
	assert.Contains(t, logs.String(), `"topOwnerKind"="RunaiJob`)
	assert.NotContains(t, logs.String(), "owner-manifest")
}

func TestGetPodOwners_FetchesTopOwnerWithoutCache(t *testing.T) {
	scheme := runtime.NewScheme()
	assert.Nil(t, v1.AddToScheme(scheme))
	assert.Nil(t, batchv1.AddToScheme(scheme))

	isController := true
	job := &batchv1.Job{
		TypeMeta:   metav1.TypeMeta{Kind: "Job", APIVersion: "batch/v1"},
		ObjectMeta: metav1.ObjectMeta{Name: "job", Namespace: "namespace", UID: "job-uid"},
	}
	pod := &v1.Pod{
		TypeMeta: metav1.TypeMeta{Kind: "Pod", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-pod",
			Namespace: "namespace",
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "batch/v1",
				Kind:       "Job",
				Name:       "job",
				UID:        "job-uid",
				Controller: &isController,
			}},
		},
	}

	cachedClient := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(pod).Build()
	uncachedClient := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(pod, job).Build()
	pluginsHub := pluginshub.NewDefaultPluginsHub(uncachedClient, false, true, false, false,
		queueLabelKey, nodePoolLabelKey, "", "")
	grouper := podgrouper.NewPodgrouper(cachedClient, uncachedClient, pluginsHub)

	topOwner, owners, err := grouper.GetPodOwners(context.Background(), pod)
	assert.Nil(t, err)
	assert.Equal(t, "Job", topOwner.GetKind())
	assert.Equal(t, "job", topOwner.GetName())
	assert.Len(t, owners, 1)
}

func TestGetPodOwners_PodWithoutOwnersIsNotFetched(t *testing.T) {
	scheme := runtime.NewScheme()
	assert.Nil(t, v1.AddToScheme(scheme))

	barePod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "bare-pod", Namespace: "namespace", Labels: map[string]string{"app": "x"}},
	}

	emptyClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	pluginsHub := pluginshub.NewDefaultPluginsHub(emptyClient, false, true, false, false,
		queueLabelKey, nodePoolLabelKey, "", "")
	grouper := podgrouper.NewPodgrouper(emptyClient, emptyClient, pluginsHub)

	topOwner, owners, err := grouper.GetPodOwners(context.Background(), barePod)
	assert.Nil(t, err)
	assert.Equal(t, "Pod", topOwner.GetKind())
	assert.Equal(t, "v1", topOwner.GetAPIVersion())
	assert.Equal(t, "bare-pod", topOwner.GetName())
	assert.Equal(t, "x", topOwner.GetLabels()["app"])
	assert.Empty(t, owners)

	_, err = grouper.GetPGMetadata(context.Background(), barePod, topOwner, owners)
	assert.Nil(t, err)
}

type failingGrouper struct{}

func (failingGrouper) Name() string { return "test-failing-plugin" }

func (failingGrouper) GetPodGroupMetadata(
	_ *unstructured.Unstructured, _ *v1.Pod, _ ...*metav1.PartialObjectMetadata,
) (*podgroup.Metadata, error) {
	return nil, fmt.Errorf("failed to group")
}

// delegatingGrouper hands the workload to another plugin, like the skip top owner grouper does.
type delegatingGrouper struct{ delegate grouper.Grouper }

func (delegatingGrouper) Name() string { return "test-delegating-plugin" }

func (g delegatingGrouper) GetPodGroupMetadata(
	topOwner *unstructured.Unstructured, pod *v1.Pod, otherOwners ...*metav1.PartialObjectMetadata,
) (*podgroup.Metadata, error) {
	return grouper.GetPodGroupMetadata(g.delegate, topOwner, pod, otherOwners...)
}

type singlePluginHub struct{ plugin grouper.Grouper }

func (h singlePluginHub) GetPodGrouperPlugin(_ metav1.GroupVersionKind) grouper.Grouper {
	return h.plugin
}

func TestGetPGMetadataCountsPluginErrors(t *testing.T) {
	tests := []struct {
		name   string
		plugin grouper.Grouper
	}{
		{
			name:   "plugin fails",
			plugin: failingGrouper{},
		},
		{
			name:   "plugin delegated to fails",
			plugin: delegatingGrouper{delegate: failingGrouper{}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewClientBuilder().Build()
			podGrouper := podgrouper.NewPodgrouper(client, client, singlePluginHub{plugin: tt.plugin})
			topOwner := &unstructured.Unstructured{Object: map[string]interface{}{
				"apiVersion": "test.kai.scheduler/v1",
				"kind":       "TestWorkload",
			}}
			before := pluginErrors(t, "test-failing-plugin")

			_, err := podGrouper.GetPGMetadata(context.Background(), &pod, topOwner, nil)

			assert.EqualError(t, err, "failed to group")
			assert.Equal(t, before+1, pluginErrors(t, "test-failing-plugin"))
			assert.Equal(t, float64(0), pluginErrors(t, "test-delegating-plugin"))
		})
	}
}

func pluginErrors(t *testing.T, plugin string) float64 {
	t.Helper()

	families, err := ctrlmetrics.Registry.Gather()
	assert.NoError(t, err)
	for _, family := range families {
		if family.GetName() != "kai_podgrouper_errors_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "plugin" && label.GetValue() == plugin {
					return metric.GetCounter().GetValue()
				}
			}
		}
	}
	return 0
}
