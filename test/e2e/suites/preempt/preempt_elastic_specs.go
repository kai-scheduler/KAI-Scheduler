/*
Copyright 2025 NVIDIA CORPORATION
SPDX-License-Identifier: Apache-2.0
*/
package preempt

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/utils/pointer"

	testcontext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/capacity"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd/pod_group"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd/queue"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/utils"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/wait"
	"github.com/kai-scheduler/api/constants"
	v2 "github.com/kai-scheduler/api/scheduling/v2"
)

func DescribePreemptElasticSpecs() bool {
	return Describe("Priority Preemption with Elastic Jobs", Ordered, func() {
		var (
			testCtx      *testcontext.TestContext
			namespace    string
			lowPriority  string
			highPriority string
		)

		BeforeAll(func(ctx context.Context) {
			testCtx = testcontext.GetConnectivity(ctx, Default)
			capacity.SkipIfInsufficientClusterResources(testCtx.KubeClientset, &capacity.ResourceList{
				Gpu:      resource.MustParse("4"),
				PodCount: 5,
			})

			var err error
			lowPriority, highPriority, err = rd.CreatePreemptibleAndNonPriorityClass(ctx, testCtx.KubeClientset)
			Expect(err).To(Succeed())
		})

		AfterAll(func(ctx context.Context) {
			err := rd.DeleteAllE2EPriorityClasses(ctx, testCtx.ControllerClient)
			Expect(err).To(Succeed())
		})

		AfterEach(func(ctx context.Context) {
			testCtx.ClusterCleanup(ctx)
		})

		It("High priority elastic job preempts from low priority elastic jobs", func(ctx context.Context) {
			testCtx = testcontext.GetConnectivity(ctx, Default)
			parentQueue := queue.CreateQueueObject(utils.GenerateRandomK8sName(10), "")
			testQueue := queue.CreateQueueObject(utils.GenerateRandomK8sName(10), parentQueue.Name)
			testQueue.Spec.Resources.GPU.Quota = 4
			testQueue.Spec.Resources.GPU.Limit = 4
			namespace = queue.GetConnectedNamespaceToQueue(testQueue)
			testCtx.InitQueues([]*v2.Queue{testQueue, parentQueue})

			lowPodRequirements := v1.ResourceRequirements{
				Limits: map[v1.ResourceName]resource.Quantity{
					constants.NvidiaGpuResource: resource.MustParse("1"),
				},
			}

			podGroup1, pods1 := pod_group.CreateWithPods(ctx, testCtx.KubeClientset, testCtx.KubeAiSchedClientset,
				"elastic-job-low-1", testQueue, 2, pointer.String(lowPriority), "",
				lowPodRequirements)

			podGroup2, pods2 := pod_group.CreateWithPods(ctx, testCtx.KubeClientset, testCtx.KubeAiSchedClientset,
				"elastic-job-low-2", testQueue, 2, pointer.String(lowPriority), "",
				lowPodRequirements)

			var preempteePods []*v1.Pod
			preempteePods = append(preempteePods, pods1...)
			preempteePods = append(preempteePods, pods2...)
			wait.ForPodsScheduled(ctx, testCtx.ControllerClient, namespace, preempteePods)

			victimSelector := fmt.Sprintf("%s in (%s,%s)", rd.PodGroupLabelName, podGroup1.Name, podGroup2.Name)
			originalVictims, err := testCtx.KubeClientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
				LabelSelector: victimSelector,
			})
			Expect(err).To(Succeed())
			Expect(originalVictims.Items).To(HaveLen(4))
			originalNodes := map[string]string{}
			for _, pod := range originalVictims.Items {
				Expect(pod.Spec.NodeName).NotTo(BeEmpty())
				originalNodes[string(pod.UID)] = pod.Spec.NodeName
			}

			highPodRequirements := v1.ResourceRequirements{
				Limits: map[v1.ResourceName]resource.Quantity{
					constants.NvidiaGpuResource: resource.MustParse("2"),
				},
			}

			preemptorPod := rd.CreatePodObject(testQueue, highPodRequirements)
			preemptorPod.Labels[PriorityClassNameLabelName] = highPriority
			_, err = rd.CreatePod(ctx, testCtx.KubeClientset, preemptorPod)
			Expect(err).To(Succeed())
			wait.ForPodScheduled(ctx, testCtx.ControllerClient, preemptorPod)

			// Evicting one whole job disrupts fewer jobs than taking one pod from each.
			wait.ForPodsWithCondition(ctx, testCtx.ControllerClient, func(watch.Event) bool {
				pods, err := testCtx.KubeClientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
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
					remainingByJob[pod.Labels[rd.PodGroupLabelName]]++
				}
				first, second := remainingByJob[podGroup1.Name], remainingByJob[podGroup2.Name]
				return (first == 0 && second == 2) || (first == 2 && second == 0)
			})
		})

		It("High priority elastic job preempts entire elastic job", func(ctx context.Context) {
			testCtx = testcontext.GetConnectivity(ctx, Default)
			parentQueue := queue.CreateQueueObject(utils.GenerateRandomK8sName(10), "")
			testQueue := queue.CreateQueueObject(utils.GenerateRandomK8sName(10), parentQueue.Name)
			testQueue.Spec.Resources.GPU.Quota = 2
			testQueue.Spec.Resources.GPU.Limit = 2
			namespace = queue.GetConnectedNamespaceToQueue(testQueue)
			testCtx.InitQueues([]*v2.Queue{testQueue, parentQueue})

			lowPodRequirements := v1.ResourceRequirements{
				Limits: map[v1.ResourceName]resource.Quantity{
					constants.NvidiaGpuResource: resource.MustParse("1"),
				},
			}

			preempteePodGroup, preempteePods := pod_group.CreateWithPods(ctx, testCtx.KubeClientset,
				testCtx.KubeAiSchedClientset, "elastic-job-low-1", testQueue, 2,
				pointer.String(lowPriority), "", lowPodRequirements)
			wait.ForPodsScheduled(ctx, testCtx.ControllerClient, namespace, preempteePods)

			highPodRequirements := v1.ResourceRequirements{
				Limits: map[v1.ResourceName]resource.Quantity{
					constants.NvidiaGpuResource: resource.MustParse("2"),
				},
			}

			pod := rd.CreatePodObject(testQueue, highPodRequirements)
			pod.Labels[PriorityClassNameLabelName] = highPriority
			_, err := rd.CreatePod(ctx, testCtx.KubeClientset, pod)
			Expect(err).To(Succeed())
			wait.ForPodScheduled(ctx, testCtx.ControllerClient, pod)

			wait.ForPodsWithCondition(ctx, testCtx.ControllerClient, func(watch.Event) bool {
				pods, err := testCtx.KubeClientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
					LabelSelector: fmt.Sprintf("%s=%s", rd.PodGroupLabelName, preempteePodGroup.Name),
				})
				Expect(err).To(Succeed())
				return len(pods.Items) == 0
			})
		})
	})
}
