// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package podaffinity

import (
	"fmt"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/cluster_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	k8splugins "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/plugins"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/predicates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/scores"
)

const zoneLabel = "topology.kubernetes.io/zone"

type testSession struct {
	ssn       *framework.Session
	plugin    *podAffinityPlugin
	nodeInfos map[string]*node_info.NodeInfo
}

// openTestSession places pods on their spec.nodeName and adds pendingPods as an unscheduled job.
func openTestSession(
	t gomock.TestReporter, nodes []*v1.Node, pods []*v1.Pod, pendingPods []*v1.Pod,
) (*testSession, error) {
	controller := gomock.NewController(t)
	mockCache := cache.NewMockCache(controller)
	clusterAffinityInfo := cache.NewK8sClusterPodAffinityInfo()
	vectorMap := resource_info.NewResourceVectorMap()

	nodeInfos := make(map[string]*node_info.NodeInfo, len(nodes))
	for _, node := range nodes {
		nodePodAffinityInfo := cluster_info.NewK8sNodePodAffinityInfo(node, clusterAffinityInfo)
		nodeInfos[node.Name] = node_info.NewNodeInfo(node, nodePodAffinityInfo, vectorMap)
	}
	for _, pod := range pods {
		if err := nodeInfos[pod.Spec.NodeName].AddTask(pod_info.NewTaskInfo(pod, vectorMap)); err != nil {
			return nil, err
		}
	}

	clusterInfo := api.NewClusterInfo()
	if len(pendingPods) > 0 {
		job := podgroup_info.NewPodGroupInfo("pending-job")
		for _, pod := range pendingPods {
			job.AddTaskInfo(pod_info.NewTaskInfo(pod, vectorMap))
		}
		clusterInfo.PodGroupInfos[job.UID] = job
	}

	kubeFakeClient := fake.NewSimpleClientset()
	informerFactory := informers.NewSharedInformerFactory(kubeFakeClient, 0)
	mockCache.EXPECT().KubeClient().AnyTimes().Return(kubeFakeClient)
	mockCache.EXPECT().KubeInformerFactory().AnyTimes().Return(informerFactory)
	mockCache.EXPECT().SnapshotSharedLister().AnyTimes().Return(clusterAffinityInfo)
	mockCache.EXPECT().Snapshot().AnyTimes().Return(clusterInfo, nil)
	k8sPlugins := k8splugins.InitializeInternalPlugins(kubeFakeClient, informerFactory, clusterAffinityInfo)
	mockCache.EXPECT().InternalK8sPlugins().AnyTimes().Return(k8sPlugins)

	ssn, err := framework.OpenSession(
		mockCache, &conf.SchedulerConfiguration{Tiers: []conf.Tier{}}, &conf.SchedulerParams{}, "1", nil)
	if err != nil {
		return nil, err
	}
	plugin := New(map[string]string{}).(*podAffinityPlugin)
	plugin.OnSessionOpen(ssn)
	return &testSession{ssn: ssn, plugin: plugin, nodeInfos: nodeInfos}, nil
}

func (ts *testSession) candidates(names ...string) []*node_info.NodeInfo {
	nodes := make([]*node_info.NodeInfo, 0, len(names))
	for _, name := range names {
		nodes = append(nodes, ts.nodeInfos[name])
	}
	return nodes
}

func (ts *testSession) pluginScores(task *pod_info.PodInfo, nodes []*node_info.NodeInfo) map[string]float64 {
	Expect(ts.ssn.NodePreOrderFns[len(ts.ssn.NodePreOrderFns)-1](task, nodes)).To(Succeed())
	result := make(map[string]float64, len(nodes))
	for _, node := range nodes {
		score, err := ts.ssn.NodeOrderFns[len(ts.ssn.NodeOrderFns)-1](task, node)
		Expect(err).To(Succeed())
		result[node.Name] = score
	}
	return result
}

// fullScanScores scores with the k8s PreScore over the whole snapshot.
func (ts *testSession) fullScanScores(task *pod_info.PodInfo, nodes []*node_info.NodeInfo) map[string]float64 {
	k8sScoreFns := predicates.NewSessionScorePredicates(ts.ssn)
	status := k8sScoreFns.PrePodAffinity(task.Pod, nil)
	Expect(status.AsError()).To(Succeed())
	result := make(map[string]float64, len(nodes))
	for _, node := range nodes {
		if status.IsSkip() {
			result[node.Name] = 0
			continue
		}
		k8sNodeInfo := node.PodAffinityInfo.(*cluster_info.K8sNodePodAffinityInfo).NodeInfo
		score, _, err := k8sScoreFns.PodAffinity(task.Pod, k8sNodeInfo)
		Expect(err).To(Succeed())
		result[node.Name] = scores.K8sPlugins * float64(score)
	}
	return result
}

func testNode(name, zone string) *v1.Node {
	return &v1.Node{ObjectMeta: metav1.ObjectMeta{
		Name:   name,
		Labels: map[string]string{v1.LabelHostname: name, zoneLabel: zone},
	}}
}

func testPod(name, nodeName string, labels map[string]string, affinity *v1.Affinity) *v1.Pod {
	return &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "test", UID: types.UID(name), Labels: labels,
		},
		Spec: v1.PodSpec{NodeName: nodeName, Affinity: affinity},
	}
}

func weightedTerm(weight int32, topologyKey string, labels map[string]string) v1.WeightedPodAffinityTerm {
	return v1.WeightedPodAffinityTerm{
		Weight: weight,
		PodAffinityTerm: v1.PodAffinityTerm{
			LabelSelector: &metav1.LabelSelector{MatchLabels: labels},
			TopologyKey:   topologyKey,
		},
	}
}

func preferred(affinity, antiAffinity []v1.WeightedPodAffinityTerm) *v1.Affinity {
	result := &v1.Affinity{}
	if len(affinity) > 0 {
		result.PodAffinity = &v1.PodAffinity{PreferredDuringSchedulingIgnoredDuringExecution: affinity}
	}
	if len(antiAffinity) > 0 {
		result.PodAntiAffinity = &v1.PodAntiAffinity{PreferredDuringSchedulingIgnoredDuringExecution: antiAffinity}
	}
	return result
}

var _ = Describe("Pod affinity scoring over candidate nodes", func() {
	appX := map[string]string{"app": "x"}
	appY := map[string]string{"app": "y"}
	hostAffinityX := weightedTerm(10, v1.LabelHostname, appX)
	hostAntiAffinityY := weightedTerm(7, v1.LabelHostname, appY)
	zoneAffinityX := weightedTerm(5, zoneLabel, appX)

	nodes := []*v1.Node{
		testNode("node-0", "zone-a"), testNode("node-1", "zone-a"), testNode("node-2", "zone-a"),
		testNode("node-3", "zone-b"), testNode("node-4", "zone-b"), testNode("node-5", "zone-b"),
	}
	plainPods := []*v1.Pod{
		testPod("x-0", "node-0", appX, nil),
		testPod("x-1", "node-1", appX, nil),
		testPod("x-3", "node-3", appX, nil),
		testPod("y-1", "node-1", appY, nil),
		testPod("y-2", "node-2", appY, nil),
		testPod("y-4", "node-4", appY, nil),
	}
	candidates := []string{"node-1", "node-2", "node-4"}

	type scoringCase struct {
		pods         []*v1.Pod
		pendingPods  []*v1.Pod
		task         *v1.Pod
		nodes        []*v1.Node
		candidates   []string
		usesFastPath bool
	}

	DescribeTable("matches the full snapshot scan",
		func(tc scoringCase) {
			if tc.nodes == nil {
				tc.nodes = nodes
			}
			if tc.candidates == nil {
				tc.candidates = candidates
			}
			ts, err := openTestSession(GinkgoT(), tc.nodes, tc.pods, tc.pendingPods)
			Expect(err).To(Succeed())
			task := pod_info.NewTaskInfo(tc.task, resource_info.NewResourceVectorMap())
			candidateNodes := ts.candidates(tc.candidates...)

			_, usedFastPath := ts.plugin.candidateScorer.tryPreScore(task.Pod, candidateNodes)
			Expect(usedFastPath).To(Equal(tc.usesFastPath))

			got := ts.pluginScores(task, candidateNodes)
			Expect(got).To(Equal(ts.fullScanScores(task, candidateNodes)))
		},
		Entry("incoming preferred affinity", scoringCase{
			pods:         plainPods,
			task:         testPod("task", "", appX, preferred([]v1.WeightedPodAffinityTerm{hostAffinityX}, nil)),
			usesFastPath: true,
		}),
		Entry("incoming preferred anti-affinity", scoringCase{
			pods:         plainPods,
			task:         testPod("task", "", appX, preferred(nil, []v1.WeightedPodAffinityTerm{hostAntiAffinityY})),
			usesFastPath: true,
		}),
		Entry("incoming mixed affinity and anti-affinity", scoringCase{
			pods: plainPods,
			task: testPod("task", "", appX, preferred(
				[]v1.WeightedPodAffinityTerm{hostAffinityX}, []v1.WeightedPodAffinityTerm{hostAntiAffinityY})),
			usesFastPath: true,
		}),
		Entry("existing pods' terms only", scoringCase{
			pods: append([]*v1.Pod{
				testPod("x-terms-2", "node-2", appX, preferred([]v1.WeightedPodAffinityTerm{hostAffinityX}, nil)),
				testPod("y-terms-4", "node-4", appY, preferred(nil, []v1.WeightedPodAffinityTerm{
					weightedTerm(3, v1.LabelHostname, appX)})),
				testPod("x-terms-5", "node-5", appX, preferred([]v1.WeightedPodAffinityTerm{hostAffinityX}, nil)),
			}, plainPods...),
			task:         testPod("task", "", appX, nil),
			usesFastPath: true,
		}),
		Entry("candidates without matches while other nodes match", scoringCase{
			pods:         plainPods,
			task:         testPod("task", "", appX, preferred([]v1.WeightedPodAffinityTerm{hostAffinityX}, nil)),
			candidates:   []string{"node-2", "node-4", "node-5"},
			usesFastPath: true,
		}),
		Entry("incoming zone term falls back", scoringCase{
			pods: plainPods,
			task: testPod("task", "", appX, preferred(
				[]v1.WeightedPodAffinityTerm{hostAffinityX, zoneAffinityX}, nil)),
			usesFastPath: false,
		}),
		Entry("existing pod with a zone term falls back", scoringCase{
			pods: append([]*v1.Pod{
				testPod("x-zone-3", "node-3", appX, preferred([]v1.WeightedPodAffinityTerm{zoneAffinityX}, nil)),
			}, plainPods...),
			task:         testPod("task", "", appX, preferred([]v1.WeightedPodAffinityTerm{hostAffinityX}, nil)),
			usesFastPath: false,
		}),
		Entry("pending pod with a zone term falls back", scoringCase{
			pods:         plainPods,
			pendingPods:  []*v1.Pod{testPod("pending", "", appX, preferred([]v1.WeightedPodAffinityTerm{zoneAffinityX}, nil))},
			task:         testPod("task", "", appX, preferred([]v1.WeightedPodAffinityTerm{hostAffinityX}, nil)),
			usesFastPath: false,
		}),
		Entry("hostname label shared with a non-candidate falls back", scoringCase{
			nodes: append([]*v1.Node{{ObjectMeta: metav1.ObjectMeta{
				Name: "node-1-twin", Labels: map[string]string{v1.LabelHostname: "node-1"},
			}}}, nodes...),
			pods:         append([]*v1.Pod{testPod("x-twin", "node-1-twin", appX, nil)}, plainPods...),
			task:         testPod("task", "", appX, preferred([]v1.WeightedPodAffinityTerm{hostAffinityX}, nil)),
			usesFastPath: false,
		}),
		Entry("all nodes as candidates uses the full scan", scoringCase{
			pods:         plainPods,
			task:         testPod("task", "", appX, preferred([]v1.WeightedPodAffinityTerm{hostAffinityX}, nil)),
			candidates:   []string{"node-0", "node-1", "node-2", "node-3", "node-4", "node-5"},
			usesFastPath: false,
		}),
	)

	It("scores a task again after a skipped pre-score", func() {
		ts, err := openTestSession(GinkgoT(), nodes, plainPods, nil)
		Expect(err).To(Succeed())
		task := pod_info.NewTaskInfo(
			testPod("task", "", appX, preferred([]v1.WeightedPodAffinityTerm{hostAffinityX}, nil)),
			resource_info.NewResourceVectorMap())

		noMatches := ts.candidates("node-2", "node-4")
		Expect(ts.pluginScores(task, noMatches)).To(Equal(map[string]float64{"node-2": 0, "node-4": 0}))

		withMatches := ts.candidates("node-1", "node-2")
		Expect(ts.pluginScores(task, withMatches)).To(Equal(ts.fullScanScores(task, withMatches)))
		Expect(ts.pluginScores(task, withMatches)["node-1"]).To(BeNumerically(">", 0))
	})
})

// BenchmarkPreferredPodAffinity scores a few candidate nodes, as a scenario search does, for a
// pod whose single preferred hostname term matches every pod in the cluster.
func BenchmarkPreferredPodAffinity(b *testing.B) {
	const (
		nodeCount       = 2000
		podsPerNode     = 10
		candidatesCount = 16
	)
	labels := map[string]string{"app": "x"}
	affinity := preferred([]v1.WeightedPodAffinityTerm{weightedTerm(10, v1.LabelHostname, labels)}, nil)

	nodes := make([]*v1.Node, 0, nodeCount)
	pods := make([]*v1.Pod, 0, nodeCount*podsPerNode)
	for i := range nodeCount {
		node := testNode(fmt.Sprintf("node-%d", i), fmt.Sprintf("zone-%d", i%8))
		nodes = append(nodes, node)
		for j := range podsPerNode {
			pods = append(pods, testPod(fmt.Sprintf("pod-%d-%d", i, j), node.Name, labels, affinity))
		}
	}
	ts, err := openTestSession(b, nodes, pods, nil)
	if err != nil {
		b.Fatal(err)
	}
	task := pod_info.NewTaskInfo(testPod("task", "", labels, affinity), resource_info.NewResourceVectorMap())
	candidateNodes := make([]*node_info.NodeInfo, 0, candidatesCount)
	for i := range candidatesCount {
		candidateNodes = append(candidateNodes, ts.nodeInfos[fmt.Sprintf("node-%d", i*nodeCount/candidatesCount)])
	}

	preOrderFn := ts.ssn.NodePreOrderFns[len(ts.ssn.NodePreOrderFns)-1]
	orderFn := ts.ssn.NodeOrderFns[len(ts.ssn.NodeOrderFns)-1]
	k8sScoreFns := predicates.NewSessionScorePredicates(ts.ssn)

	b.Run("full-snapshot", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if status := k8sScoreFns.PrePodAffinity(task.Pod, nil); status.AsError() != nil {
				b.Fatal(status.AsError())
			}
			for _, node := range candidateNodes {
				k8sNodeInfo := node.PodAffinityInfo.(*cluster_info.K8sNodePodAffinityInfo).NodeInfo
				if _, _, err := k8sScoreFns.PodAffinity(task.Pod, k8sNodeInfo); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("candidate-nodes", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if err := preOrderFn(task, candidateNodes); err != nil {
				b.Fatal(err)
			}
			for _, node := range candidateNodes {
				if _, err := orderFn(task, node); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
}
