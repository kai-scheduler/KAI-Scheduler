// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package nodeaffinity

import (
	"sync"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/cluster_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	k8splugins "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/plugins"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/scores"
)

const (
	zoneLabel = "topology.kubernetes.io/zone"
	diskLabel = "disk"
)

func TestPreferredNodeAffinity(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "preferred node affinity")
}

var _ = Describe("Preferred Node Affinity", func() {
	// 10 * K8sPlugins equals NominatedNode, so a full match must stay strictly below it.
	maxScore := float64(scores.MaxHighDensity * scores.K8sPlugins)

	It("scores zero when the pod has no preferred terms", func() {
		nodes := []*v1.Node{labeledNode("node-a", map[string]string{zoneLabel: "a"})}
		scoresByNode := scoreTask(taskWithAffinity(nil), nodes)
		Expect(scoresByNode).To(Equal(map[string]float64{"node-a": 0}))
	})

	It("scores zero when the pod only has required node affinity", func() {
		nodes := []*v1.Node{labeledNode("node-a", map[string]string{zoneLabel: "a"})}
		task := taskWithAffinity(&v1.Affinity{
			NodeAffinity: &v1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &v1.NodeSelector{
					NodeSelectorTerms: []v1.NodeSelectorTerm{{
						MatchExpressions: []v1.NodeSelectorRequirement{{
							Key:      zoneLabel,
							Operator: v1.NodeSelectorOpIn,
							Values:   []string{"a"},
						}},
					}},
				},
			},
		})
		Expect(scoreTask(task, nodes)).To(Equal(map[string]float64{"node-a": 0}))
	})

	It("scores zero when preferred terms are empty", func() {
		nodes := []*v1.Node{labeledNode("node-a", map[string]string{zoneLabel: "a"})}
		task := taskWithAffinity(&v1.Affinity{
			NodeAffinity: &v1.NodeAffinity{
				PreferredDuringSchedulingIgnoredDuringExecution: []v1.PreferredSchedulingTerm{},
			},
		})
		scoresByNode := scoreTask(task, nodes)
		Expect(scoresByNode).To(Equal(map[string]float64{"node-a": 0}))
	})

	It("scores every node zero when no preferred term matches", func() {
		nodes := []*v1.Node{
			labeledNode("node-a", map[string]string{zoneLabel: "a"}),
			labeledNode("node-b", map[string]string{zoneLabel: "b"}),
		}
		scoresByNode := scoreTask(taskWithAffinity(preferredAffinity(term(100, zoneLabel, "missing"))), nodes)
		Expect(scoresByNode).To(Equal(map[string]float64{
			"node-a": 0,
			"node-b": 0,
		}))
	})

	It("gives the full score only to the matching node", func() {
		nodes := []*v1.Node{
			labeledNode("node-a", map[string]string{zoneLabel: "a"}),
			labeledNode("node-b", map[string]string{zoneLabel: "b"}),
		}
		scoresByNode := scoreTask(taskWithAffinity(preferredAffinity(term(100, zoneLabel, "a"))), nodes)
		Expect(scoresByNode["node-a"]).To(Equal(maxScore))
		Expect(scoresByNode["node-b"]).To(Equal(0.0))
		expectIntegerTiers(scoresByNode)
	})

	It("scales partial matches to integer tiers of the total preferred weight", func() {
		nodes := []*v1.Node{
			labeledNode("node-full", map[string]string{zoneLabel: "a", diskLabel: "ssd"}),
			labeledNode("node-half", map[string]string{zoneLabel: "a"}),
			labeledNode("node-none", map[string]string{zoneLabel: "b"}),
		}
		task := taskWithAffinity(preferredAffinity(
			term(50, zoneLabel, "a"),
			term(50, diskLabel, "ssd"),
		))
		scoresByNode := scoreTask(task, nodes)
		// ceil(9 * 100/100) = 9, ceil(9 * 50/100) = 5
		Expect(scoresByNode["node-full"]).To(Equal(maxScore))
		Expect(scoresByNode["node-half"]).To(Equal(float64(5 * scores.K8sPlugins)))
		Expect(scoresByNode["node-none"]).To(Equal(0.0))
		expectIntegerTiers(scoresByNode)
	})

	It("ignores an empty preferred term when summing weights", func() {
		nodes := []*v1.Node{labeledNode("node-a", map[string]string{zoneLabel: "a"})}
		task := taskWithAffinity(preferredAffinity(
			v1.PreferredSchedulingTerm{Weight: 50},
			term(50, zoneLabel, "a"),
		))
		scoresByNode := scoreTask(task, nodes)
		Expect(scoresByNode["node-a"]).To(Equal(maxScore))
		expectIntegerTiers(scoresByNode)
	})

	It("keeps a partial match below the top tier when no candidate matches every term", func() {
		nodes := []*v1.Node{
			labeledNode("node-half", map[string]string{zoneLabel: "a"}),
		}
		task := taskWithAffinity(preferredAffinity(
			term(50, zoneLabel, "a"),
			term(50, diskLabel, "ssd"),
		))
		scoresByNode := scoreTask(task, nodes)
		Expect(scoresByNode["node-half"]).To(Equal(float64(5 * scores.K8sPlugins)))
		expectIntegerTiers(scoresByNode)
	})

	It("keeps a one-weight match on the lowest tier", func() {
		nodes := []*v1.Node{
			labeledNode("node-high", map[string]string{zoneLabel: "high"}),
			labeledNode("node-low", map[string]string{zoneLabel: "low"}),
			labeledNode("node-tie-1", map[string]string{zoneLabel: "tied"}),
			labeledNode("node-tie-2", map[string]string{zoneLabel: "tied"}),
		}
		task := taskWithAffinity(preferredAffinity(
			term(100, zoneLabel, "high"),
			term(1, zoneLabel, "low"),
		))
		tieTask := taskWithAffinity(preferredAffinity(term(10, zoneLabel, "tied")))
		tieTask.Pod.UID = "tie-pod"
		tieTask.UID = "tie-pod"

		scoresByNode := scoreTask(task, nodes[:2])
		// ceil(9 * 100/101) = 9, ceil(9 * 1/101) = 1
		Expect(scoresByNode["node-high"]).To(Equal(maxScore))
		Expect(scoresByNode["node-low"]).To(Equal(float64(scores.K8sPlugins)))
		expectIntegerTiers(scoresByNode)

		tied := scoreTask(tieTask, nodes[2:])
		Expect(tied["node-tie-1"]).To(Equal(maxScore))
		Expect(tied["node-tie-2"]).To(Equal(maxScore))
		expectIntegerTiers(tied)
	})

	It("scores nodes concurrently", func() {
		nodes := []*v1.Node{
			labeledNode("node-a", map[string]string{zoneLabel: "a"}),
			labeledNode("node-b", map[string]string{zoneLabel: "b"}),
		}
		task := taskWithAffinity(preferredAffinity(term(10, zoneLabel, "a")))
		order, nodeInfos := openOrderFn(task, nodes)

		var wg sync.WaitGroup
		got := make([]float64, 8)
		errs := make([]error, 8)
		for i := range got {
			wg.Add(1)
			go func() {
				defer wg.Done()
				got[i], errs[i] = order(task, nodeInfos["node-a"])
			}()
		}
		wg.Wait()
		for i := range got {
			Expect(errs[i]).NotTo(HaveOccurred())
			Expect(got[i]).To(Equal(maxScore))
		}
	})
})

func expectIntegerTiers(scoresByNode map[string]float64) {
	for _, score := range scoresByNode {
		Expect(score / float64(scores.K8sPlugins)).To(BeElementOf(
			0.0, 1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0, 9.0,
		))
	}
}

func preferredAffinity(terms ...v1.PreferredSchedulingTerm) *v1.Affinity {
	return &v1.Affinity{
		NodeAffinity: &v1.NodeAffinity{
			PreferredDuringSchedulingIgnoredDuringExecution: terms,
		},
	}
}

func term(weight int32, key, value string) v1.PreferredSchedulingTerm {
	return v1.PreferredSchedulingTerm{
		Weight: weight,
		Preference: v1.NodeSelectorTerm{
			MatchExpressions: []v1.NodeSelectorRequirement{{
				Key:      key,
				Operator: v1.NodeSelectorOpIn,
				Values:   []string{value},
			}},
		},
	}
}

func labeledNode(name string, labels map[string]string) *v1.Node {
	return &v1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: labels,
		},
	}
}

func taskWithAffinity(affinity *v1.Affinity) *pod_info.PodInfo {
	return pod_info.NewTaskInfo(&v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "test",
			UID:       types.UID("test-pod"),
		},
		Spec: v1.PodSpec{
			Affinity: affinity,
		},
	}, resource_info.NewResourceVectorMap())
}

func scoreTask(task *pod_info.PodInfo, nodes []*v1.Node) map[string]float64 {
	order, nodeInfos := openOrderFn(task, nodes)
	scoresByNode := make(map[string]float64, len(nodes))
	for _, node := range nodes {
		score, err := order(task, nodeInfos[node.Name])
		Expect(err).NotTo(HaveOccurred())
		scoresByNode[node.Name] = score
	}
	return scoresByNode
}

func openOrderFn(
	task *pod_info.PodInfo, nodes []*v1.Node,
) (api.NodeOrderFn, map[string]*node_info.NodeInfo) {
	controller := gomock.NewController(GinkgoT())
	mockCache := cache.NewMockCache(controller)
	clusterAffinityInfo := cache.NewK8sClusterPodAffinityInfo()

	vectorMap := resource_info.NewResourceVectorMap()
	nodeInfos := make(map[string]*node_info.NodeInfo, len(nodes))
	kubernetesObjects := make([]runtime.Object, 0, len(nodes)+1)
	for _, node := range nodes {
		kubernetesObjects = append(kubernetesObjects, node)
		nodeInfos[node.Name] = node_info.NewNodeInfo(
			node, cluster_info.NewK8sNodePodAffinityInfo(node, clusterAffinityInfo), vectorMap)
	}
	kubernetesObjects = append(kubernetesObjects, task.Pod)

	kubeFakeClient := fake.NewSimpleClientset(kubernetesObjects...)
	informerFactory := informers.NewSharedInformerFactory(kubeFakeClient, 0)
	mockCache.EXPECT().KubeClient().AnyTimes().Return(kubeFakeClient)
	mockCache.EXPECT().KubeInformerFactory().AnyTimes().Return(informerFactory)
	mockCache.EXPECT().SnapshotSharedLister().AnyTimes().Return(clusterAffinityInfo)
	mockCache.EXPECT().Snapshot().AnyTimes().Return(api.NewClusterInfo(), nil)
	k8sPlugins := k8splugins.InitializeInternalPlugins(
		mockCache.KubeClient(), mockCache.KubeInformerFactory(), mockCache.SnapshotSharedLister(),
	)
	mockCache.EXPECT().InternalK8sPlugins().AnyTimes().Return(k8sPlugins)

	ssn, err := framework.OpenSession(
		mockCache,
		&conf.SchedulerConfiguration{Tiers: []conf.Tier{}},
		&conf.SchedulerParams{},
		"1",
		nil,
	)
	Expect(err).To(Succeed())

	plugin := New(map[string]string{})
	plugin.OnSessionOpen(ssn)
	Expect(ssn.NodePreOrderFns).NotTo(BeEmpty())
	Expect(ssn.NodeOrderFns).NotTo(BeEmpty())

	nodeList := make([]*node_info.NodeInfo, 0, len(nodes))
	for _, node := range nodes {
		nodeList = append(nodeList, nodeInfos[node.Name])
	}
	Expect(ssn.NodePreOrderFns[len(ssn.NodePreOrderFns)-1](task, nodeList)).To(Succeed())

	return ssn.NodeOrderFns[len(ssn.NodeOrderFns)-1], nodeInfos
}
