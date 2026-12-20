// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package nominatednode

import (
	"fmt"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/scores"
)

func TestNominatedNode(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "NominatedNode Suite")
}

var _ = Describe("NominatedNode Scoring tests", func() {
	cases := map[string]struct {
		task          *pod_info.PodInfo
		node          *node_info.NodeInfo
		expectedScore float64
	}{
		"No nominated node": {
			task: &pod_info.PodInfo{
				Pod: &v1.Pod{
					Status: v1.PodStatus{},
				},
			},
			node: &node_info.NodeInfo{
				Name: "worker-node",
			},
			expectedScore: 0,
		},
		"Different nominated node": {
			task: &pod_info.PodInfo{
				Pod: &v1.Pod{
					Status: v1.PodStatus{
						NominatedNodeName: "other-node",
					},
				},
			},
			node: &node_info.NodeInfo{
				Name: "worker-node",
			},
			expectedScore: 0,
		},
		"Matching nominated node": {
			task: &pod_info.PodInfo{
				Pod: &v1.Pod{
					Status: v1.PodStatus{
						NominatedNodeName: "worker-node",
					},
				},
			},
			node: &node_info.NodeInfo{
				Name: "worker-node",
			},
			expectedScore: scores.NominatedNode,
		},
	}
	for caseName, caseSpec := range cases {
		caseName := caseName
		caseSpec := caseSpec
		It(caseName, func() {
			plugin := &nominatedNodeNamePlugin{}
			nodeOrderFn := plugin.nodeOrderFn()
			actualScore, err := nodeOrderFn(caseSpec.task, caseSpec.node)
			Expect(err).To(BeNil())
			if actualScore != caseSpec.expectedScore {
				fmt.Printf("Expected score: %f, actual score: %f\n", caseSpec.expectedScore, actualScore)
				Expect(false).To(Equal(true))
			}
		})
	}
})

var _ = Describe("NominatedNode plugin lifecycle", func() {
	It("reports its name", func() {
		Expect(New(nil).Name()).To(Equal("nominatednode"))
	})

	It("registers exactly one node order function on session open", func() {
		ssn := &framework.Session{}
		New(nil).OnSessionOpen(ssn)
		Expect(ssn.NodeOrderFns).To(HaveLen(1))
	})

	It("scores the nominated node through the registered node order function", func() {
		ssn := &framework.Session{}
		New(nil).OnSessionOpen(ssn)

		task := &pod_info.PodInfo{
			Pod: &v1.Pod{Status: v1.PodStatus{NominatedNodeName: "worker-node"}},
		}
		score, err := ssn.NodeOrderFns[0](task, &node_info.NodeInfo{Name: "worker-node"})
		Expect(err).To(BeNil())
		Expect(score).To(Equal(float64(scores.NominatedNode)))
	})

	It("does nothing on session close", func() {
		plugin := New(nil)
		Expect(func() { plugin.OnSessionClose(&framework.Session{}) }).NotTo(Panic())
	})
})

var _ = Describe("NominatedNode node ordering across multiple nodes", func() {
	var (
		ssn   *framework.Session
		nodes []*node_info.NodeInfo
		task  *pod_info.PodInfo
	)

	orderedNames := func() []string {
		var names []string
		for _, node := range ssn.OrderedNodesByTask(nodes, task) {
			names = append(names, node.Name)
		}
		return names
	}

	BeforeEach(func() {
		ssn = &framework.Session{}
		Expect(ssn.InitNodeScoringPool()).To(Succeed())
		New(nil).OnSessionOpen(ssn)

		nodes = nil
		for _, name := range []string{"node-a", "node-b", "node-c", "node-d"} {
			nodes = append(nodes, &node_info.NodeInfo{Name: name})
		}
		task = &pod_info.PodInfo{
			Pod: &v1.Pod{Status: v1.PodStatus{NominatedNodeName: "node-c"}},
		}
	})

	It("ranks the nominated node first when no other criteria apply", func() {
		Expect(orderedNames()).To(Equal([]string{"node-c", "node-a", "node-b", "node-d"}))
	})

	It("falls back to name order when the pod has no nominated node", func() {
		task.Pod.Status.NominatedNodeName = ""
		Expect(orderedNames()).To(Equal([]string{"node-a", "node-b", "node-c", "node-d"}))
	})

	It("keeps the nominated node first against higher-weight scoring criteria", func() {
		// Other plugins (topology, k8s scorers, node assignment) favour different nodes.
		otherCriteria := map[string]float64{
			"node-a": scores.Topology,
			"node-b": scores.K8sPlugins,
			"node-d": scores.NodeAssignment,
		}
		ssn.AddNodeOrderFn(api.NodeOrderFn(func(_ *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
			return otherCriteria[node.Name], nil
		}))

		Expect(orderedNames()).To(Equal([]string{"node-c", "node-b", "node-a", "node-d"}))
	})

	It("lets other criteria order the remaining nodes behind the nominated one", func() {
		ssn.AddNodeOrderFn(api.NodeOrderFn(func(_ *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
			if node.Name == "node-d" {
				return scores.Availability, nil
			}
			return 0, nil
		}))

		Expect(orderedNames()).To(Equal([]string{"node-c", "node-d", "node-a", "node-b"}))
	})
})
