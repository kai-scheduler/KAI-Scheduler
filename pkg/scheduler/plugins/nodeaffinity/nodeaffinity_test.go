// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package nodeaffinity

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	"golang.org/x/exp/maps"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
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

func TestNodeAffinity(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "node affinity")
}

func newNode(name string, labels map[string]string) *v1.Node {
	return &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
}

func preferred(weight int32, key string, values ...string) v1.PreferredSchedulingTerm {
	return v1.PreferredSchedulingTerm{
		Weight: weight,
		Preference: v1.NodeSelectorTerm{MatchExpressions: []v1.NodeSelectorRequirement{
			{Key: key, Operator: v1.NodeSelectorOpIn, Values: values},
		}},
	}
}

func newTask(terms ...v1.PreferredSchedulingTerm) *pod_info.PodInfo {
	pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "test", UID: "test-pod-uid"}}
	if len(terms) > 0 {
		pod.Spec.Affinity = &v1.Affinity{NodeAffinity: &v1.NodeAffinity{
			PreferredDuringSchedulingIgnoredDuringExecution: terms,
		}}
	}
	return pod_info.NewTaskInfo(pod, resource_info.NewResourceVectorMap())
}

var _ = Describe("Preferred node affinity scoring", func() {
	It("outweighs packing, resource type and NUMA, and stays below node availability", func() {
		var lower int64
		for _, tier := range scoreTiers() {
			if tier < scores.NodeAffinity {
				lower += tier
			}
		}
		Expect(int64(scores.NodeAffinity)).To(BeNumerically(">", lower))
		Expect(int64(scores.NodeAffinity)).To(BeNumerically("<", scores.Availability))
	})

	DescribeTable("scores each node by the weight of the preferred terms it matches",
		func(nodes []*v1.Node, task *pod_info.PodInfo, expectedScores map[string]float64) {
			Expect(scoreNodes(nodes, task)).To(Equal(expectedScores))
		},
		Entry("pod without preferred terms scores every node 0",
			[]*v1.Node{newNode("a", map[string]string{"cached": "pinned"}), newNode("b", nil)},
			newTask(),
			map[string]float64{"a": 0, "b": 0},
		),
		Entry("matching node gets the whole tier",
			[]*v1.Node{newNode("warm", map[string]string{"cached": "pinned"}), newNode("cold", nil)},
			newTask(preferred(100, "cached", "pinned", "volatile")),
			map[string]float64{"warm": scores.NodeAffinity, "cold": 0},
		),
		Entry("partial match is scored by its share of the total weight",
			[]*v1.Node{
				newNode("both", map[string]string{"cached": "pinned", "zone": "z1"}),
				newNode("cache-only", map[string]string{"cached": "pinned"}),
				newNode("zone-only", map[string]string{"zone": "z1"}),
			},
			newTask(preferred(75, "cached", "pinned"), preferred(25, "zone", "z1")),
			map[string]float64{
				"both":       scores.NodeAffinity,
				"cache-only": scores.NodeAffinity * 0.75,
				"zone-only":  scores.NodeAffinity * 0.25,
			},
		),
		Entry("value not in the term does not match",
			[]*v1.Node{newNode("other", map[string]string{"cached": "evicted"})},
			newTask(preferred(100, "cached", "pinned")),
			map[string]float64{"other": 0},
		),
	)
})

// scoreTiers reads every constant in the scores package, so new tiers are covered without editing this test.
func scoreTiers() []int64 {
	file, err := parser.ParseFile(token.NewFileSet(), "../scores/scores.go", nil, 0)
	Expect(err).To(Succeed())

	var tiers []int64
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			for _, value := range spec.(*ast.ValueSpec).Values {
				lit, ok := value.(*ast.BasicLit)
				Expect(ok).To(BeTrue(), "score tiers must be integer literals")
				tier, err := strconv.ParseInt(lit.Value, 10, 64)
				Expect(err).To(Succeed())
				tiers = append(tiers, tier)
			}
		}
	}
	Expect(tiers).To(ContainElements(int64(scores.NodeAffinity), int64(scores.Availability)))
	return tiers
}

func scoreNodes(nodes []*v1.Node, task *pod_info.PodInfo) map[string]float64 {
	controller := gomock.NewController(GinkgoT())
	mockCache := cache.NewMockCache(controller)
	clusterAffinityInfo := cache.NewK8sClusterPodAffinityInfo()

	kubernetesObjects := []runtime.Object{task.Pod}
	nodeInfos := map[string]*node_info.NodeInfo{}
	vectorMap := resource_info.NewResourceVectorMap()
	for _, node := range nodes {
		kubernetesObjects = append(kubernetesObjects, node)
		nodePodAffinityInfo := cluster_info.NewK8sNodePodAffinityInfo(node, clusterAffinityInfo)
		nodeInfos[node.Name] = node_info.NewNodeInfo(node, nodePodAffinityInfo, vectorMap)
	}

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

	New(map[string]string{}).OnSessionOpen(ssn)
	Expect(ssn.NodePreOrderFns).To(HaveLen(1))
	Expect(ssn.NodeOrderFns).To(HaveLen(1))

	Expect(ssn.NodePreOrderFns[0](task, maps.Values(nodeInfos))).To(Succeed())
	nodeScores := map[string]float64{}
	for name, nodeInfo := range nodeInfos {
		score, err := ssn.NodeOrderFns[0](task, nodeInfo)
		Expect(err).To(Succeed())
		nodeScores[name] = score
	}
	return nodeScores
}
