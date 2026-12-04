/*
Copyright 2026 NVIDIA CORPORATION
SPDX-License-Identifier: Apache-2.0
*/
package node_order

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	runtimeClient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/configurations/feature_flags"
	testcontext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/capacity"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd/queue"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/utils"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/wait"
	v2 "github.com/kai-scheduler/api/scheduling/v2"
)

func DescribePreferredNodeAffinitySpecs() bool {
	return Describe("Preferred Node Affinity", Ordered, Label("nightly"), func() {
		var (
			testCtx *testcontext.TestContext
		)

		BeforeAll(func(ctx context.Context) {
			testCtx = testcontext.GetConnectivity(ctx, Default)
			parentQueue := queue.CreateQueueObject("parent-"+utils.GenerateRandomK8sName(10), "")
			childQueue := queue.CreateQueueObject("test-queue-"+utils.GenerateRandomK8sName(10), parentQueue.Name)
			testCtx.InitQueues([]*v2.Queue{childQueue, parentQueue})
			capacity.SkipIfInsufficientClusterTopologyResources(testCtx.KubeClientset, []capacity.ResourceList{
				{PodCount: 2},
				{PodCount: 2},
			})

			// The default plugin list lives in kai-scheduler/api. Until that module is bumped,
			// the scheduler only scores preferred node affinity when the shard lists the plugin.
			Expect(feature_flags.EnableNodeAffinity(ctx, testCtx)).To(Succeed())
		})

		AfterAll(func(ctx context.Context) {
			Expect(feature_flags.DisableNodeAffinity(ctx, testCtx)).To(Succeed())
			testCtx.ClusterCleanup(ctx)
		})

		AfterEach(func(ctx context.Context) {
			testCtx.TestContextCleanup(ctx)
		})

		It("schedules the pod on the node that matches the preferred term", func(ctx context.Context) {
			nodes, err := testCtx.KubeClientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
			Expect(err).NotTo(HaveOccurred())
			idle, err := capacity.GetNodesIdleResources(testCtx.KubeClientset)
			Expect(err).NotTo(HaveOccurred())
			// Two free pods on the control node, so the preferred pod still fits there.
			// Without the plugin both pods pick that node.
			candidates := nodesWithRoomForTestPod(nodes.Items, idle, 2)
			if len(candidates) < 2 {
				Skip("need two schedulable nodes to test preferred node affinity")
			}

			controlPod := rd.CreatePodObject(testCtx.Queues[0], v1.ResourceRequirements{})
			controlPod, err = rd.CreatePod(ctx, testCtx.KubeClientset, controlPod)
			Expect(err).To(Succeed())
			wait.ForPodScheduled(ctx, testCtx.ControllerClient, controlPod)
			Expect(testCtx.ControllerClient.Get(ctx, runtimeClient.ObjectKeyFromObject(controlPod), controlPod)).To(Succeed())

			preferredNodeName := ""
			for _, node := range candidates {
				if node.Name != controlPod.Spec.NodeName {
					preferredNodeName = node.Name
					break
				}
			}
			if preferredNodeName == "" {
				Skip("control pod did not leave another node that can take the preferred pod")
			}

			pod := rd.CreatePodObject(testCtx.Queues[0], v1.ResourceRequirements{})
			pod.Spec.Affinity = &v1.Affinity{
				NodeAffinity: &v1.NodeAffinity{
					PreferredDuringSchedulingIgnoredDuringExecution: []v1.PreferredSchedulingTerm{{
						Weight: 100,
						Preference: v1.NodeSelectorTerm{
							MatchFields: []v1.NodeSelectorRequirement{{
								Key:      "metadata.name",
								Operator: v1.NodeSelectorOpIn,
								Values:   []string{preferredNodeName},
							}},
						},
					}},
				},
			}
			pod, err = rd.CreatePod(ctx, testCtx.KubeClientset, pod)
			Expect(err).To(Succeed())
			wait.ForPodScheduled(ctx, testCtx.ControllerClient, pod)
			Expect(testCtx.ControllerClient.Get(ctx, runtimeClient.ObjectKeyFromObject(pod), pod)).To(Succeed())
			Expect(pod.Spec.NodeName).To(Equal(preferredNodeName))
		})
	})
}

// nodesWithRoomForTestPod returns nodes a plain e2e pod can land on.
// Those pods tolerate the nvidia.com/gpu NoSchedule taint and nothing else.
func nodesWithRoomForTestPod(nodes []v1.Node, idle map[string]*capacity.ResourceList, podCount int) []v1.Node {
	request := &capacity.ResourceList{PodCount: podCount}
	var candidates []v1.Node
	for _, node := range nodes {
		nodeIdle := idle[node.Name]
		if node.Spec.Unschedulable || !nodeIsReady(node) || hasBlockingTaint(node) || nodeIdle == nil {
			continue
		}
		if !request.LessOrEqual(nodeIdle) {
			continue
		}
		candidates = append(candidates, node)
	}
	return candidates
}

func nodeIsReady(node v1.Node) bool {
	for _, condition := range node.Status.Conditions {
		if condition.Type == v1.NodeReady {
			return condition.Status == v1.ConditionTrue
		}
	}
	return false
}

func hasBlockingTaint(node v1.Node) bool {
	for _, taint := range node.Spec.Taints {
		if taint.Effect != v1.TaintEffectNoSchedule && taint.Effect != v1.TaintEffectNoExecute {
			continue
		}
		if taint.Key == "nvidia.com/gpu" {
			continue
		}
		return true
	}
	return false
}
