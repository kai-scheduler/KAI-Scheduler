// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"context"
	"fmt"
	"testing"

	nvidiav1 "github.com/kai-scheduler/KAI-scheduler/third_party/nvidia/gpu-operator/api/nvidia/v1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kaiv1 "github.com/kai-scheduler/api/kai/v1"
	kaiv1common "github.com/kai-scheduler/api/kai/v1/common"
)

func TestCommon(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Common Functions Suite")
}

var _ = Describe("DeploymentForKAIConfig", func() {
	It("labels operator-generated deployments for cleanup", func() {
		config := &kaiv1.Config{Spec: kaiv1.ConfigSpec{Namespace: "kai-scheduler"}}
		config.Spec.SetDefaultsWhereNeeded()
		fakeKubeClient := fake.NewClientBuilder().WithObjects(&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "binder",
				Namespace: config.Spec.Namespace,
				Labels:    map[string]string{"existing-label": "preserved"},
			},
		}).Build()

		deployment, err := DeploymentForKAIConfig(
			context.Background(), fakeKubeClient, config, config.Spec.Binder.Service, "binder",
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(deployment.Labels).To(HaveKeyWithValue(OperatorManagedByLabelKey, OperatorManagedByLabelValue))
		Expect(deployment.Labels).To(HaveKeyWithValue("existing-label", "preserved"))
	})

	It("leaves the priority class empty by default", func() {
		config := &kaiv1.Config{Spec: kaiv1.ConfigSpec{Namespace: "kai-scheduler"}}
		config.Spec.SetDefaultsWhereNeeded()

		deployment, err := DeploymentForKAIConfig(
			context.Background(), fake.NewClientBuilder().Build(), config, config.Spec.Binder.Service, "binder",
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(deployment.Spec.Template.Spec.PriorityClassName).To(BeEmpty())
	})

	It("applies the global priority class", func() {
		config := &kaiv1.Config{Spec: kaiv1.ConfigSpec{Namespace: "kai-scheduler"}}
		config.Spec.SetDefaultsWhereNeeded()
		config.Spec.Global.PriorityClassName = ptr.To("system-cluster-critical")

		deployment, err := DeploymentForKAIConfig(
			context.Background(), fake.NewClientBuilder().Build(), config, config.Spec.Binder.Service, "binder",
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(deployment.Spec.Template.Spec.PriorityClassName).To(Equal("system-cluster-critical"))
	})

	It("adds the preferred default pod anti-affinity term when no affinity is configured", func() {
		config := &kaiv1.Config{Spec: kaiv1.ConfigSpec{Namespace: "kai-scheduler"}}
		config.Spec.SetDefaultsWhereNeeded()

		deployment, err := DeploymentForKAIConfig(
			context.Background(), fake.NewClientBuilder().Build(), config, config.Spec.Binder.Service, "binder",
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(deployment.Spec.Template.Spec.Affinity).ToNot(BeNil())
		Expect(deployment.Spec.Template.Spec.Affinity.PodAntiAffinity).ToNot(BeNil())
		Expect(deployment.Spec.Template.Spec.Affinity.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution).To(
			ConsistOf(v1.WeightedPodAffinityTerm{
				Weight: 100,
				PodAffinityTerm: v1.PodAffinityTerm{
					LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "binder"}},
					TopologyKey:   "kubernetes.io/hostname",
				},
			}))
		Expect(deployment.Spec.Template.Spec.Affinity.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution).To(BeEmpty())
	})

	It("adds the required default pod anti-affinity term when no affinity is configured", func() {
		config := &kaiv1.Config{Spec: kaiv1.ConfigSpec{Namespace: "kai-scheduler"}}
		config.Spec.SetDefaultsWhereNeeded()
		config.Spec.Global.RequireDefaultPodAntiAffinityTerm = ptr.To(true)

		deployment, err := DeploymentForKAIConfig(
			context.Background(), fake.NewClientBuilder().Build(), config, config.Spec.Binder.Service, "binder",
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(deployment.Spec.Template.Spec.Affinity).ToNot(BeNil())
		Expect(deployment.Spec.Template.Spec.Affinity.PodAntiAffinity).ToNot(BeNil())
		Expect(deployment.Spec.Template.Spec.Affinity.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution).To(
			ConsistOf(v1.PodAffinityTerm{
				LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "binder"}},
				TopologyKey:   "kubernetes.io/hostname",
			}))
	})

	It("does not set GODEBUG by default", func() {
		config := &kaiv1.Config{Spec: kaiv1.ConfigSpec{Namespace: "kai-scheduler"}}
		config.Spec.SetDefaultsWhereNeeded()

		deployment, err := DeploymentForKAIConfig(
			context.Background(), fake.NewClientBuilder().Build(), config, config.Spec.Binder.Service, "binder",
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(deployment.Spec.Template.Spec.Containers[0].Env).To(BeEmpty())
	})

	It("sets GODEBUG=fips140=only when global.fipsOnly is enabled", func() {
		config := &kaiv1.Config{Spec: kaiv1.ConfigSpec{Namespace: "kai-scheduler"}}
		config.Spec.SetDefaultsWhereNeeded()
		config.Spec.Global.FIPSOnly = ptr.To(true)

		deployment, err := DeploymentForKAIConfig(
			context.Background(), fake.NewClientBuilder().Build(), config, config.Spec.Binder.Service, "binder",
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(deployment.Spec.Template.Spec.Containers[0].Env).To(ContainElement(
			v1.EnvVar{Name: "GODEBUG", Value: "fips140=only,tlsmlkem=0"},
		))
	})
})

var _ = Describe("DaemonSetForKAIConfig", func() {
	It("applies the global priority class", func() {
		config := &kaiv1.Config{Spec: kaiv1.ConfigSpec{Namespace: "kai-scheduler"}}
		config.Spec.SetDefaultsWhereNeeded()
		config.Spec.Global.PriorityClassName = ptr.To("system-node-critical")

		ds, err := DaemonSetForKAIConfig(
			context.Background(), fake.NewClientBuilder().Build(), config,
			config.Spec.NumaPlacementExporter.Service, nil, nil, "numa-placement-exporter",
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(ds.Spec.Template.Spec.PriorityClassName).To(Equal("system-node-critical"))
	})

	It("sets GODEBUG=fips140=only when global.fipsOnly is enabled", func() {
		config := &kaiv1.Config{Spec: kaiv1.ConfigSpec{Namespace: "kai-scheduler"}}
		config.Spec.SetDefaultsWhereNeeded()
		config.Spec.Global.FIPSOnly = ptr.To(true)

		ds, err := DaemonSetForKAIConfig(
			context.Background(), fake.NewClientBuilder().Build(), config,
			config.Spec.NumaPlacementExporter.Service, nil, nil, "numa-placement-exporter",
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(ds.Spec.Template.Spec.Containers[0].Env).To(ContainElement(
			v1.EnvVar{Name: "GODEBUG", Value: "fips140=only,tlsmlkem=0"},
		))
	})
})

var _ = Describe("AllControllersAvailable", func() {
	Context("No api errors", func() {
		DescribeTable(
			"should check given controller types for availability",
			func(existingObjects, objectsToCheck []client.Object, expected bool) {
				runtimeExistingObjects := make([]runtime.Object, len(existingObjects))
				for i := range existingObjects {
					runtimeExistingObjects[i] = existingObjects[i]
				}
				testScheme := scheme.Scheme
				utilruntime.Must(nvidiav1.AddToScheme(testScheme))
				utilruntime.Must(monitoringv1.AddToScheme(testScheme))
				fakeKubeClient := fake.NewClientBuilder().WithScheme(testScheme).
					WithRuntimeObjects(runtimeExistingObjects...).Build()

				available, err := AllControllersAvailable(context.Background(), fakeKubeClient, objectsToCheck)
				if expected && !errors.IsNotFound(err) {
					Expect(err).To(BeNil())
				}
				Expect(available).To(Equal(expected))
			},
			Entry("empty list", []client.Object{}, []client.Object{}, true),
			Entry("fail to find object", []client.Object{}, []client.Object{
				&appsv1.Deployment{
					TypeMeta: metav1.TypeMeta{
						APIVersion: "apps/v1",
						Kind:       "Deployment",
					},
					ObjectMeta: metav1.ObjectMeta{
						Name:      "foo",
						Namespace: "bar",
					},
				},
			}, false),
			Entry(
				"Deployment not available - replicas defined",
				[]client.Object{
					&appsv1.Deployment{
						TypeMeta: metav1.TypeMeta{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
						Spec: appsv1.DeploymentSpec{
							Replicas: ptr.To(int32(1)),
						},
						Status: appsv1.DeploymentStatus{
							UpdatedReplicas: 0,
							Conditions: []appsv1.DeploymentCondition{
								{
									Type:   appsv1.DeploymentAvailable,
									Status: v1.ConditionFalse,
								},
							},
						},
					},
				},
				[]client.Object{
					&appsv1.Deployment{
						TypeMeta: metav1.TypeMeta{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
					},
				},
				false,
			),
			Entry(
				"Deployment not available - condition is true but not enough pods are updated",
				[]client.Object{
					&appsv1.Deployment{
						TypeMeta: metav1.TypeMeta{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
						Spec: appsv1.DeploymentSpec{
							Replicas: ptr.To(int32(1)),
						},
						Status: appsv1.DeploymentStatus{
							UpdatedReplicas: 0,
							Conditions: []appsv1.DeploymentCondition{
								{
									Type:   appsv1.DeploymentAvailable,
									Status: v1.ConditionTrue,
								},
							},
						},
					},
				},
				[]client.Object{
					&appsv1.Deployment{
						TypeMeta: metav1.TypeMeta{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
					},
				},
				false,
			),
			Entry(
				"Deployment available - replicas not defined",
				[]client.Object{
					&appsv1.Deployment{
						TypeMeta: metav1.TypeMeta{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
						Status: appsv1.DeploymentStatus{
							Conditions: []appsv1.DeploymentCondition{
								{
									Type:   appsv1.DeploymentAvailable,
									Status: v1.ConditionTrue,
								},
							},
						},
					},
				},
				[]client.Object{
					&appsv1.Deployment{
						TypeMeta: metav1.TypeMeta{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
					},
				},
				false,
			),
			Entry(
				"Deployment available - replicas are defined",
				[]client.Object{
					&appsv1.Deployment{
						TypeMeta: metav1.TypeMeta{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
						Spec: appsv1.DeploymentSpec{
							Replicas: ptr.To(int32(1)),
						},
						Status: appsv1.DeploymentStatus{
							UpdatedReplicas: 1,
							Conditions: []appsv1.DeploymentCondition{
								{
									Type:   appsv1.DeploymentAvailable,
									Status: v1.ConditionTrue,
								},
							},
						},
					},
				},
				[]client.Object{
					&appsv1.Deployment{
						TypeMeta: metav1.TypeMeta{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
					},
				},
				true,
			),
		)
	})
})

var _ = Describe("AllObjectsExists", func() {
	Context("No api errors", func() {
		DescribeTable(
			"should check given objects for existence",
			func(existingObjects []client.Object, objectsToCheck []client.Object, expected bool) {
				runtimeExistingObjects := make([]runtime.Object, len(existingObjects))
				for i := range existingObjects {
					runtimeExistingObjects[i] = existingObjects[i]
				}
				fakeKubeClient := fake.NewFakeClient(runtimeExistingObjects...)
				exists, err := AllObjectsExists(context.Background(), fakeKubeClient, objectsToCheck)
				Expect(err).To(BeNil())
				Expect(exists).To(Equal(expected))
			},
			Entry("empty list", []client.Object{}, []client.Object{}, true),
			Entry(
				"fail to find object",
				[]client.Object{},
				[]client.Object{
					&appsv1.Deployment{
						TypeMeta: metav1.TypeMeta{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
					},
				},
				false,
			),
			Entry(
				"Only some objects are missing",
				[]client.Object{
					&appsv1.Deployment{
						TypeMeta: metav1.TypeMeta{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
					},
				},
				[]client.Object{
					&appsv1.Deployment{
						TypeMeta: metav1.TypeMeta{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
					},
					&v1.Service{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
					},
				},
				false,
			),
			Entry("All Objects exist",
				[]client.Object{
					&appsv1.Deployment{
						TypeMeta: metav1.TypeMeta{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
					},
					&v1.Service{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
					},
				},
				[]client.Object{
					&appsv1.Deployment{
						TypeMeta: metav1.TypeMeta{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
					},
					&v1.Service{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "foo",
							Namespace: "bar",
						},
					},
				},
				true,
			),
		)
	})
})

var _ = Describe("JSON logging args", func() {
	DescribeTable(
		"adds controller-runtime JSON logging arg only when enabled",
		func(jsonLog *bool, expected []string) {
			Expect(AddControllerRuntimeJSONLogArg(jsonLog, []string{"--existing"})).To(Equal(expected))
		},
		Entry("nil", nil, []string{"--existing"}),
		Entry("disabled", ptr.To(false), []string{"--existing"}),
		Entry("enabled", ptr.To(true), []string{"--existing", "--zap-devel=false"}),
	)

	DescribeTable(
		"adds scheduler JSON logging arg only when enabled",
		func(jsonLog *bool, expected []string) {
			Expect(AddSchedulerJSONLogArg(jsonLog, []string{"--existing"})).To(Equal(expected))
		},
		Entry("nil", nil, []string{"--existing"}),
		Entry("disabled", ptr.To(false), []string{"--existing"}),
		Entry("enabled", ptr.To(true), []string{"--existing", "--log-json"}),
	)
})

var _ = Describe("MergeAffinities", func() {
	It("should use globalAffinity when localAffinity is nil", func() {
		globalAffinity := &v1.Affinity{
			NodeAffinity: &v1.NodeAffinity{},
		}
		result := MergeAffinities(nil, globalAffinity, nil, false)
		Expect(result.NodeAffinity).To(Equal(globalAffinity.NodeAffinity))
		Expect(result.PodAntiAffinity).To(Equal(&v1.PodAntiAffinity{}))
	})

	It("should use localAffinity when globalAffinity is nil", func() {
		localAffinity := &v1.Affinity{
			NodeAffinity: &v1.NodeAffinity{},
		}
		result := MergeAffinities(localAffinity, nil, nil, false)
		Expect(result.NodeAffinity).To(Equal(localAffinity.NodeAffinity))
		Expect(result.PodAntiAffinity).To(Equal(&v1.PodAntiAffinity{}))
	})

	It("should prefer local NodeAffinity over global", func() {
		local := &v1.NodeAffinity{}
		global := &v1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: &v1.NodeSelector{}}
		localAffinity := &v1.Affinity{NodeAffinity: local}
		globalAffinity := &v1.Affinity{NodeAffinity: global}
		result := MergeAffinities(localAffinity, globalAffinity, nil, false)
		Expect(result.NodeAffinity).To(Equal(local))
	})

	It("should prefer global NodeAffinity when local is nil", func() {
		global := &v1.NodeAffinity{}
		localAffinity := &v1.Affinity{}
		globalAffinity := &v1.Affinity{NodeAffinity: global}
		result := MergeAffinities(localAffinity, globalAffinity, nil, false)
		Expect(result.NodeAffinity).To(Equal(global))
	})

	It("should prefer local PodAffinity over global", func() {
		local := &v1.PodAffinity{}
		global := &v1.PodAffinity{}
		localAffinity := &v1.Affinity{PodAffinity: local}
		globalAffinity := &v1.Affinity{PodAffinity: global}
		result := MergeAffinities(localAffinity, globalAffinity, nil, false)
		Expect(result.PodAffinity).To(Equal(local))
	})

	It("should prefer global PodAffinity when local is nil", func() {
		global := &v1.PodAffinity{}
		localAffinity := &v1.Affinity{}
		globalAffinity := &v1.Affinity{PodAffinity: global}
		result := MergeAffinities(localAffinity, globalAffinity, nil, false)
		Expect(result.PodAffinity).To(Equal(global))
	})

	customAntiAffinity := &v1.PodAntiAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution: []v1.PodAffinityTerm{
			{
				LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "custom-app"}},
				TopologyKey:   "topology.kubernetes.io/zone",
			},
		},
	}
	DescribeTable("should preserve configured PodAntiAffinity instead of adding default terms",
		func(localAffinity, globalAffinity *v1.Affinity, expected *v1.PodAntiAffinity) {
			localAffinity = localAffinity.DeepCopy()
			globalAffinity = globalAffinity.DeepCopy()
			originalLocal := localAffinity.DeepCopy()
			originalGlobal := globalAffinity.DeepCopy()
			want := expected.DeepCopy()

			result := MergeAffinities(localAffinity, globalAffinity, map[string]string{"app": "my-app"}, true)

			Expect(result.PodAntiAffinity).To(Equal(want))
			Expect(localAffinity).To(Equal(originalLocal))
			Expect(globalAffinity).To(Equal(originalGlobal))
		},
		Entry("local custom terms with global affinity unset",
			&v1.Affinity{PodAntiAffinity: customAntiAffinity}, nil, customAntiAffinity),
		Entry("global custom terms with local affinity unset",
			nil, &v1.Affinity{PodAntiAffinity: customAntiAffinity}, customAntiAffinity),
		Entry("local custom terms with global affinity empty",
			&v1.Affinity{PodAntiAffinity: customAntiAffinity}, &v1.Affinity{}, customAntiAffinity),
		Entry("global custom terms with local affinity empty",
			&v1.Affinity{}, &v1.Affinity{PodAntiAffinity: customAntiAffinity}, customAntiAffinity),
		Entry("local explicitly empty terms with global affinity unset",
			&v1.Affinity{PodAntiAffinity: &v1.PodAntiAffinity{}}, nil, &v1.PodAntiAffinity{}),
		Entry("global explicitly empty terms with local affinity unset",
			nil, &v1.Affinity{PodAntiAffinity: &v1.PodAntiAffinity{}}, &v1.PodAntiAffinity{}),
	)

	It("should add default preferred podAntiAffinity when both are nil and label exists", func() {
		labelMap := map[string]string{"app": "my-app"}
		localAffinity := &v1.Affinity{}
		globalAffinity := &v1.Affinity{}
		result := MergeAffinities(localAffinity, globalAffinity, labelMap, true)
		Expect(result.PodAntiAffinity).ToNot(BeNil())
		Expect(result.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution).To(HaveLen(1))
		Expect(result.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution[0].Weight).To(Equal(int32(100)))
		Expect(result.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution[0].PodAffinityTerm.LabelSelector.MatchLabels).To(Equal(labelMap))
		Expect(result.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution[0].PodAffinityTerm.TopologyKey).To(Equal("kubernetes.io/hostname"))
	})

	It("should add the default podAntiAffinity terms when both affinities are unset", func() {
		labelMap := map[string]string{"app": "my-app"}
		result := MergeAffinities(nil, nil, labelMap, true)
		Expect(result).ToNot(BeNil())
		Expect(result.PodAntiAffinity).ToNot(BeNil())
		defaultTerm := v1.PodAffinityTerm{
			LabelSelector: &metav1.LabelSelector{MatchLabels: labelMap},
			TopologyKey:   "kubernetes.io/hostname",
		}
		Expect(result.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution).To(ConsistOf(
			v1.WeightedPodAffinityTerm{Weight: 100, PodAffinityTerm: defaultTerm}))
		Expect(result.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution).To(ConsistOf(defaultTerm))
	})

	It("should not add the required default term unless requested", func() {
		result := MergeAffinities(nil, nil, map[string]string{"app": "my-app"}, false)
		Expect(result).ToNot(BeNil())
		Expect(result.PodAntiAffinity).ToNot(BeNil())
		Expect(result.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution).To(HaveLen(1))
		Expect(result.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution).To(BeEmpty())
	})

	nodeAffinity := &v1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: &v1.NodeSelector{}}
	DescribeTable("should add the default podAntiAffinity terms when only one affinity is set",
		func(localAffinity, globalAffinity *v1.Affinity) {
			result := MergeAffinities(localAffinity, globalAffinity, map[string]string{"app": "my-app"}, true)
			Expect(result.NodeAffinity).To(Equal(nodeAffinity))
			Expect(result.PodAntiAffinity).ToNot(BeNil())
			Expect(result.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution).To(HaveLen(1))
			Expect(result.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution).To(HaveLen(1))
		},
		Entry("global only", nil, &v1.Affinity{NodeAffinity: nodeAffinity}),
		Entry("local only", &v1.Affinity{NodeAffinity: nodeAffinity}, nil),
	)
})

var _ = Describe("PodDisruptionBudgetForKAIConfig", func() {
	It("creates PDB for multi-replica enabled service", func() {
		fakeKubeClient := fake.NewClientBuilder().Build()
		service := &kaiv1common.Service{
			PodDisruptionBudget: &kaiv1common.PodDisruptionBudget{
				Enabled:        ptr.To(true),
				MaxUnavailable: ptr.To(int32(1)),
			},
		}

		obj, err := PodDisruptionBudgetForKAIConfig(
			context.Background(),
			fakeKubeClient,
			"default",
			"admission",
			ptr.To(int32(2)),
			service,
		)
		Expect(err).To(BeNil())
		Expect(obj).ToNot(BeNil())
	})

	It("defaults maxUnavailable to 1 when omitted", func() {
		fakeKubeClient := fake.NewClientBuilder().Build()
		service := &kaiv1common.Service{
			PodDisruptionBudget: &kaiv1common.PodDisruptionBudget{
				Enabled: ptr.To(true),
			},
		}

		obj, err := PodDisruptionBudgetForKAIConfig(
			context.Background(),
			fakeKubeClient,
			"default",
			"admission",
			ptr.To(int32(2)),
			service,
		)
		Expect(err).To(BeNil())
		Expect(obj).ToNot(BeNil())
		pdb, ok := obj.(*policyv1.PodDisruptionBudget)
		Expect(ok).To(BeTrue())
		Expect(pdb.Spec.MaxUnavailable).ToNot(BeNil())
		Expect(pdb.Spec.MaxUnavailable.IntVal).To(Equal(int32(1)))
	})

	It("does not create PDB for single replica service", func() {
		fakeKubeClient := fake.NewClientBuilder().Build()
		service := &kaiv1common.Service{
			PodDisruptionBudget: &kaiv1common.PodDisruptionBudget{
				Enabled:        ptr.To(true),
				MaxUnavailable: ptr.To(int32(1)),
			},
		}

		obj, err := PodDisruptionBudgetForKAIConfig(
			context.Background(),
			fakeKubeClient,
			"default",
			"admission",
			ptr.To(int32(1)),
			service,
		)
		Expect(err).To(BeNil())
		Expect(obj).To(BeNil())
	})

})

var _ = Describe("EnsureExistingObjectOwnedByKAIConfig", func() {
	var kaiConfig *kaiv1.Config

	BeforeEach(func() {
		kaiConfig = &kaiv1.Config{
			TypeMeta: metav1.TypeMeta{
				APIVersion: kaiv1.GroupVersion.String(),
				Kind:       "Config",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name: "kai",
				UID:  "kai-uid",
			},
		}
	})

	It("ignores NotFound so the object can be created", func() {
		obj := &v1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "missing"}}
		err := EnsureExistingObjectOwnedByKAIConfig(
			errors.NewNotFound(v1.Resource("configmaps"), "missing"), obj, kaiConfig)
		Expect(err).NotTo(HaveOccurred())
	})

	It("returns other Get errors", func() {
		obj := &v1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "cm"}}
		err := EnsureExistingObjectOwnedByKAIConfig(
			fmt.Errorf("connection refused"), obj, kaiConfig)
		Expect(err).To(MatchError(ContainSubstring("connection refused")))
	})

	It("allows objects controlled by this Config", func() {
		obj := &v1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name: "cm",
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: kaiv1.GroupVersion.String(),
					Kind:       "Config",
					Name:       kaiConfig.Name,
					UID:        kaiConfig.UID,
					Controller: ptr.To(true),
				}},
			},
		}
		Expect(EnsureExistingObjectOwnedByKAIConfig(nil, obj, kaiConfig)).To(Succeed())
	})

	It("allows objects controlled by a previous Config with the same name", func() {
		obj := &v1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name: "cm",
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: kaiv1.GroupVersion.String(),
					Kind:       "Config",
					Name:       kaiConfig.Name,
					UID:        "deleted-config-uid",
					Controller: ptr.To(true),
				}},
			},
		}
		Expect(EnsureExistingObjectOwnedByKAIConfig(nil, obj, kaiConfig)).To(Succeed())
	})

	It("rejects objects controlled by a Config with a different name", func() {
		obj := &v1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name: "cm",
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: kaiv1.GroupVersion.String(),
					Kind:       "Config",
					Name:       "other-config",
					UID:        "other-config-uid",
					Controller: ptr.To(true),
				}},
			},
		}
		err := EnsureExistingObjectOwnedByKAIConfig(nil, obj, kaiConfig)
		Expect(err).To(MatchError(ContainSubstring("owned by Config/other-config")))
	})

	It("rejects unowned existing objects", func() {
		obj := &v1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "cm"}}
		err := EnsureExistingObjectOwnedByKAIConfig(nil, obj, kaiConfig)
		Expect(err).To(MatchError(ContainSubstring("already exists and is not owned by KAI Config")))
	})

	It("rejects objects controlled by another owner", func() {
		obj := &v1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name: "cm",
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: "apps/v1",
					Kind:       "Deployment",
					Name:       "other-app",
					UID:        "other-uid",
					Controller: ptr.To(true),
				}},
			},
		}
		err := EnsureExistingObjectOwnedByKAIConfig(nil, obj, kaiConfig)
		Expect(err).To(MatchError(ContainSubstring("owned by Deployment/other-app")))
	})
})

var _ = Describe("PodDisruptionBudgetImplementedServices", func() {
	It("only lists operands with operator-side PDB creation", func() {
		Expect(PodDisruptionBudgetImplementedServices).To(HaveLen(6))
		Expect(PodDisruptionBudgetImplemented("admission")).To(BeTrue())
		Expect(PodDisruptionBudgetImplemented("scheduler")).To(BeTrue())
		Expect(PodDisruptionBudgetImplemented("pod-grouper")).To(BeTrue())
		Expect(PodDisruptionBudgetImplemented("binder")).To(BeTrue())
		Expect(PodDisruptionBudgetImplemented("queue-controller")).To(BeTrue())
		Expect(PodDisruptionBudgetImplemented("podgroup-controller")).To(BeTrue())
		Expect(PodDisruptionBudgetImplemented("node-scale-adjuster")).To(BeFalse())
	})
})
