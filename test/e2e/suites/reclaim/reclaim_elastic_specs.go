/*
Copyright 2025 NVIDIA CORPORATION
SPDX-License-Identifier: Apache-2.0
*/
package reclaim

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"

	testcontext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/capacity"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd/pod_group"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd/queue"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/wait"
	"github.com/kai-scheduler/api/constants"
	v2 "github.com/kai-scheduler/api/scheduling/v2"
)

const (
	PodGroupLabelName = "pod-group-name"
)

func DescribeReclaimElasticSpecs() bool {
	return Describe("Reclaim with Elastic Jobs", Ordered, func() {
		var (
			testCtx            *testcontext.TestContext
			parentQueue        *v2.Queue
			reclaimeeQueue     *v2.Queue
			reclaimerQueue     *v2.Queue
			reclaimeeNamespace string
		)

		BeforeAll(func(ctx context.Context) {
			testCtx = testcontext.GetConnectivity(ctx, Default)
			capacity.SkipIfInsufficientClusterResources(testCtx.KubeClientset, &capacity.ResourceList{
				Gpu:      resource.MustParse("4"),
				PodCount: 5,
			})
		})

		AfterEach(func(ctx context.Context) {
			testCtx.ClusterCleanup(ctx)
		})

		It("Reclaim tasks from elastic jobs", func(ctx context.Context) {
			testCtx = testcontext.GetConnectivity(ctx, Default)
			parentQueue, reclaimeeQueue, reclaimerQueue = CreateQueues(4, 2, 2)
			testCtx.InitQueues([]*v2.Queue{parentQueue, reclaimeeQueue, reclaimerQueue})
			reclaimeeNamespace = queue.GetConnectedNamespaceToQueue(reclaimeeQueue)

			reclaimeePodRequirements := v1.ResourceRequirements{
				Limits: map[v1.ResourceName]resource.Quantity{
					constants.NvidiaGpuResource: resource.MustParse("1"),
				},
			}

			reclaimeePodgroup1, pods1 := pod_group.CreateWithPods(ctx, testCtx.KubeClientset, testCtx.KubeAiSchedClientset,
				"elastic-reclaimee-job-1", reclaimeeQueue, 2, nil, "",
				reclaimeePodRequirements)

			reclaimeePodgroup2, pods2 := pod_group.CreateWithPods(ctx, testCtx.KubeClientset, testCtx.KubeAiSchedClientset,
				"elastic-reclaimee-job-2", reclaimeeQueue, 2, nil, "",
				reclaimeePodRequirements)

			var preempteePods []*v1.Pod
			preempteePods = append(preempteePods, pods1...)
			preempteePods = append(preempteePods, pods2...)
			wait.ForPodsScheduled(ctx, testCtx.ControllerClient, reclaimeeNamespace, preempteePods)

			victimSelector := fmt.Sprintf("%s in (%s,%s)", PodGroupLabelName, reclaimeePodgroup1.Name, reclaimeePodgroup2.Name)
			originalVictims, err := testCtx.KubeClientset.CoreV1().Pods(reclaimeeNamespace).List(ctx, metav1.ListOptions{
				LabelSelector: victimSelector,
			})
			Expect(err).To(Succeed())
			Expect(originalVictims.Items).To(HaveLen(4))
			originalNodes := map[string]string{}
			for _, pod := range originalVictims.Items {
				Expect(pod.Spec.NodeName).NotTo(BeEmpty())
				originalNodes[string(pod.UID)] = pod.Spec.NodeName
			}

			reclaimerPodRequirements := v1.ResourceRequirements{
				Limits: map[v1.ResourceName]resource.Quantity{
					constants.NvidiaGpuResource: resource.MustParse("2"),
				},
			}

			reclaimerPod := rd.CreatePodObject(reclaimerQueue, reclaimerPodRequirements)
			reclaimerPod, err = rd.CreatePod(ctx, testCtx.KubeClientset, reclaimerPod)
			Expect(err).To(Succeed())
			wait.ForPodScheduled(ctx, testCtx.ControllerClient, reclaimerPod)

			// Evicting one whole job disrupts fewer jobs than taking one pod from each.
			wait.ForPodsWithCondition(ctx, testCtx.ControllerClient, func(watch.Event) bool {
				pods, err := testCtx.KubeClientset.CoreV1().Pods(reclaimeeNamespace).List(ctx, metav1.ListOptions{
					LabelSelector: victimSelector,
				})
				Expect(err).To(Succeed())
				if len(pods.Items) != 2 {
					return false
				}
				remainingByJob := map[string]int{}
				for _, pod := range pods.Items {
					originalNode, original := originalNodes[string(pod.UID)]
					if !original || pod.Spec.NodeName != originalNode || pod.Status.Phase != v1.PodRunning || pod.DeletionTimestamp != nil {
						return false
					}
					remainingByJob[pod.Labels[PodGroupLabelName]]++
				}
				first, second := remainingByJob[reclaimeePodgroup1.Name], remainingByJob[reclaimeePodgroup2.Name]
				return (first == 0 && second == 2) || (first == 2 && second == 0)
			})
		})

		It("Reclaim entire elastic job", func(ctx context.Context) {
			testCtx = testcontext.GetConnectivity(ctx, Default)
			parentQueue, reclaimeeQueue, reclaimerQueue = CreateQueues(2, 0, 2)
			reclaimeeQueue.Spec.Resources.GPU.OverQuotaWeight = 0
			testCtx.InitQueues([]*v2.Queue{parentQueue, reclaimeeQueue, reclaimerQueue})
			reclaimeeNamespace = queue.GetConnectedNamespaceToQueue(reclaimeeQueue)

			reclaimeePodRequirements := v1.ResourceRequirements{
				Limits: map[v1.ResourceName]resource.Quantity{
					constants.NvidiaGpuResource: resource.MustParse("1"),
				},
			}
			reclaimeePodGroup, reclaimeePods := pod_group.CreateWithPods(ctx, testCtx.KubeClientset, testCtx.KubeAiSchedClientset,
				"elastic-reclaimee-job", reclaimeeQueue, 2, nil, "",
				reclaimeePodRequirements)
			wait.ForPodsScheduled(ctx, testCtx.ControllerClient, reclaimeeNamespace, reclaimeePods)

			reclaimerPodRequirements := v1.ResourceRequirements{
				Limits: map[v1.ResourceName]resource.Quantity{
					constants.NvidiaGpuResource: resource.MustParse("2"),
				},
			}
			reclaimerPod := rd.CreatePodObject(reclaimerQueue, reclaimerPodRequirements)
			reclaimerPod, err := rd.CreatePod(ctx, testCtx.KubeClientset, reclaimerPod)
			Expect(err).To(Succeed())
			wait.ForPodScheduled(ctx, testCtx.ControllerClient, reclaimerPod)

			wait.ForPodsWithCondition(ctx, testCtx.ControllerClient, func(watch.Event) bool {
				pods, err := testCtx.KubeClientset.CoreV1().Pods(reclaimeeNamespace).List(ctx, metav1.ListOptions{
					LabelSelector: fmt.Sprintf("%s=%s", PodGroupLabelName, reclaimeePodGroup.Name),
				})
				Expect(err).To(Succeed())
				return len(pods.Items) == 0
			})
		})
	})
}
