// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
)

var (
	cpuNode = &node_info.NodeInfo{
		Name: "cpu-node",
	}
	idleGPUNode = &node_info.NodeInfo{
		Name: "idle-gpu-node",
	}
	releasingGPUNode = &node_info.NodeInfo{
		Name: "releasing-gpu-node",
	}
	idleFractionNode = &node_info.NodeInfo{
		Name:                   "idle-fraction-node",
		MemoryOfEveryGpuOnNode: 200,
		GpuSharingNodeInfo: node_info.GpuSharingNodeInfo{
			AllocatedSharedGPUsMemory: map[string]int64{"abc": 100},
		},
	}
	releasingFractionNode = &node_info.NodeInfo{
		Name:                   "releasing-fraction-node",
		MemoryOfEveryGpuOnNode: 200,
		GpuSharingNodeInfo: node_info.GpuSharingNodeInfo{
			ReleasingSharedGPUsMemory: map[string]int64{"abc": 100},
		},
	}
	idleMIGNode = &node_info.NodeInfo{
		Name: "idle-mig-node",
	}
	releasingMIGNode = &node_info.NodeInfo{
		Name: "releasing-mig-node",
	}

	allNodes = []*node_info.NodeInfo{
		cpuNode,
		idleGPUNode, releasingGPUNode,
		idleFractionNode, releasingFractionNode,
		idleMIGNode, releasingMIGNode,
	}
	gpuNodeNames = []string{
		idleGPUNode.Name, releasingGPUNode.Name,
		idleFractionNode.Name, releasingFractionNode.Name,
		idleMIGNode.Name, releasingMIGNode.Name,
	}
	allNodeNames = append(gpuNodeNames, cpuNode.Name)
)

func init() {
	vectorMap := resource_info.NewResourceVectorMap()
	vectorMap.AddResource("nvidia.com/mig-1g.10gb")

	// FeasibleNodesForJob reads each node's schedulability and conditions.
	for _, node := range allNodes {
		node.Node = &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: node.Name}}
	}

	cpuNode.VectorMap = vectorMap
	cpuNode.IdleVector = resource_info.NewResourceVectorWithValues(1000, 2000, 0, vectorMap)
	cpuNode.ReleasingVector = resource_info.NewResourceVector(vectorMap)

	idleGPUNode.VectorMap = vectorMap
	idleGPUNode.IdleVector = resource_info.NewResourceVectorWithValues(0, 0, 1, vectorMap)
	idleGPUNode.ReleasingVector = resource_info.NewResourceVector(vectorMap)

	releasingGPUNode.VectorMap = vectorMap
	releasingGPUNode.IdleVector = resource_info.NewResourceVector(vectorMap)
	releasingGPUNode.ReleasingVector = resource_info.NewResourceVectorWithValues(0, 0, 1, vectorMap)

	idleFractionNode.VectorMap = vectorMap
	idleFractionNode.IdleVector = resource_info.NewResourceVector(vectorMap)
	idleFractionNode.ReleasingVector = resource_info.NewResourceVector(vectorMap)

	releasingFractionNode.VectorMap = vectorMap
	releasingFractionNode.IdleVector = resource_info.NewResourceVector(vectorMap)
	releasingFractionNode.ReleasingVector = resource_info.NewResourceVector(vectorMap)

	migIdleVec := resource_info.ResourceFromResourceList(
		v1.ResourceList{"nvidia.com/mig-1g.10gb": resource.MustParse("1")}).ToVector(vectorMap)

	idleMIGNode.VectorMap = vectorMap
	idleMIGNode.IdleVector = migIdleVec
	idleMIGNode.ReleasingVector = resource_info.NewResourceVector(vectorMap)

	releasingMIGNode.VectorMap = vectorMap
	releasingMIGNode.IdleVector = resource_info.NewResourceVector(vectorMap)
	releasingMIGNode.ReleasingVector = migIdleVec.Clone()
}

func TestFeasibleNodes(t *testing.T) {
	tests := []struct {
		name              string
		job               *podgroup_info.PodGroupInfo
		nodes             []*node_info.NodeInfo
		expectedNodeNames []string
	}{
		{
			name: "no nodes",
			job: &podgroup_info.PodGroupInfo{
				PodSets: map[string]*subgroup_info.PodSet{
					podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 1, nil).
						WithPodInfos(pod_info.PodsMap{
							"pod1": &pod_info.PodInfo{
								UID:                 "pod1",
								ResourceRequestType: pod_info.RequestTypeRegular,
								GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(1, 0),
							},
						}),
				},
			},
			nodes:             []*node_info.NodeInfo{},
			expectedNodeNames: []string{},
		},
		{
			name: "CPU only job",
			job: &podgroup_info.PodGroupInfo{
				PodSets: map[string]*subgroup_info.PodSet{
					podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 1, nil).
						WithPodInfos(pod_info.PodsMap{
							"pod1": &pod_info.PodInfo{
								UID:                 "pod1",
								ResourceRequestType: pod_info.RequestTypeRegular,
							},
						}),
				},
			},
			nodes:             allNodes,
			expectedNodeNames: allNodeNames,
		},
		{
			name: "whole GPU job",
			job: &podgroup_info.PodGroupInfo{
				PodSets: map[string]*subgroup_info.PodSet{
					podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 1, nil).
						WithPodInfos(pod_info.PodsMap{
							"pod1": &pod_info.PodInfo{
								UID:                 "pod1",
								ResourceRequestType: pod_info.RequestTypeRegular,
								GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(2, 0),
							},
						}),
				},
			},
			nodes:             allNodes,
			expectedNodeNames: gpuNodeNames,
		},
		{
			name: "distributed whole GPU job",
			job: &podgroup_info.PodGroupInfo{
				PodSets: map[string]*subgroup_info.PodSet{
					podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 2, nil).
						WithPodInfos(pod_info.PodsMap{
							"pod1": &pod_info.PodInfo{
								UID:                 "pod1",
								ResourceRequestType: pod_info.RequestTypeRegular,
								GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(2, 0),
							},
							"pod2": &pod_info.PodInfo{
								UID:            "pod2",
								GpuRequirement: *resource_info.NewGpuResourceRequirementWithGpus(2, 0),
							},
						}),
				},
			},
			nodes:             allNodes,
			expectedNodeNames: gpuNodeNames,
		},
		{
			name: "Mixed requests (whole GPU and CPU pods)",
			job: &podgroup_info.PodGroupInfo{
				PodSets: map[string]*subgroup_info.PodSet{
					podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 2, nil).
						WithPodInfos(pod_info.PodsMap{
							"pod1": &pod_info.PodInfo{
								UID:                 "pod1",
								ResourceRequestType: pod_info.RequestTypeRegular,
								GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(2, 0),
							},
							"pod2": &pod_info.PodInfo{
								UID: "pod2",
							},
						}),
				},
			},
			nodes:             allNodes,
			expectedNodeNames: allNodeNames,
		},
		{
			name: "Fraction GPU job",
			job: &podgroup_info.PodGroupInfo{
				PodSets: map[string]*subgroup_info.PodSet{
					podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 1, nil).
						WithPodInfos(pod_info.PodsMap{
							"pod1": &pod_info.PodInfo{
								UID:                 "pod1",
								ResourceRequestType: pod_info.RequestTypeFraction,
								GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(0.5, 0),
							},
						}),
				},
			},
			nodes:             allNodes,
			expectedNodeNames: gpuNodeNames,
		},
		{
			name: "GPU Memory job",
			job: &podgroup_info.PodGroupInfo{
				PodSets: map[string]*subgroup_info.PodSet{
					podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 1, nil).
						WithPodInfos(pod_info.PodsMap{
							"pod1": &pod_info.PodInfo{
								UID:                 "pod1",
								ResourceRequestType: pod_info.RequestTypeGpuMemory,
								GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(0, 500),
							},
						}),
				},
			},
			nodes:             allNodes,
			expectedNodeNames: gpuNodeNames,
		},
		{
			name: "MIG job",
			job: &podgroup_info.PodGroupInfo{
				PodSets: map[string]*subgroup_info.PodSet{
					podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 1, nil).
						WithPodInfos(pod_info.PodsMap{
							"pod1": &pod_info.PodInfo{
								UID:                 "pod1",
								ResourceRequestType: pod_info.RequestTypeMigInstance,
								GpuRequirement: *resource_info.NewGpuResourceRequirementWithMig(
									map[v1.ResourceName]int64{
										"nvidia.com/mig-1g.10gb": 1,
									},
								),
							},
						}),
				},
			},
			nodes:             allNodes,
			expectedNodeNames: gpuNodeNames,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			actualFeasibleNodes := FeasibleNodesForJob(test.nodes, test.job)
			if len(actualFeasibleNodes) != len(test.expectedNodeNames) {
				t.Errorf("Expected different number of feasible nodes. expected: %v, actual: %v",
					test.expectedNodeNames, getNodeNames(actualFeasibleNodes))
			}

			for _, actualNode := range actualFeasibleNodes {
				if !slices.Contains(test.expectedNodeNames, actualNode.Name) {
					t.Errorf("Could not find node %s in actual feasible nodes %v",
						actualNode.Name, getNodeNames(actualFeasibleNodes))
				}
			}
		})
	}
}

func TestFeasibleNodesLeavesOutNodesTheJobCannotUse(t *testing.T) {
	cordonedNode := idleGPUNodeWith("cordoned-node", func(node *v1.Node) {
		node.Spec.Unschedulable = true
	})
	notReadyNode := idleGPUNodeWith("not-ready-node", func(node *v1.Node) {
		node.Status.Conditions = []v1.NodeCondition{{Type: v1.NodeReady, Status: v1.ConditionFalse}}
	})
	nodes := []*node_info.NodeInfo{idleGPUNode, cordonedNode, notReadyNode}
	toleratesUnschedulable := []v1.Toleration{{
		Key:      v1.TaintNodeUnschedulable,
		Operator: v1.TolerationOpExists,
		Effect:   v1.TaintEffectNoSchedule,
	}}

	for _, tt := range []struct {
		name              string
		tolerations       []v1.Toleration
		expectedNodeNames []string
	}{
		{
			name:              "cordoned and not ready nodes are left out",
			expectedNodeNames: []string{idleGPUNode.Name},
		},
		{
			name:              "a cordoned node stays for a job that tolerates it",
			tolerations:       toleratesUnschedulable,
			expectedNodeNames: []string{idleGPUNode.Name, cordonedNode.Name},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			job := &podgroup_info.PodGroupInfo{
				PodSets: map[string]*subgroup_info.PodSet{
					podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 1, nil).
						WithPodInfos(pod_info.PodsMap{
							"pod1": &pod_info.PodInfo{
								UID:                 "pod1",
								ResourceRequestType: pod_info.RequestTypeRegular,
								GpuRequirement:      *resource_info.NewGpuResourceRequirementWithGpus(1, 0),
								Pod:                 &v1.Pod{Spec: v1.PodSpec{Tolerations: tt.tolerations}},
							},
						}),
				},
			}
			require.ElementsMatch(t, tt.expectedNodeNames, getNodeNames(FeasibleNodesForJob(nodes, job)))

			nodesMap := map[string]*node_info.NodeInfo{}
			for _, node := range nodes {
				nodesMap[node.Name] = node
			}
			require.ElementsMatch(t, tt.expectedNodeNames, slices.Collect(maps.Keys(UsableNodesForJob(nodesMap, job))))
			require.Len(t, nodesMap, len(nodes), "UsableNodesForJob must not modify its input")
		})
	}
}

// idleGPUNodeWith returns a node with one idle GPU, like idleGPUNode, whose Node mutate edits.
func idleGPUNodeWith(name string, mutate func(*v1.Node)) *node_info.NodeInfo {
	node := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
	mutate(node)
	return &node_info.NodeInfo{
		Name:            name,
		Node:            node,
		VectorMap:       idleGPUNode.VectorMap,
		IdleVector:      idleGPUNode.IdleVector.Clone(),
		ReleasingVector: idleGPUNode.ReleasingVector.Clone(),
	}
}

func getNodeNames(nodes []*node_info.NodeInfo) []string {
	var nodeNames []string
	for _, node := range nodes {
		nodeNames = append(nodeNames, node.Name)
	}
	return nodeNames
}
