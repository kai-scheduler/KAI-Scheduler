// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim

import (
	"bytes"
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"

	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/constant"
	testcontext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/wait"
	"github.com/kai-scheduler/api/constants"
	v2 "github.com/kai-scheduler/api/scheduling/v2"
)

var _ = Describe("Reclaim when only a cordoned node has idle GPUs", func() {
	It("does not simulate scenarios on the strength of the cordoned node's GPUs", func(ctx context.Context) {
		testCtx := testcontext.GetConnectivity(ctx, Default)
		DeferCleanup(func(ctx context.Context) { testCtx.ClusterCleanup(ctx) })

		nodes, err := testCtx.KubeClientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
		Expect(err).To(Succeed())
		var gpuNodes []v1.Node
		for _, node := range nodes.Items {
			gpus := node.Status.Allocatable[constants.NvidiaGpuResource]
			if !node.Spec.Unschedulable && gpus.Value() > 1 {
				gpuNodes = append(gpuNodes, node)
			}
		}
		if len(gpuNodes) < 2 {
			Skip("requires two GPU nodes with at least two GPUs each")
		}
		cordonedNode, victimNodes := gpuNodes[0], gpuNodes[1:]
		cordonedNodeGPUs := cordonedNode.Status.Allocatable[constants.NvidiaGpuResource]

		totalGPUs, reclaimerQueueGPUs := float64(cordonedNodeGPUs.Value()), float64(cordonedNodeGPUs.Value())
		for _, node := range victimNodes {
			gpus := node.Status.Allocatable[constants.NvidiaGpuResource]
			totalGPUs += float64(gpus.Value())
			reclaimerQueueGPUs += float64(gpus.Value() - 1)
		}
		parent, victimQueue, reclaimerQueue := CreateQueues(totalGPUs, 0, reclaimerQueueGPUs)
		testCtx.InitQueues(append(testCtx.Queues, parent, victimQueue, reclaimerQueue))

		By("leaving one evictable GPU on every other GPU node, beside the reclaimer queue's own pods")
		var victims []*v1.Pod
		for _, node := range victimNodes {
			gpus := node.Status.Allocatable[constants.NvidiaGpuResource]
			createGPUPodOnNode(ctx, testCtx, reclaimerQueue, node.Name, gpus.Value()-1)
			victims = append(victims, createGPUPodOnNode(ctx, testCtx, victimQueue, node.Name, 1))
		}

		By("cordoning the node whose GPUs stay idle")
		setNodeUnschedulable(ctx, testCtx, cordonedNode.Name, true)
		DeferCleanup(func(ctx context.Context) { setNodeUnschedulable(ctx, testCtx, cordonedNode.Name, false) })

		simulated := map[string]string{"action": "reclaim", "state": "simulated"}
		exhausted := map[string]string{"action": "reclaim", "result": "generators_exhausted"}
		simulatedBefore := scenarioSearchCounter(ctx, testCtx, "kai_scenario_search_scenarios_total", simulated)
		exhaustedBefore := scenarioSearchCounter(ctx, testCtx, "kai_scenario_search_jobs_total", exhausted)

		reclaimer := rd.CreatePodObject(reclaimerQueue, v1.ResourceRequirements{
			Limits: v1.ResourceList{constants.NvidiaGpuResource: cordonedNodeGPUs},
		})
		reclaimer, err = rd.CreatePod(ctx, testCtx.KubeClientset, reclaimer)
		Expect(err).To(Succeed())

		By("waiting for reclaim to search for the reclaimer and find nothing")
		Eventually(func() float64 {
			return scenarioSearchCounter(ctx, testCtx, "kai_scenario_search_jobs_total", exhausted)
		}, time.Minute, time.Second).Should(BeNumerically(">", exhaustedBefore))

		By("checking that no victim is evicted and no scenario is simulated")
		Consistently(func(g Gomega) {
			for _, victim := range victims {
				pod, err := rd.GetPod(ctx, testCtx.KubeClientset, victim.Namespace, victim.Name)
				g.Expect(err).To(Succeed())
				g.Expect(pod.DeletionTimestamp).To(BeNil())
			}
			pod, err := rd.GetPod(ctx, testCtx.KubeClientset, reclaimer.Namespace, reclaimer.Name)
			g.Expect(err).To(Succeed())
			g.Expect(pod.Spec.NodeName).To(BeEmpty())
			g.Expect(scenarioSearchCounter(ctx, testCtx, "kai_scenario_search_scenarios_total", simulated)).
				To(BeNumerically("<=", simulatedBefore))
		}, 15*time.Second, time.Second).Should(Succeed())
	})
})

func createGPUPodOnNode(
	ctx context.Context, testCtx *testcontext.TestContext, q *v2.Queue, nodeName string, gpus int64,
) *v1.Pod {
	pod := rd.CreatePodObject(q, v1.ResourceRequirements{
		Limits: v1.ResourceList{constants.NvidiaGpuResource: *resource.NewQuantity(gpus, resource.DecimalSI)},
	})
	pod.Spec.Affinity = rd.NodeAffinity(nodeName, v1.NodeSelectorOpIn)
	pod, err := rd.CreatePod(ctx, testCtx.KubeClientset, pod)
	Expect(err).To(Succeed())
	wait.ForPodReady(ctx, testCtx.ControllerClient, pod)
	return pod
}

// scenarioSearchCounter sums the scheduler's counter family over the series that carry all of labels.
func scenarioSearchCounter(
	ctx context.Context, testCtx *testcontext.TestContext, family string, labels map[string]string,
) float64 {
	raw, err := testCtx.KubeClientset.CoreV1().Services(constant.SystemPodsNamespace).
		ProxyGet("http", "kai-scheduler-default", "http-metrics", "/metrics", nil).DoRaw(ctx)
	Expect(err).To(Succeed())
	parser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := parser.TextToMetricFamilies(bytes.NewReader(raw))
	Expect(err).To(Succeed())

	total := 0.0
	for _, metric := range families[family].GetMetric() {
		matched := 0
		for _, label := range metric.GetLabel() {
			if value, found := labels[label.GetName()]; found && value == label.GetValue() {
				matched++
			}
		}
		if matched == len(labels) {
			total += metric.GetCounter().GetValue()
		}
	}
	return total
}

func setNodeUnschedulable(ctx context.Context, testCtx *testcontext.TestContext, nodeName string, unschedulable bool) {
	Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
		node, err := testCtx.KubeClientset.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
		if err != nil {
			return err
		}
		node.Spec.Unschedulable = unschedulable
		_, err = testCtx.KubeClientset.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{})
		return err
	})).To(Succeed())
}
