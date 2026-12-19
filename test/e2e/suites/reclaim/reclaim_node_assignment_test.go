// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/configurations/feature_flags"
	testcontext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/capacity"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/wait"
	"github.com/kai-scheduler/api/constants"
	v2 "github.com/kai-scheduler/api/scheduling/v2"
)

const assignedQueueLabel = "kai.scheduler/assigned-queue"

var _ = Describe("Reclaim of squatters on assigned nodes", Ordered, func() {
	var (
		testCtx   *testcontext.TestContext
		ownedNode *v1.Node
		nodeGPUs  resource.Quantity
	)

	BeforeAll(func(ctx context.Context) {
		testCtx = testcontext.GetConnectivity(ctx, Default)
		ownedNode = findIdleGPUNode(ctx, testCtx)
		if ownedNode == nil {
			Skip("requires a schedulable GPU node with all of its GPUs idle")
		}
		nodeGPUs = ownedNode.Status.Allocatable[constants.NvidiaGpuResource]
		// Both queues deserve a full node. Without that much capacity their fair shares drop below
		// their quotas, and plain fair-share reclaim decides the outcome instead of the squatter rule.
		clusterGPUs := nodeGPUs.DeepCopy()
		clusterGPUs.Add(nodeGPUs)
		capacity.SkipIfInsufficientClusterResources(testCtx.KubeClientset, &capacity.ResourceList{Gpu: clusterGPUs})
	})

	AfterAll(func(ctx context.Context) {
		Expect(feature_flags.DisableNodeAssignment(ctx, testCtx)).To(Succeed())
	})

	AfterEach(func(ctx context.Context) {
		testCtx.ClusterCleanup(ctx)
		Expect(rd.UnLabelNode(ctx, testCtx.KubeClientset, ownedNode, assignedQueueLabel)).To(Succeed())
	})

	// Both leaf queues deserve a full node, so the squatter's queue is within its quota
	// and the regular in-quota protection would keep its pod.
	setUp := func(ctx context.Context) (ownerQueue *v2.Queue, squatter *v1.Pod) {
		gpus := float64(nodeGPUs.Value())
		parentQueue, ownerQueue, squatterQueue := CreateQueues(2*gpus, gpus, gpus)
		testCtx.InitQueues([]*v2.Queue{parentQueue, ownerQueue, squatterQueue})
		Expect(rd.LabelNode(ctx, testCtx.KubeClientset, ownedNode, assignedQueueLabel, ownerQueue.Name)).To(Succeed())

		By("pinning a preemptible pod of the other queue onto the owner's node")
		squatter = createPinnedPod(ctx, testCtx, squatterQueue, ownedNode.Name, nodeGPUs)
		wait.ForPodScheduled(ctx, testCtx.ControllerClient, squatter)
		return ownerQueue, squatter
	}

	It("keeps an in-quota squatter when reclaimInQuotaSquatters is off", func(ctx context.Context) {
		Expect(feature_flags.EnableNodeAssignment(ctx, testCtx, nil)).To(Succeed())
		ownerQueue, squatter := setUp(ctx)

		By("expanding the owner queue onto its node")
		reclaimer := createPinnedPod(ctx, testCtx, ownerQueue, ownedNode.Name, nodeGPUs)
		wait.ForPodUnschedulable(ctx, testCtx.ControllerClient, reclaimer)

		// The first unschedulable condition can come before a later cycle's reclaim, so watch a few cycles.
		Consistently(func(g Gomega) {
			pod, err := rd.GetPod(ctx, testCtx.KubeClientset, squatter.Namespace, squatter.Name)
			g.Expect(err).To(Succeed())
			g.Expect(pod.DeletionTimestamp).To(BeNil())
			pod, err = rd.GetPod(ctx, testCtx.KubeClientset, reclaimer.Namespace, reclaimer.Name)
			g.Expect(err).To(Succeed())
			g.Expect(pod.Spec.NodeName).To(BeEmpty())
		}, 20*time.Second, 2*time.Second).Should(Succeed())
	})

	It("reclaims an in-quota squatter from the owner's node when reclaimInQuotaSquatters is on", func(ctx context.Context) {
		Expect(feature_flags.EnableNodeAssignment(ctx, testCtx,
			map[string]string{"reclaimInQuotaSquatters": "true"})).To(Succeed())
		ownerQueue, squatter := setUp(ctx)

		By("expanding the owner queue onto its node")
		reclaimer := createPinnedPod(ctx, testCtx, ownerQueue, ownedNode.Name, nodeGPUs)

		Eventually(func() bool {
			_, err := rd.GetPod(ctx, testCtx.KubeClientset, squatter.Namespace, squatter.Name)
			return errors.IsNotFound(err)
		}, 2*time.Minute, time.Second).Should(BeTrue(), "squatter was not reclaimed")
		wait.ForPodScheduled(ctx, testCtx.ControllerClient, reclaimer)

		pod, err := rd.GetPod(ctx, testCtx.KubeClientset, reclaimer.Namespace, reclaimer.Name)
		Expect(err).To(Succeed())
		Expect(pod.Spec.NodeName).To(Equal(ownedNode.Name))
	})
})

func createPinnedPod(ctx context.Context, testCtx *testcontext.TestContext, q *v2.Queue, nodeName string,
	gpus resource.Quantity) *v1.Pod {
	pod := rd.CreatePodObject(q, v1.ResourceRequirements{
		Limits: v1.ResourceList{constants.NvidiaGpuResource: gpus},
	})
	pod.Spec.Affinity = rd.NodeAffinity(nodeName, v1.NodeSelectorOpIn)
	pod, err := rd.CreatePod(ctx, testCtx.KubeClientset, pod)
	Expect(err).To(Succeed())
	return pod
}

// findIdleGPUNode returns a schedulable, unassigned GPU node whose GPUs are all free, so a pod can take the whole node.
func findIdleGPUNode(ctx context.Context, testCtx *testcontext.TestContext) *v1.Node {
	nodes, err := testCtx.KubeClientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	Expect(err).To(Succeed())
	idle, err := capacity.GetNodesIdleResources(testCtx.KubeClientset)
	Expect(err).To(Succeed())
	for i, node := range nodes.Items {
		gpus := node.Status.Allocatable[constants.NvidiaGpuResource]
		_, assigned := node.Labels[assignedQueueLabel]
		if node.Spec.Unschedulable || assigned || gpus.Value() == 0 || idle[node.Name] == nil {
			continue
		}
		if idle[node.Name].Gpu.Cmp(gpus) == 0 {
			return &nodes.Items[i]
		}
	}
	return nil
}
