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

package cache

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	resourcev1alhpa3 "k8s.io/api/resource/v1alpha3"
	resourcev1beta1 "k8s.io/api/resource/v1beta1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	version "k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes/fake"
	faketesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings/testutil"
	featuregates "github.com/kai-scheduler/KAI-scheduler/pkg/common/feature_gates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	kubeaischedulerfake "github.com/kai-scheduler/api/client/clientset/versioned/fake"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func TestCache(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Test cache")
}

var _ = Describe("Cache", func() {
	Describe("New", func() {
		Context("Pod informer filtering", func() {
			It("should filter failed pods while keeping succeeded pods, without filtering by scheduler name", func() {
				kubeClient := fake.NewSimpleClientset()
				cache, err := New(&SchedulerCacheParams{
					KubeClient:         kubeClient,
					KAISchedulerClient: kubeaischedulerfake.NewSimpleClientset(),
					NodePoolParams:     &conf.SchedulingNodePoolParams{},
					DiscoveryClient:    kubeClient.Discovery(),
				})
				Expect(err).NotTo(HaveOccurred())

				stopCh := make(chan struct{})
				defer close(stopCh)
				cache.Run(stopCh)
				cache.WaitForCacheSync(stopCh)

				podSelectors := []string{}
				nonPodSelectors := map[string][]string{}
				for _, action := range kubeClient.Actions() {
					switch typedAction := action.(type) {
					case faketesting.ListAction:
						selector := typedAction.GetListRestrictions().Fields.String()
						if action.GetResource().Resource == "pods" {
							podSelectors = append(podSelectors, selector)
						} else if selector != "" {
							nonPodSelectors[action.GetResource().Resource] = append(nonPodSelectors[action.GetResource().Resource], selector)
						}
					case faketesting.WatchAction:
						selector := typedAction.GetWatchRestrictions().Fields.String()
						if action.GetResource().Resource == "pods" {
							podSelectors = append(podSelectors, selector)
						} else if selector != "" {
							nonPodSelectors[action.GetResource().Resource] = append(nonPodSelectors[action.GetResource().Resource], selector)
						}
					}
				}

				Expect(podSelectors).NotTo(BeEmpty())
				for _, selector := range podSelectors {
					Expect(selector).To(ContainSubstring("status.phase!=Failed"))
					Expect(selector).NotTo(ContainSubstring("status.phase!=Succeeded"))
					Expect(selector).NotTo(ContainSubstring("spec.schedulerName"))
				}
				Expect(nonPodSelectors).To(BeEmpty())
			})
		})

		Context("DRA Feature Gate", func() {
			DescribeTable("should record DRA availability based on Kubernetes version and resource API availability",
				func(serverMajor, serverMinor string, resourceGroupVersions []string, expectDRAAvailable bool) {
					fakeClient := fake.NewClientset()
					fakeClient.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{
						Major: serverMajor,
						Minor: serverMinor,
					}

					for _, groupVersion := range resourceGroupVersions {
						fakeClient.Resources = append(fakeClient.Resources, &metav1.APIResourceList{GroupVersion: groupVersion})
					}

					params := &SchedulerCacheParams{
						KubeClient:         fakeClient,
						KAISchedulerClient: kubeaischedulerfake.NewSimpleClientset(),
						NodePoolParams:     &conf.SchedulingNodePoolParams{},
						DiscoveryClient:    fakeClient.Discovery(),
					}

					cache, err := New(params)

					Expect(err).NotTo(HaveOccurred())
					Expect(cache).NotTo(BeNil())
					Expect(featuregates.DynamicResourcesEnabled()).To(Equal(expectDRAAvailable))
				},
				Entry("compatible version (1.32) with resource API should enable DRA", "1", "32", []string{resourcev1beta1.SchemeGroupVersion.String()}, true),
				Entry("compatible version (1.32) without resource API should not enable DRA", "1", "32", []string{}, false),
				Entry("incompatible version (1.25) with resource API should not enable DRA", "1", "25", []string{resourcev1beta1.SchemeGroupVersion.String()}, false),
				Entry("incompatible version (1.25) without resource API should not enable DRA", "1", "25", []string{}, false),
				Entry("edge case version (1.31) with resource API should not enable DRA", "1", "31", []string{resourcev1alhpa3.SchemeGroupVersion.String()}, false),
				Entry("higher compatible version (1.35) with resource API should enable DRA", "1", "34", []string{resourcev1.SchemeGroupVersion.String()}, true),
			)
		})

		Context("Pod informer transform", func() {
			It("should strip unused pod fields while preserving scheduler-relevant data", func() {
				pod := &v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "pod-1",
						Namespace: "namespace-1",
						// A missing Pod UID must fail locally before enqueue.
						Labels: map[string]string{
							"app": "test",
						},
						Annotations: map[string]string{
							"runai/shared-gpu-configmap": "shared-gpu-configmap-prefix",
						},
					},
					Spec: v1.PodSpec{
						NodeName:          "node-1",
						PriorityClassName: "priority-class-1",
						Priority:          ptr.To(int32(7)),
						SchedulerName:     "kai-scheduler",
						RestartPolicy:     v1.RestartPolicyAlways,
						NodeSelector:      map[string]string{"kai.scheduler/node-pool": "pool-a"},
						SchedulingGates:   []v1.PodSchedulingGate{{Name: "gate-1"}},
						RuntimeClassName:  ptr.To("nvidia"),
						Overhead:          v1.ResourceList{v1.ResourceCPU: resource.MustParse("100m")},
						Affinity: &v1.Affinity{
							NodeAffinity: &v1.NodeAffinity{
								RequiredDuringSchedulingIgnoredDuringExecution: &v1.NodeSelector{
									NodeSelectorTerms: []v1.NodeSelectorTerm{{
										MatchExpressions: []v1.NodeSelectorRequirement{{
											Key:      "kai.scheduler/node-pool",
											Operator: v1.NodeSelectorOpIn,
											Values:   []string{"pool-a"},
										}},
									}},
								},
							},
						},
						Tolerations: []v1.Toleration{{
							Key:      "kai.scheduler/node-pool",
							Operator: v1.TolerationOpEqual,
							Value:    "pool-a",
							Effect:   v1.TaintEffectNoSchedule,
						}},
						TopologySpreadConstraints: []v1.TopologySpreadConstraint{{
							MaxSkew:           1,
							TopologyKey:       "topology.kubernetes.io/zone",
							WhenUnsatisfiable: v1.DoNotSchedule,
						}},
						Volumes: []v1.Volume{
							{
								Name: "config-volume",
								VolumeSource: v1.VolumeSource{
									ConfigMap: &v1.ConfigMapVolumeSource{
										LocalObjectReference: v1.LocalObjectReference{Name: "config-map"},
									},
								},
							},
							{
								Name: "pvc-volume",
								VolumeSource: v1.VolumeSource{
									PersistentVolumeClaim: &v1.PersistentVolumeClaimVolumeSource{
										ClaimName: "claim-1",
									},
								},
							},
						},
						InitContainers: []v1.Container{{
							Name:  "init-1",
							Image: "busybox:latest",
							Ports: []v1.ContainerPort{{Name: "http", HostPort: 3000, ContainerPort: 80}},
							Env: []v1.EnvVar{
								{Name: "BIG_VALUE", Value: strings.Repeat("x", 1024)},
								{
									Name: "CONFIG_REF",
									ValueFrom: &v1.EnvVarSource{
										ConfigMapKeyRef: &v1.ConfigMapKeySelector{
											LocalObjectReference: v1.LocalObjectReference{Name: "env-config"},
											Key:                  "value",
										},
									},
								},
							},
							EnvFrom: []v1.EnvFromSource{{
								ConfigMapRef: &v1.ConfigMapEnvSource{
									LocalObjectReference: v1.LocalObjectReference{Name: "env-from-config"},
								},
							}},
							Resources: v1.ResourceRequirements{
								Requests: v1.ResourceList{v1.ResourceCPU: resource.MustParse("500m")},
							},
							VolumeMounts: []v1.VolumeMount{{Name: "config-volume", MountPath: "/config"}},
						}},
						Containers: []v1.Container{{
							Name:  "main",
							Image: "busybox:latest",
							Ports: []v1.ContainerPort{{Name: "http", HostPort: 4000, ContainerPort: 8080}},
							Env: []v1.EnvVar{
								{Name: "BIG_VALUE", Value: strings.Repeat("y", 1024)},
								{
									Name: "CONFIG_REF",
									ValueFrom: &v1.EnvVarSource{
										ConfigMapKeyRef: &v1.ConfigMapKeySelector{
											LocalObjectReference: v1.LocalObjectReference{Name: "env-config"},
											Key:                  "value",
										},
									},
								},
							},
							EnvFrom: []v1.EnvFromSource{{
								ConfigMapRef: &v1.ConfigMapEnvSource{
									LocalObjectReference: v1.LocalObjectReference{Name: "env-from-config"},
								},
							}},
							Resources: v1.ResourceRequirements{
								Requests: v1.ResourceList{v1.ResourceCPU: resource.MustParse("1000m")},
							},
							VolumeMounts: []v1.VolumeMount{{Name: "config-volume", MountPath: "/config"}},
						}},
						EphemeralContainers: []v1.EphemeralContainer{{
							EphemeralContainerCommon: v1.EphemeralContainerCommon{
								Name:  "debugger",
								Image: "busybox:latest",
								Env: []v1.EnvVar{
									{Name: "BIG_VALUE", Value: strings.Repeat("z", 1024)},
									{
										Name: "CONFIG_REF",
										ValueFrom: &v1.EnvVarSource{
											ConfigMapKeyRef: &v1.ConfigMapKeySelector{
												LocalObjectReference: v1.LocalObjectReference{Name: "env-config"},
												Key:                  "value",
											},
										},
									},
								},
								EnvFrom: []v1.EnvFromSource{{
									ConfigMapRef: &v1.ConfigMapEnvSource{
										LocalObjectReference: v1.LocalObjectReference{Name: "env-from-config"},
									},
								}},
								VolumeMounts: []v1.VolumeMount{{Name: "config-volume", MountPath: "/debug-config"}},
							},
						}},
					},
				}

				cache, stopCh := setupCacheWithObjects(true, []runtime.Object{pod})
				defer close(stopCh)

				storedPod, err := cache.(*SchedulerCache).KubeInformerFactory().Core().V1().Pods().Lister().
					Pods(pod.Namespace).Get(pod.Name)
				Expect(err).NotTo(HaveOccurred())
				Expect(storedPod.ManagedFields).To(BeNil())
				Expect(storedPod.Spec.Containers).To(HaveLen(1))
				Expect(storedPod.Spec.Containers[0].Env).To(HaveLen(1))
				Expect(storedPod.Spec.Containers[0].Env[0].Name).To(Equal("CONFIG_REF"))
				Expect(storedPod.Spec.Containers[0].Env[0].ValueFrom).NotTo(BeNil())
				Expect(storedPod.Spec.Containers[0].Env[0].ValueFrom.ConfigMapKeyRef).NotTo(BeNil())
				Expect(storedPod.Spec.Containers[0].Env[0].Value).To(BeEmpty())
				Expect(storedPod.Spec.Containers[0].EnvFrom).To(HaveLen(1))
				Expect(storedPod.Spec.Containers[0].VolumeMounts).To(HaveLen(1))
				Expect(storedPod.Spec.Containers[0].Ports).To(HaveLen(1))
				Expect(storedPod.Spec.Containers[0].Ports[0].HostPort).To(Equal(int32(4000)))
				Expect(storedPod.Spec.InitContainers).To(HaveLen(1))
				Expect(storedPod.Spec.InitContainers[0].Env).To(HaveLen(1))
				Expect(storedPod.Spec.InitContainers[0].Env[0].Name).To(Equal("CONFIG_REF"))
				Expect(storedPod.Spec.InitContainers[0].Ports[0].HostPort).To(Equal(int32(3000)))
				Expect(storedPod.Spec.EphemeralContainers).To(HaveLen(1))
				Expect(storedPod.Spec.EphemeralContainers[0].Env).To(HaveLen(1))
				Expect(storedPod.Spec.EphemeralContainers[0].Env[0].Name).To(Equal("CONFIG_REF"))
				Expect(storedPod.Spec.EphemeralContainers[0].VolumeMounts).To(HaveLen(1))
				Expect(storedPod.Spec.Volumes).To(HaveLen(2))
				Expect(storedPod.Spec.Affinity).NotTo(BeNil())
				Expect(storedPod.Spec.NodeSelector).To(HaveKeyWithValue("kai.scheduler/node-pool", "pool-a"))
				Expect(storedPod.Spec.Tolerations).To(HaveLen(1))
				Expect(storedPod.Spec.TopologySpreadConstraints).To(HaveLen(1))
				Expect(storedPod.Spec.PriorityClassName).To(Equal("priority-class-1"))
				Expect(storedPod.Spec.Priority).NotTo(BeNil())
				Expect(storedPod.Spec.SchedulingGates).To(HaveLen(1))
				Expect(storedPod.Spec.RuntimeClassName).NotTo(BeNil())
				Expect(*storedPod.Spec.RuntimeClassName).To(Equal("nvidia"))
			})
		})
	})
	Describe("Bind", func() {
		It("exposes zones and memory groups immediately and transmits the same placement to the binder", func() {
			pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "group-owner", Namespace: "ns", UID: types.UID("owner")}}
			schedulerCache, wire, _ := setupBindingCache(pod)
			task := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap())
			groups := []schedulingv1alpha2.NUMAMemoryGroupPlacement{{MemoryNodes: []string{"node-0", "node-1"}, Amount: v1.ResourceList{v1.ResourceMemory: resource.MustParse("120Gi")}}}
			zones := []schedulingv1alpha2.NUMAZonePlacement{{Zone: "node-0", Amount: v1.ResourceList{v1.ResourceCPU: resource.MustParse("2")}}}
			Expect(schedulerCache.createBindRequest(task, "node-1", nil, NUMAPrediction{Zones: zones, MemoryGroups: groups})).To(Succeed())
			local, err := wire.Client.List(labels.Everything())
			Expect(err).NotTo(HaveOccurred())
			Expect(local).To(HaveLen(1))
			Expect(local[0].Spec.PredictedNUMAMemoryGroups).To(Equal(groups))
			Expect(local[0].Spec.PredictedNUMAZones).To(Equal(zones))
			Eventually(func(g Gomega) {
				request, err := wire.Match(pod)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(request.Spec.PredictedNUMAMemoryGroups).To(Equal(groups))
				g.Expect(request.Spec.PredictedNUMAZones).To(Equal(zones))
			}).Should(Succeed())
			for _, action := range schedulerCache.kubeAiSchedulerClient.(*kubeaischedulerfake.Clientset).Actions() {
				Expect(action.GetResource().Resource).NotTo(Equal("bindrequests"))
			}
		})

		It("replaces a pending decision from the next cycle and retires only terminal failures", func() {
			pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "job", Namespace: "ns", UID: "owner"}}
			other := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "ns", UID: "second"}}
			cache, wire, ctx := setupBindingCache(pod, other, &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}}, &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-2"}})
			task := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap())
			Expect(cache.Bind(task, "node-1", nil, NUMAPrediction{})).To(Succeed())
			Expect(cache.Bind(pod_info.NewTaskInfo(other, resource_info.NewResourceVectorMap()), "node-1", nil, NUMAPrediction{})).To(Succeed())
			Eventually(func() *schedulingv1alpha2.BindRequest { return wire.Server.Get(pod.UID) }).ShouldNot(BeNil())
			snapshot, err := cache.Snapshot()
			Expect(err).NotTo(HaveOccurred())
			Expect(snapshot.BindRequests.GetBindRequestForPod(pod).BindRequest.Spec.SelectedNode).To(Equal("node-1"))
			Expect(cache.Bind(task, "node-2", map[string]string{"key": "new"}, NUMAPrediction{})).To(Succeed())
			Eventually(func(g Gomega) {
				r, err := wire.Match(pod)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(r.Spec.SelectedNode).To(Equal("node-2"))
				g.Expect(r.Annotations).To(HaveKeyWithValue("key", "new"))
				g.Expect(r.Generation).To(Equal(int64(2)))
			}).Should(Succeed())
			go wire.Server.Run(ctx, func(_ context.Context, r *schedulingv1alpha2.BindRequest) time.Duration {
				if r.Spec.PodName == pod.Name {
					r.Status.Phase = schedulingv1alpha2.BindRequestPhaseFailed
				}
				return 0
			})
			Eventually(func(g Gomega) {
				r, err := wire.Match(pod)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(r.Status.Phase).To(Equal(schedulingv1alpha2.BindRequestPhaseFailed))
			}).Should(Succeed())
			snapshot, err = cache.Snapshot()
			Expect(err).NotTo(HaveOccurred())
			Expect(snapshot.BindRequests.GetBindRequestForPod(pod)).To(BeNil())
			Expect(snapshot.BindRequests.GetBindRequestForPod(other)).NotTo(BeNil())
			Eventually(func() *schedulingv1alpha2.BindRequest { return wire.Server.Get(pod.UID) }).Should(BeNil())
			Expect(wire.Server.Get(other.UID)).NotTo(BeNil())
		})
		It("allows reselection after the target node disappears", func() {
			pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "job", Namespace: "ns", UID: "owner"}, Status: v1.PodStatus{Phase: v1.PodPending}}
			cache, wire, _ := setupBindingCache(pod, &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "live"}})
			task := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap())
			Expect(cache.Bind(task, "gone", nil, NUMAPrediction{})).To(Succeed())
			Eventually(func() *schedulingv1alpha2.BindRequest { return wire.Server.Get(pod.UID) }).ShouldNot(BeNil())
			snapshot, err := cache.Snapshot()
			Expect(err).NotTo(HaveOccurred())
			Expect(snapshot.BindRequests.GetBindRequestForPod(pod)).To(BeNil())
			Expect(cache.Bind(task, "live", nil, NUMAPrediction{})).To(Succeed())
			Eventually(func(g Gomega) {
				r, err := wire.Match(pod)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(r.Spec.SelectedNode).To(Equal("live"))
			}).Should(Succeed())
		})
		Context("failure to bind", func() {
			It("returns a submission error for an invalid placement", func() {
				objects := []runtime.Object{
					&v1.Node{
						ObjectMeta: metav1.ObjectMeta{
							Name: "node-1",
						},
					},
				}
				cache, _, _ := setupBindingCache(objects...)
				pod := &v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "pod-1",
						Namespace: "namespace-1",
						// A missing Pod UID must fail locally before enqueue.
					},
					Spec: v1.PodSpec{
						Containers: []v1.Container{
							{
								Name: "container-1",
								Resources: v1.ResourceRequirements{
									Requests: v1.ResourceList{
										"cpu":            resource.MustParse("2000m"),
										"memory":         resource.MustParse("5Gi"),
										"nvidia.com/gpu": resource.MustParse("2"),
									},
								},
							},
						},
					},
					Status: v1.PodStatus{
						Phase: v1.PodPending,
					},
				}

				taskInfo := pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap())

				err := cache.Bind(taskInfo, "node-1", map[string]string{}, NUMAPrediction{})
				Expect(err).To(HaveOccurred())
			})
		})
	})

	Describe("Stale binding cleanup", func() {
		newPod := func(name string) *v1.Pod {
			return &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "namespace-1", UID: types.UID(name)}, Status: v1.PodStatus{Phase: v1.PodPending}}
		}
		failed := func(pod *v1.Pod) *schedulingv1alpha2.BindRequest {
			return &schedulingv1alpha2.BindRequest{
				ObjectMeta: metav1.ObjectMeta{Name: "bind-" + pod.Name, Namespace: pod.Namespace},
				Spec:       schedulingv1alpha2.BindRequestSpec{PodName: pod.Name, SelectedNode: "node-1", BackoffLimit: ptr.To(int32(1))},
				Status:     schedulingv1alpha2.BindRequestStatus{Phase: schedulingv1alpha2.BindRequestPhaseFailed, FailedAttempts: 1},
			}
		}
		It("removes a failed request on both sides", func() {
			pod := newPod("pod-1")
			cache, wire, ctx := setupBindingCache(pod, &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}})
			go wire.Server.Run(ctx, func(_ context.Context, r *schedulingv1alpha2.BindRequest) time.Duration {
				r.Status = failed(pod).Status
				return 0
			})
			Expect(wire.Submit(pod, failed(pod))).To(Succeed())
			Eventually(func(g Gomega) {
				r, err := wire.Match(pod)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(r.Status).To(Equal(failed(pod).Status))
			}).Should(Succeed())
			snapshot, err := cache.Snapshot()
			Expect(err).NotTo(HaveOccurred())
			Expect(snapshot.FailedBindRequestsForShard).To(HaveLen(1))
			Expect(wire.Client.List(labels.Everything())).To(BeEmpty())
			Eventually(func() *schedulingv1alpha2.BindRequest { return wire.Server.Get(pod.UID) }).Should(BeNil())
			Eventually(wire.Client.PendingRemovals).Should(BeEmpty())
		})
		It("retires only the stale request and preserves the live decision", func() {
			live, missing := newPod("pod-1"), newPod("pod-2")
			cache, wire, _ := setupBindingCache(live, &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}})
			for _, pod := range []*v1.Pod{live, missing} {
				Expect(wire.Submit(pod, failed(pod))).To(Succeed())
				Eventually(func() *schedulingv1alpha2.BindRequest { return wire.Server.Get(pod.UID) }).ShouldNot(BeNil())
			}
			snapshot, err := cache.Snapshot()
			Expect(err).NotTo(HaveOccurred())
			Expect(snapshot.BindRequests).To(HaveLen(1))
			Eventually(func() *schedulingv1alpha2.BindRequest { return wire.Server.Get(missing.UID) }).Should(BeNil())
			_, err = wire.Match(live)
			Expect(err).NotTo(HaveOccurred())
		})
		It("leaves stale requests untouched when the scheduler runs no actions", func() {
			pod := newPod("pod-1")
			cache, wire, ctx := setupBindingCacheMode(true)
			go wire.Server.Run(ctx, func(_ context.Context, r *schedulingv1alpha2.BindRequest) time.Duration {
				r.Status = failed(pod).Status
				return 0
			})
			Expect(wire.Submit(pod, failed(pod))).To(Succeed())
			Eventually(func(g Gomega) {
				r, err := wire.Match(pod)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(r.Status).To(Equal(failed(pod).Status))
			}).Should(Succeed())
			_, err := cache.Snapshot()
			Expect(err).NotTo(HaveOccurred())
			Expect(cache.RecordJobStatusEvent(&podgroup_info.PodGroupInfo{Name: "job"}, nil)).To(Succeed())
			_, err = wire.Match(pod)
			Expect(err).NotTo(HaveOccurred())
			Expect(wire.Client.PendingRemovals()).To(BeEmpty())

		})
		It("reports every unacknowledged removal when the stream fails", func() {
			cache, wire, _ := setupBindingCache()
			pods := []*v1.Pod{newPod("pod-1"), newPod("pod-2")}
			for _, pod := range pods {
				Expect(wire.Submit(pod, failed(pod))).To(Succeed())
				Eventually(func() *schedulingv1alpha2.BindRequest { return wire.Server.Get(pod.UID) }).ShouldNot(BeNil())
			}
			// Lose the stream after the snapshot has read the requests, before it can deliver the removals.
			requests, err := wire.Client.List(labels.Everything())
			Expect(err).NotTo(HaveOccurred())
			Expect(requests).To(HaveLen(2))
			wire.StopServer()
			Eventually(wire.Client.Ready).Should(BeFalse())
			for _, r := range requests {
				wire.Client.Forget(r)
			}
			_, err = cache.Snapshot()
			Expect(err).To(MatchError(ContainSubstring("waiting for binder replay")))
			Expect(wire.Client.PendingRemovals()).To(ConsistOf(
				types.NamespacedName{Namespace: "namespace-1", Name: "bind-pod-1"},
				types.NamespacedName{Namespace: "namespace-1", Name: "bind-pod-2"}))
			for _, pod := range pods {
				Expect(wire.Server.Get(pod.UID)).NotTo(BeNil())
			}
		})
	})
})

func expectNoClusterWrites(actions []faketesting.Action) {
	for _, action := range actions {
		switch action.GetVerb() {
		case "create", "update", "patch", "delete":
			Fail(fmt.Sprintf("unexpected %s %s", action.GetVerb(), action.GetResource().Resource))
		}
	}
}

func setupCacheWithObjects(snapshot bool, objects []runtime.Object, kaiSchedulerObjects ...runtime.Object) (Cache, chan struct{}) {
	kubeClient := fake.NewSimpleClientset(objects...)
	kubeAiSchedulerClient := kubeaischedulerfake.NewSimpleClientset(kaiSchedulerObjects...)

	cache, err := New(&SchedulerCacheParams{
		KubeClient:            kubeClient,
		KAISchedulerClient:    kubeAiSchedulerClient,
		NodePoolParams:        &conf.SchedulingNodePoolParams{},
		FullHierarchyFairness: true,
		DiscoveryClient:       kubeClient.Discovery(),
	})
	Expect(err).NotTo(HaveOccurred())

	stopCh := make(chan struct{})
	cache.Run(stopCh)
	cache.WaitForCacheSync(stopCh)

	if snapshot {
		_, err := cache.Snapshot()
		Expect(err).NotTo(HaveOccurred())
	}

	return cache, stopCh
}

func setupBindingCache(objects ...runtime.Object) (*SchedulerCache, *testutil.Link, context.Context) {
	return setupBindingCacheMode(false, objects...)
}
func setupBindingCacheMode(noActions bool, objects ...runtime.Object) (*SchedulerCache, *testutil.Link, context.Context) {
	kube := fake.NewSimpleClientset(objects...)
	wire := testutil.New()
	stop := make(chan struct{})
	DeferCleanup(func() { close(stop) })
	ctx := wait.ContextForChannel(stop)
	cache, err := New(&SchedulerCacheParams{
		NoActions: noActions, BindingClient: wire.Client, KubeClient: kube, KAISchedulerClient: kubeaischedulerfake.NewSimpleClientset(),
		NodePoolParams: &conf.SchedulingNodePoolParams{}, FullHierarchyFairness: true, DiscoveryClient: kube.Discovery(),
	})
	Expect(err).NotTo(HaveOccurred())
	if noActions {
		DeferCleanup(func() {
			expectNoClusterWrites(append(kube.Actions(), cache.(*SchedulerCache).kubeAiSchedulerClient.(*kubeaischedulerfake.Clientset).Actions()...))
		})
	}
	wire.StartServer(ctx)
	cache.Run(stop)
	cache.WaitForCacheSync(stop)
	Eventually(wire.Client.Ready).Should(BeTrue())
	return cache.(*SchedulerCache), wire, ctx
}
