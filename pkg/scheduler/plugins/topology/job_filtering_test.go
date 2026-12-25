// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package topology

import (
	"fmt"
	"slices"
	"sort"
	"testing"

	kaiv1alpha1 "github.com/kai-scheduler/api/kai/v1alpha1"
	"github.com/stretchr/testify/assert"
	"golang.org/x/exp/maps"
	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/topology_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

var testVectorMap = resource_info.NewResourceVectorMap()

func newTaskFromVector(vectorMap *resource_info.ResourceVectorMap, vector resource_info.ResourceVector, useDRA bool) *pod_info.PodInfo {
	if !useDRA {
		return &pod_info.PodInfo{
			VectorMap:      vectorMap,
			ResReqVector:   vector,
			GpuRequirement: *resource_info.NewGpuResourceRequirementWithGpus(vector.Get(resource_info.GPUIndex), 0),
		}
	}
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "dra-task", Namespace: "default"},
		Spec: v1.PodSpec{
			Containers: []v1.Container{{
				Resources: v1.ResourceRequirements{Requests: v1.ResourceList{
					v1.ResourceCPU:    *resource.NewMilliQuantity(int64(vector.Get(resource_info.CPUIndex)), resource.DecimalSI),
					v1.ResourceMemory: *resource.NewQuantity(int64(vector.Get(resource_info.MemoryIndex)), resource.BinarySI),
				}},
			}},
		},
	}
	var opts []pod_info.TaskInfoOptions
	if draGPUs := int64(vector.Get(resource_info.GPUIndex)); draGPUs > 0 {
		pod.Spec.ResourceClaims = []v1.PodResourceClaim{{Name: "gpu", ResourceClaimName: ptr.To("gpu-claim")}}
		opts = append(opts, pod_info.TaskInfoOptions{DraPodClaims: []*resourceapi.ResourceClaim{{
			ObjectMeta: metav1.ObjectMeta{Name: "gpu-claim", Namespace: "default"},
			Spec: resourceapi.ResourceClaimSpec{Devices: resourceapi.DeviceClaim{
				Requests: []resourceapi.DeviceRequest{{
					Name: "gpu",
					Exactly: &resourceapi.ExactDeviceRequest{
						DeviceClassName: "gpu.nvidia.com",
						AllocationMode:  resourceapi.DeviceAllocationModeExactCount,
						Count:           draGPUs,
					},
				}},
			}},
		}}})
	}
	return pod_info.NewTaskInfo(pod, vectorMap, opts...)
}

func TestUseRepresentorPodsAccounting(t *testing.T) {
	tests := []struct {
		name     string
		vectors  []resource_info.ResourceVector
		useDRA   bool
		expected bool
	}{
		{name: "empty", expected: true},
		{name: "single", vectors: []resource_info.ResourceVector{{2000, 32, 1, 1}}, expected: true},
		{name: "identical", vectors: []resource_info.ResourceVector{{8000, 32, 1, 1, 2}, {8000, 32, 1, 1, 2}}, expected: true},
		{name: "different CPU", vectors: []resource_info.ResourceVector{{2000, 32, 1, 1}, {8000, 32, 1, 1}}},
		{name: "different memory", vectors: []resource_info.ResourceVector{{8000, 16, 1, 1}, {8000, 32, 1, 1}}},
		{name: "different GPU count", vectors: []resource_info.ResourceVector{{8000, 32, 1, 1}, {8000, 32, 2, 1}}},
		{name: "different GPU fractions", vectors: []resource_info.ResourceVector{{8000, 32, 0.25, 1}, {8000, 32, 0.5, 1}}},
		{name: "mixed GPU and CPU", vectors: []resource_info.ResourceVector{{8000, 32, 0, 1}, {8000, 32, 1, 1}}},
		{name: "identical DRA GPUs", vectors: []resource_info.ResourceVector{{8000, 32, 1, 1}, {8000, 32, 1, 1}}, useDRA: true, expected: true},
		{name: "mixed DRA GPU and CPU", vectors: []resource_info.ResourceVector{{8000, 32, 1, 1}, {8000, 32, 0, 1}}, useDRA: true},
		{name: "different DRA GPU count", vectors: []resource_info.ResourceVector{{8000, 32, 1, 1}, {8000, 32, 2, 1}}, useDRA: true},
		{name: "different extended resource count", vectors: []resource_info.ResourceVector{{8000, 32, 0, 1, 1}, {8000, 32, 0, 1, 4}}},
		{name: "different resource types", vectors: []resource_info.ResourceVector{{8000, 32, 0, 1, 1, 0}, {8000, 32, 0, 1, 0, 1}}},
		{name: "different pod count", vectors: []resource_info.ResourceVector{{8000, 32, 0, 1}, {8000, 32, 0, 2}}},
		{name: "implicit zero", vectors: []resource_info.ResourceVector{{8000, 32, 1, 1}, {8000, 32, 1, 1, 0}}, expected: true},
		{name: "extra nonzero dimension", vectors: []resource_info.ResourceVector{{8000, 32, 1, 1}, {8000, 32, 1, 1, 1}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			vectorMap.AddResource("example.com/device")
			vectorMap.AddResource("example.com/other-device")
			var tasks []*pod_info.PodInfo
			for _, vector := range tt.vectors {
				tasks = append(tasks, newTaskFromVector(vectorMap, vector, tt.useDRA))
			}
			assert.Equal(t, tt.expected, useRepresentorPodsAccounting(tasks))
		})
	}
}

func TestTopologyPlugin_subsetNodesFnResourceSizes(t *testing.T) {
	fractionalRequests := make([]resource_info.ResourceVector, 20)
	for i := range fractionalRequests {
		fractionalRequests[i] = resource_info.ResourceVector{float64(100 + i%2), 16, 0.1, 1}
	}

	tests := []struct {
		name            string
		requests        []resource_info.ResourceVector
		capacities      []resource_info.ResourceVector
		sharedFractions bool
		fractionalCount int64
		useDRA          bool
		expectedFit     bool
	}{
		{name: "heterogeneous CPU fits", requests: []resource_info.ResourceVector{{2000, 16, 1, 1}, {8000, 16, 1, 1}}, capacities: []resource_info.ResourceVector{{10000, 64, 2, 100}}, expectedFit: true},
		{name: "heterogeneous CPU insufficient", requests: []resource_info.ResourceVector{{2000, 16, 1, 1}, {8000, 16, 1, 1}}, capacities: []resource_info.ResourceVector{{9000, 64, 2, 100}}},
		{name: "heterogeneous memory fits", requests: []resource_info.ResourceVector{{2000, 16, 1, 1}, {2000, 48, 1, 1}}, capacities: []resource_info.ResourceVector{{10000, 64, 2, 100}}, expectedFit: true},
		{name: "heterogeneous GPU fits", requests: []resource_info.ResourceVector{{2000, 16, 1, 1}, {2000, 16, 2, 1}}, capacities: []resource_info.ResourceVector{{10000, 64, 3, 100}}, expectedFit: true},
		{name: "mixed DRA GPU and CPU fits", requests: []resource_info.ResourceVector{{2000, 16, 1, 1}, {2000, 16, 0, 1}}, capacities: []resource_info.ResourceVector{{10000, 64, 1, 100}}, useDRA: true, expectedFit: true},
		{name: "homogeneous fragmentation rejected", requests: []resource_info.ResourceVector{{8000, 16, 1, 1}, {8000, 16, 1, 1}}, capacities: []resource_info.ResourceVector{{10000, 64, 2, 100}, {6000, 64, 2, 100}}},
		{name: "heterogeneous CPU-only fits", requests: []resource_info.ResourceVector{{2000, 16, 0, 1}, {8000, 16, 0, 1}}, capacities: []resource_info.ResourceVector{{10000, 64, 0, 100}}, expectedFit: true},
		{name: "heterogeneous extended resource fits", requests: []resource_info.ResourceVector{{2000, 16, 0, 1, 1}, {2000, 16, 0, 1, 4}}, capacities: []resource_info.ResourceVector{{10000, 64, 0, 100, 5}}, expectedFit: true},
		{name: "heterogeneous extended resource insufficient", requests: []resource_info.ResourceVector{{2000, 16, 0, 1, 1}, {2000, 16, 0, 1, 4}}, capacities: []resource_info.ResourceVector{{10000, 64, 0, 100, 4}}},
		{
			name:            "two half GPUs fit on two half-free GPUs",
			requests:        []resource_info.ResourceVector{{2000, 16, 1, 1}},
			capacities:      []resource_info.ResourceVector{{10000, 64, 0, 100}},
			sharedFractions: true,
			fractionalCount: 2,
			expectedFit:     true,
		},
		{name: "homogeneous fractions fit shared GPUs", requests: []resource_info.ResourceVector{{2000, 16, 0.5, 1}, {2000, 16, 0.5, 1}}, capacities: []resource_info.ResourceVector{{10000, 64, 0, 100}}, sharedFractions: true, expectedFit: true},
		{name: "heterogeneous fractions fit shared GPUs", requests: []resource_info.ResourceVector{{2000, 16, 0.25, 1}, {2000, 16, 0.5, 1}}, capacities: []resource_info.ResourceVector{{10000, 64, 0, 100}}, sharedFractions: true, expectedFit: true},
		{name: "heterogeneous CPU with fractions fits", requests: []resource_info.ResourceVector{{2000, 16, 0.5, 1}, {8000, 16, 0.5, 1}}, capacities: []resource_info.ResourceVector{{10000, 64, 0, 100}}, sharedFractions: true, expectedFit: true},
		{
			name:        "heterogeneous fractional GPU requests fit despite rounding",
			requests:    fractionalRequests,
			capacities:  []resource_info.ResourceVector{{4000, 512, 2, 100}},
			expectedFit: true,
		},
		{name: "insufficient shared fractions rejected", requests: []resource_info.ResourceVector{{2000, 16, 0.5, 1}, {2000, 16, 0.75, 1}}, capacities: []resource_info.ResourceVector{{10000, 64, 0, 100}}, sharedFractions: true},
		{name: "whole GPUs cannot use shared fractions", requests: []resource_info.ResourceVector{{2000, 16, 1, 1}, {8000, 16, 1, 1}}, capacities: []resource_info.ResourceVector{{10000, 64, 1, 100}}, sharedFractions: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			vectorMap.AddResource("example.com/device")
			root := &DomainInfo{ID: rootDomainId, Level: rootLevel, Nodes: map[string]*node_info.NodeInfo{}}
			zone := &DomainInfo{ID: "zone1", Level: "zone", Nodes: map[string]*node_info.NodeInfo{}}
			root.Children = []*DomainInfo{zone}
			tree := &Info{
				Name: "test-topology", VectorMap: vectorMap,
				TopologyResource: &kaiv1alpha1.Topology{Spec: kaiv1alpha1.TopologySpec{Levels: []kaiv1alpha1.TopologyLevel{{NodeLabel: "zone"}}}},
				DomainsByLevel:   domainsByLevel{rootLevel: {rootDomainId: root}, "zone": {"zone1": zone}},
			}
			var nodes node_info.NodeSet
			for i, capacity := range tt.capacities {
				node := newNodeInfo(fmt.Sprintf("node-%d", i), map[string]string{"zone": "zone1"})
				node.VectorMap = vectorMap
				node.IdleVector = capacity.Clone()
				node.ReleasingVector = resource_info.NewResourceVector(vectorMap)
				if tt.sharedFractions {
					node.MemoryOfEveryGpuOnNode = 1000
					node.UsedSharedGPUsMemory = map[string]int64{"GPU-0": 500, "GPU-1": 500}
					node.AllocatedSharedGPUsMemory = map[string]int64{"GPU-0": 500, "GPU-1": 500}
				}
				zone.Nodes[node.Name] = node
				root.Nodes[node.Name] = node
				nodes = append(nodes, node)
			}
			job := &podgroup_info.PodGroupInfo{Name: "test-job", Namespace: "default",
				RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{Topology: tree.Name, RequiredLevel: "zone"})}
			var tasks []*pod_info.PodInfo
			for _, request := range tt.requests {
				task := newTaskFromVector(vectorMap, request, tt.useDRA)
				if tt.fractionalCount > 0 {
					portion := request.Get(resource_info.GPUIndex) / float64(tt.fractionalCount)
					task.GpuRequirement = *resource_info.NewGpuResourceRequirementWithMultiFraction(tt.fractionalCount, portion, 0)
				}
				tasks = append(tasks, task)
			}
			plugin := &topologyPlugin{TopologyTrees: map[string]*Info{tree.Name: tree}}
			subsets, err := plugin.subSetNodesFn(job, &job.RootSubGroupSet.SubGroupInfo, nil, tasks, nodes)
			assert.NoError(t, err)
			if tt.expectedFit {
				assert.Len(t, subsets, 1)
				if len(subsets) == 1 {
					assert.Len(t, subsets[0], len(nodes))
				}
				assert.Empty(t, job.JobFitErrors)
			} else {
				assert.Empty(t, subsets)
				assert.NotEmpty(t, job.JobFitErrors)
			}
		})
	}
}

func TestTopologyPlugin_subsetNodesFnSharedFractionOrdering(t *testing.T) {
	for _, tt := range []struct {
		name          string
		gpuRequest    float64
		expectedFirst string
		expectedGPUA  float64
	}{
		{name: "fractional requests include shared capacity", gpuRequest: 0.5, expectedFirst: "node-b", expectedGPUA: 3},
		{name: "whole GPU requests exclude shared capacity", gpuRequest: 1, expectedFirst: "node-b", expectedGPUA: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			root := &DomainInfo{ID: rootDomainId, Level: rootLevel, Nodes: map[string]*node_info.NodeInfo{}}
			levelDomains := LevelDomainInfos{}
			var nodes node_info.NodeSet
			for i, name := range []string{"a", "b"} {
				node := newNodeInfo("node-"+name, map[string]string{"zone": name})
				node.VectorMap = vectorMap
				node.IdleVector = resource_info.ResourceVector{100000, 1000, float64(i + 1), 100}
				node.ReleasingVector = resource_info.NewResourceVector(vectorMap)
				if name == "a" {
					node.MemoryOfEveryGpuOnNode = 1000
					node.UsedSharedGPUsMemory = map[string]int64{"GPU-0": 500, "GPU-1": 500, "GPU-2": 500, "GPU-3": 500}
					node.AllocatedSharedGPUsMemory = map[string]int64{"GPU-0": 500, "GPU-1": 500, "GPU-2": 500, "GPU-3": 500}
				}
				domain := &DomainInfo{ID: DomainID(name), Level: "zone", Nodes: map[string]*node_info.NodeInfo{node.Name: node}}
				levelDomains[domain.ID] = domain
				root.Children = append(root.Children, domain)
				root.Nodes[node.Name] = node
				nodes = append(nodes, node)
			}
			tree := &Info{
				Name: "test-topology", VectorMap: vectorMap,
				TopologyResource: &kaiv1alpha1.Topology{Spec: kaiv1alpha1.TopologySpec{Levels: []kaiv1alpha1.TopologyLevel{{NodeLabel: "zone"}}}},
				DomainsByLevel:   domainsByLevel{rootLevel: {rootDomainId: root}, "zone": levelDomains},
			}
			job := &podgroup_info.PodGroupInfo{Name: "test-job", Namespace: "default",
				RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{Topology: tree.Name, RequiredLevel: "zone"})}
			task := &pod_info.PodInfo{VectorMap: vectorMap, ResReqVector: resource_info.ResourceVector{2000, 16, tt.gpuRequest, 1},
				GpuRequirement: *resource_info.NewGpuResourceRequirementWithGpus(tt.gpuRequest, 0)}
			plugin := &topologyPlugin{TopologyTrees: map[string]*Info{tree.Name: tree}}
			subsets, err := plugin.subSetNodesFn(job, &job.RootSubGroupSet.SubGroupInfo, nil, []*pod_info.PodInfo{task, task}, nodes)
			assert.NoError(t, err)
			assert.Empty(t, job.JobFitErrors)
			if tt.gpuRequest < 1 {
				assert.Len(t, subsets, 2)
			} else {
				assert.Len(t, subsets, 1)
			}
			if len(subsets) > 0 && len(subsets[0]) == 1 {
				assert.Equal(t, tt.expectedFirst, subsets[0][0].Name)
			}
			assert.Equal(t, tt.expectedGPUA, levelDomains["a"].IdleOrReleasingVector.Get(resource_info.GPUIndex))
			assert.Equal(t, float64(1), nodes[0].IdleVector.Get(resource_info.GPUIndex))
		})
	}
}

func TestTopologyPlugin_subsetNodesFn(t *testing.T) {
	tests := []struct {
		name               string
		job                *jobs_fake.TestJobBasic
		allocatedPodGroups []*jobs_fake.TestJobBasic
		nodes              map[string]nodes_fake.TestNodeBasic
		nodesToDomains     map[string]DomainID
		setupTopologyTree  func() *Info

		domainParent             map[DomainID]DomainID
		domainLevel              map[DomainID]DomainLevel
		expectedError            string
		expectedJobFitErrors     []string
		expectedNodesFirstSubset map[string]bool
	}{
		{
			name: "successful topology allocation - right nodes",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				RequiredCPUsPerTask: 500,
				RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{
						Topology:       "test-topology",
						RequiredLevel:  "zone",
						PreferredLevel: "rack",
					},
				),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
					Labels: map[string]string{
						"zone": "zone1",
						"rack": "rack1",
					},
				},
				"node-2": {
					CPUMillis:  400,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
					Labels: map[string]string{
						"zone": "zone1",
						"rack": "rack2",
					},
				},
			},
			nodesToDomains: map[string]DomainID{
				"node-1": "rack1.zone1",
				"node-2": "rack2.zone1",
			},
			setupTopologyTree: func() *Info {
				tree := &Info{
					Name:      "test-topology",
					VectorMap: resource_info.NewResourceVectorMap(),
					TopologyResource: &kaiv1alpha1.Topology{
						Spec: kaiv1alpha1.TopologySpec{
							Levels: []kaiv1alpha1.TopologyLevel{
								{NodeLabel: "zone"},
								{NodeLabel: "rack"},
							},
						},
					},
					DomainsByLevel: map[DomainLevel]LevelDomainInfos{
						"rack": {
							"rack1.zone1": {
								ID:                    "rack1.zone1",
								Level:                 "rack",
								Nodes:                 map[string]*node_info.NodeInfo{},
								IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
							},
							"rack2.zone1": {
								ID:                    "rack2.zone1",
								Level:                 "rack",
								Nodes:                 map[string]*node_info.NodeInfo{},
								IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
							},
						},
						"zone": {
							"zone1": {
								ID:                    "zone1",
								Level:                 "zone",
								Nodes:                 map[string]*node_info.NodeInfo{},
								IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
							},
						},
					},
				}

				tree.DomainsByLevel[rootLevel] = map[DomainID]*DomainInfo{
					rootDomainId: tree.DomainsByLevel["zone"]["zone1"],
				}

				// Set parent relationships
				tree.DomainsByLevel["zone"]["zone1"].Children = []*DomainInfo{
					tree.DomainsByLevel["rack"]["rack1.zone1"],
					tree.DomainsByLevel["rack"]["rack2.zone1"],
				}

				return tree
			},
			domainParent: map[DomainID]DomainID{
				"rack1.zone1": "zone1",
				"rack2.zone1": "zone1",
			},
			domainLevel: map[DomainID]DomainLevel{
				"zone1": "zone",
			},
			expectedError: "",
			expectedNodesFirstSubset: map[string]bool{
				"node-1": true,
			},
		},
		{
			name: "successful topology allocation - required equal preferred",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				RequiredCPUsPerTask: 500,
				RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{
						Topology:       "test-topology",
						RequiredLevel:  "rack",
						PreferredLevel: "rack",
					},
				),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
					Labels: map[string]string{
						"zone": "zone1",
						"rack": "rack1",
					},
				},
				"node-2": {
					CPUMillis:  400,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
					Labels: map[string]string{
						"zone": "zone1",
						"rack": "rack2",
					},
				},
			},
			nodesToDomains: map[string]DomainID{
				"node-1": "rack1.zone1",
				"node-2": "rack2.zone1",
			},
			setupTopologyTree: func() *Info {
				tree := &Info{
					Name:      "test-topology",
					VectorMap: resource_info.NewResourceVectorMap(),
					TopologyResource: &kaiv1alpha1.Topology{
						Spec: kaiv1alpha1.TopologySpec{
							Levels: []kaiv1alpha1.TopologyLevel{
								{NodeLabel: "zone"},
								{NodeLabel: "rack"},
							},
						},
					},
					DomainsByLevel: map[DomainLevel]LevelDomainInfos{
						"rack": {
							"rack1.zone1": {
								ID:                    "rack1.zone1",
								Level:                 "rack",
								Nodes:                 map[string]*node_info.NodeInfo{},
								IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
							},
							"rack2.zone1": {
								ID:                    "rack2.zone1",
								Level:                 "rack",
								Nodes:                 map[string]*node_info.NodeInfo{},
								IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
							},
						},
						"zone": {
							"zone1": {
								ID:                    "zone1",
								Level:                 "zone",
								Nodes:                 map[string]*node_info.NodeInfo{},
								IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
							},
						},
					},
				}

				tree.DomainsByLevel[rootLevel] = map[DomainID]*DomainInfo{
					rootDomainId: tree.DomainsByLevel["zone"]["zone1"],
				}

				// Set parent relationships
				tree.DomainsByLevel["zone"]["zone1"].Children = []*DomainInfo{
					tree.DomainsByLevel["rack"]["rack1.zone1"],
					tree.DomainsByLevel["rack"]["rack2.zone1"],
				}

				return tree
			},
			domainParent: map[DomainID]DomainID{
				"rack1.zone1": "zone1",
				"rack2.zone1": "zone1",
			},
			domainLevel: map[DomainID]DomainLevel{
				"zone1": "zone",
			},
			expectedError: "",
			expectedNodesFirstSubset: map[string]bool{
				"node-1": true,
			},
		},
		{
			name: "no topology constraint - early return",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				RequiredCPUsPerTask: 500,
				RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					nil,
				),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
			},
			setupTopologyTree: func() *Info {
				return &Info{
					Name:      "test-topology",
					VectorMap: resource_info.NewResourceVectorMap(),
					TopologyResource: &kaiv1alpha1.Topology{
						Spec: kaiv1alpha1.TopologySpec{
							Levels: []kaiv1alpha1.TopologyLevel{
								{NodeLabel: "zone"},
							},
						},
					},
				}
			},
			expectedError: "",
		},
		{
			name: "topology not found - error",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				Namespace:           "test-namespace",
				RequiredCPUsPerTask: 500,
				RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{
						Topology: "nonexistent-topology",
					},
				),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
			},
			setupTopologyTree: func() *Info {
				return &Info{
					Name:      "test-topology",
					VectorMap: resource_info.NewResourceVectorMap(),
					TopologyResource: &kaiv1alpha1.Topology{
						Spec: kaiv1alpha1.TopologySpec{
							Levels: []kaiv1alpha1.TopologyLevel{
								{NodeLabel: "zone"},
							},
						},
					},
				}
			},
			expectedJobFitErrors: []string{"Requested topology nonexistent-topology does not exist"},
		},
		{
			name: "insufficient allocatable pods - no domains found",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				RequiredCPUsPerTask: 2000, // Too much for any node
				RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{
						Topology:      "test-topology",
						RequiredLevel: "zone",
					},
				),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
					Labels: map[string]string{
						"zone": "zone1",
					},
				},
			},
			nodesToDomains: map[string]DomainID{
				"node-1": "zone1",
			},
			setupTopologyTree: func() *Info {
				tree := &Info{
					Name:      "test-topology",
					VectorMap: resource_info.NewResourceVectorMap(),
					TopologyResource: &kaiv1alpha1.Topology{
						Spec: kaiv1alpha1.TopologySpec{
							Levels: []kaiv1alpha1.TopologyLevel{
								{NodeLabel: "zone"},
							},
						},
					},
					DomainsByLevel: map[DomainLevel]LevelDomainInfos{
						"zone": {
							"zone1": {
								ID:                    "zone1",
								Level:                 "zone",
								Nodes:                 map[string]*node_info.NodeInfo{},
								IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
							},
						},
					},
				}

				tree.DomainsByLevel[rootLevel] = map[DomainID]*DomainInfo{
					rootDomainId: tree.DomainsByLevel["zone"]["zone1"],
				}

				return tree
			},
			expectedJobFitErrors: []string{"topology test-topology, requirement zone couldn't be satisfied for job </test-job>: not enough resources in zone1 to allocate the job"},
		},
		{
			name: "no zone fits the job - one fit error per zone",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				RequiredCPUsPerTask: 750,
				RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{
						Topology:      "test-topology",
						RequiredLevel: "zone",
					},
				),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {CPUMillis: 1000, MaxTaskNum: ptr.To(100), Labels: map[string]string{"zone": "zone1"}},
				"node-2": {CPUMillis: 1000, MaxTaskNum: ptr.To(100), Labels: map[string]string{"zone": "zone2"}},
			},
			nodesToDomains: map[string]DomainID{
				"node-1": "zone1",
				"node-2": "zone2",
			},
			setupTopologyTree: func() *Info {
				zone := func(id DomainID) *DomainInfo {
					return &DomainInfo{
						ID:                    id,
						Level:                 "zone",
						Nodes:                 map[string]*node_info.NodeInfo{},
						IdleOrReleasingVector: resource_info.NewResource(1000, 0, 0).ToVector(testVectorMap),
					}
				}
				zone1, zone2 := zone("zone1"), zone("zone2")
				root := &DomainInfo{
					ID:                    rootDomainId,
					Level:                 rootLevel,
					Nodes:                 map[string]*node_info.NodeInfo{},
					IdleOrReleasingVector: resource_info.NewResource(2000, 0, 0).ToVector(testVectorMap),
				}
				root.AddChild(zone1)
				root.AddChild(zone2)
				return &Info{
					Name:      "test-topology",
					VectorMap: resource_info.NewResourceVectorMap(),
					TopologyResource: &kaiv1alpha1.Topology{
						Spec: kaiv1alpha1.TopologySpec{
							Levels: []kaiv1alpha1.TopologyLevel{{NodeLabel: "zone"}},
						},
					},
					DomainsByLevel: map[DomainLevel]LevelDomainInfos{
						"zone":    {"zone1": zone1, "zone2": zone2},
						rootLevel: {rootDomainId: root},
					},
				}
			},
			expectedJobFitErrors: []string{
				"node-group zone1 can allocate only 1 of 2 required pods",
				"node-group zone2 can allocate only 1 of 2 required pods",
				"topology test-topology, requirement zone couldn't be satisfied for job </test-job>",
			},
		},
		{
			name: "successful allocation with mixed GPU tasks - usePodCountAccounting returns false",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				RequiredCPUsPerTask: 2000,
				RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{
						Topology:       "test-topology",
						RequiredLevel:  "zone",
						PreferredLevel: "rack",
					},
				),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending, RequiredGPUs: ptr.To(int64(1))}, // Task with GPU
					{State: pod_status.Pending, RequiredGPUs: ptr.To(int64(0))}, // Task without GPU
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					CPUMillis:  2000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
					Labels: map[string]string{
						"rack": "rack1",
						"zone": "zone1",
					},
				},
				"node-2": {
					CPUMillis:  2000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
					Labels: map[string]string{
						"rack": "rack2",
						"zone": "zone1",
					},
				},
			},
			nodesToDomains: map[string]DomainID{
				"node-1": "rack1.zone1",
				"node-2": "rack2.zone1",
			},
			setupTopologyTree: func() *Info {
				tree := &Info{
					Name:      "test-topology",
					VectorMap: resource_info.NewResourceVectorMap(),
					TopologyResource: &kaiv1alpha1.Topology{
						Spec: kaiv1alpha1.TopologySpec{
							Levels: []kaiv1alpha1.TopologyLevel{
								{NodeLabel: "zone"},
								{NodeLabel: "rack"},
							},
						},
					},
					DomainsByLevel: map[DomainLevel]LevelDomainInfos{
						"rack": {
							"rack1.zone1": {
								ID:                    "rack1.zone1",
								Level:                 "rack",
								Nodes:                 map[string]*node_info.NodeInfo{},
								IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
								AllocatablePods:       allocatablePodsNotSet,
							},
							"rack2.zone1": {
								ID:                    "rack2.zone1",
								Level:                 "rack",
								Nodes:                 map[string]*node_info.NodeInfo{},
								IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
								AllocatablePods:       allocatablePodsNotSet,
							},
						},
						"zone": {
							"zone1": {
								ID:                    "zone1",
								Level:                 "zone",
								Nodes:                 map[string]*node_info.NodeInfo{},
								IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
								AllocatablePods:       allocatablePodsNotSet,
							},
						},
					},
				}

				tree.DomainsByLevel[rootLevel] = map[DomainID]*DomainInfo{
					rootDomainId: tree.DomainsByLevel["zone"]["zone1"],
				}

				// Set parent relationships
				tree.DomainsByLevel["zone"]["zone1"].Children = []*DomainInfo{
					tree.DomainsByLevel["rack"]["rack1.zone1"],
					tree.DomainsByLevel["rack"]["rack2.zone1"],
				}

				return tree
			},
			domainParent: map[DomainID]DomainID{
				"rack1.zone1": "zone1",
				"rack2.zone1": "zone1",
			},
			domainLevel: map[DomainID]DomainLevel{
				"zone1": "zone",
			},
			expectedError: "",
			expectedNodesFirstSubset: map[string]bool{
				"node-1": true,
				"node-2": true,
			},
		},
		{
			name: "getJobAllocatableDomains constrain definition error",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				RequiredCPUsPerTask: 500,
				RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{
						Topology:       "test-topology",
						RequiredLevel:  "nonexistent-level",
						PreferredLevel: "rack",
					},
				),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
			},
			nodesToDomains: map[string]DomainID{
				"node-1": "rack1.zone1",
			},
			setupTopologyTree: func() *Info {
				tree := &Info{
					Name:      "test-topology",
					VectorMap: resource_info.NewResourceVectorMap(),
					TopologyResource: &kaiv1alpha1.Topology{
						Spec: kaiv1alpha1.TopologySpec{
							Levels: []kaiv1alpha1.TopologyLevel{
								{NodeLabel: "zone"},
								{NodeLabel: "rack"},
							},
						},
					},
					DomainsByLevel: map[DomainLevel]LevelDomainInfos{
						"rack": {
							"rack1.zone1": {
								ID:                    "rack1.zone1",
								Level:                 "rack",
								Nodes:                 map[string]*node_info.NodeInfo{},
								IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
							},
						},
						"zone": {
							"zone1": {
								ID:                    "zone1",
								Level:                 "zone",
								Nodes:                 map[string]*node_info.NodeInfo{},
								IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
							},
						},
					},
				}

				tree.DomainsByLevel[rootLevel] = map[DomainID]*DomainInfo{
					rootDomainId: tree.DomainsByLevel["zone"]["zone1"],
				}

				// Set parent relationships
				tree.DomainsByLevel["zone"]["zone1"].Children = []*DomainInfo{
					tree.DomainsByLevel["rack"]["rack1.zone1"],
				}

				return tree
			},
			domainParent: map[DomainID]DomainID{
				"rack1.zone1": "zone1",
			},
			domainLevel: map[DomainID]DomainLevel{
				"zone1": "zone",
			},
			expectedError: "topology constraint error: sub-group  specified 'nonexistent-level' as the required topology constraint level, but the topology tree 'test-topology' does not contain a level with this name",
		},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Logf("test %d: %s", i, tt.name)
			// Setup test data
			jobName := tt.job.Name
			clusterPodGroups := append(tt.allocatedPodGroups, tt.job)
			vectorMap := resource_info.NewResourceVectorMap()
			jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(clusterPodGroups, vectorMap)
			nodesInfoMap := nodes_fake.BuildNodesInfoMap(tt.nodes, tasksToNodeMap, nil, vectorMap)
			job := jobsInfoMap[common_info.NewPodGroupID(tt.job.Namespace, jobName)]

			// Setup topology tree
			topologyTree := tt.setupTopologyTree()
			if tt.nodesToDomains != nil {
				for nodeName, domainId := range tt.nodesToDomains {
					nodeInfo := nodesInfoMap[nodeName]
					leafLevel := len(topologyTree.TopologyResource.Spec.Levels) - 1
					domain := topologyTree.DomainsByLevel[DomainLevel(topologyTree.TopologyResource.Spec.Levels[leafLevel].NodeLabel)][domainId]
					for domain != nil {
						domain.AddNode(nodeInfo)
						parentDomainId := tt.domainParent[domain.ID]
						parentDomainLevel := tt.domainLevel[parentDomainId]
						domain = topologyTree.DomainsByLevel[parentDomainLevel][parentDomainId]
					}
				}
			}

			// Setup plugin
			plugin := &topologyPlugin{
				TopologyTrees: map[string]*Info{
					"test-topology": topologyTree,
				},
				subGroupNodeScores: map[subgroupName]map[string]float64{},
			}

			// Call the function under test
			subsets, err := plugin.subSetNodesFn(job, &job.RootSubGroupSet.SubGroupInfo,
				job.RootSubGroupSet.GetDescendantPodSets(), podgroup_info.GetTasksToAllocate(job, nil, nil,
					podgroup_info.RealTaskAllocation),
				maps.Values(nodesInfoMap))

			// Check error
			if tt.expectedError != "" {
				if err == nil {
					t.Errorf("expected error '%s', but got nil", tt.expectedError)
					return
				}
				if err.Error() != tt.expectedError {
					t.Errorf("expected error '%s', but got '%s'", tt.expectedError, err.Error())
				}
				return
			}

			var jobFitErrors []string
			for _, fitError := range job.JobFitErrors {
				jobFitErrors = append(jobFitErrors, fitError.Messages()...)
			}
			assert.ElementsMatch(t, tt.expectedJobFitErrors, jobFitErrors)

			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}

			// Verify nodes
			if tt.expectedNodesFirstSubset != nil {
				if len(subsets) == 0 {
					t.Errorf("expected subsets to be filled with %v, but got nil", tt.expectedNodesFirstSubset)
				}
				if len(subsets[0]) != len(tt.expectedNodesFirstSubset) {
					t.Errorf("expected subsets to be filled with %v, but got %v", tt.expectedNodesFirstSubset, subsets[0])
				}
				for _, node := range subsets[0] {
					_, ok := tt.expectedNodesFirstSubset[node.Name]
					assert.True(t, ok, "expected node %s to be in subset %v", node.Name, tt.expectedNodesFirstSubset)
				}
			}
		})
	}
}

func TestTopologyPlugin_calculateRelevantDomainLevels(t *testing.T) {
	tests := []struct {
		name           string
		subGroupSet    *subgroup_info.SubGroupSet
		topologyTree   *Info
		expectedLevels []DomainLevel
		expectedError  string
	}{
		{
			name: "both required and preferred placement specified",
			subGroupSet: subgroup_info.NewSubGroupSet("test-subgroup",
				&topology_info.TopologyConstraintInfo{
					Topology:       "test-topology",
					RequiredLevel:  "zone",
					PreferredLevel: "rack",
				},
			),
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "datacenter"},
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
			},
			expectedLevels: []DomainLevel{
				"rack",
				"zone",
			},
			expectedError: "",
		},
		{
			name: "only required placement specified",
			subGroupSet: subgroup_info.NewSubGroupSet("test-subgroup",
				&topology_info.TopologyConstraintInfo{
					Topology:      "test-topology",
					RequiredLevel: "zone",
				},
			),
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "datacenter"},
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
			},
			expectedLevels: []DomainLevel{
				"zone",
			},
			expectedError: "",
		},
		{
			name: "only preferred placement specified",
			subGroupSet: subgroup_info.NewSubGroupSet("test-subgroup",
				&topology_info.TopologyConstraintInfo{
					Topology:       "test-topology",
					PreferredLevel: "rack",
				},
			),
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "datacenter"},
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
			},
			expectedLevels: []DomainLevel{
				"rack",
				"zone",
				"datacenter",
				"root",
			},
			expectedError: "",
		},
		{
			name: "no placement annotations specified",
			subGroupSet: subgroup_info.NewSubGroupSet("test-subgroup",
				&topology_info.TopologyConstraintInfo{
					Topology: "test-topology",
				},
			),
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
			},
			expectedLevels: nil,
			expectedError:  "no topology constraints were found for subgroup test-subgroup, with topology name test-topology",
		},
		{
			name: "required placement not found in topology",
			subGroupSet: subgroup_info.NewSubGroupSet("test-subgroup",
				&topology_info.TopologyConstraintInfo{
					Topology:      "test-topology",
					RequiredLevel: "nonexistent",
				},
			),
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
			},
			expectedLevels: nil,
			expectedError:  "topology constraint error: sub-group test-subgroup specified 'nonexistent' as the required topology constraint level, but the topology tree 'test-topology' does not contain a level with this name",
		},
		{
			name: "preferred placement not found in topology",
			subGroupSet: subgroup_info.NewSubGroupSet("test-subgroup",
				&topology_info.TopologyConstraintInfo{
					Topology:       "test-topology",
					PreferredLevel: "nonexistent",
				},
			),
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
			},
			expectedLevels: nil,
			expectedError:  "topology constraint error: sub-group test-subgroup specified 'nonexistent' as the preferred topology constraint level, but the topology tree 'test-topology' does not contain a level with this name",
		},
		{
			name: "required placement at first level",
			subGroupSet: subgroup_info.NewSubGroupSet("test-subgroup",
				&topology_info.TopologyConstraintInfo{
					Topology:      "test-topology",
					RequiredLevel: "rack",
				},
			),
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "datacenter"},
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
			},
			expectedLevels: []DomainLevel{
				"rack",
			},
			expectedError: "",
		},
		{
			name: "preferred placement at first level",
			subGroupSet: subgroup_info.NewSubGroupSet("test-subgroup",
				&topology_info.TopologyConstraintInfo{
					Topology:       "test-topology",
					PreferredLevel: "rack",
				},
			),
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "datacenter"},
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
			},
			expectedLevels: []DomainLevel{
				"rack",
				"zone",
				"datacenter",
				"root",
			},
			expectedError: "",
		},
		{
			name: "preferred placement at middle level",
			subGroupSet: subgroup_info.NewSubGroupSet("test-subgroup",
				&topology_info.TopologyConstraintInfo{
					Topology:       "test-topology",
					PreferredLevel: "zone",
				},
			),
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "datacenter"},
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
			},
			expectedLevels: []DomainLevel{
				"zone",
				"datacenter",
				"root",
			},
			expectedError: "",
		},
		{
			name: "single level topology with preferred placement",
			subGroupSet: subgroup_info.NewSubGroupSet("test-subgroup",
				&topology_info.TopologyConstraintInfo{
					Topology:       "test-topology",
					PreferredLevel: "zone",
				},
			),
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "zone"},
						},
					},
				},
			},
			expectedLevels: []DomainLevel{
				"zone",
				"root",
			},
			expectedError: "",
		},
		{
			name: "complex topology with multiple levels",
			subGroupSet: subgroup_info.NewSubGroupSet("test-subgroup",
				&topology_info.TopologyConstraintInfo{
					Topology:       "test-topology",
					RequiredLevel:  "region",
					PreferredLevel: "zone",
				},
			),
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "datacenter"},
							{NodeLabel: "region"},
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
			},
			expectedLevels: []DomainLevel{
				"zone",
				"region",
			},
			expectedError: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plugin := &topologyPlugin{}

			result, err := plugin.calculateRelevantDomainLevels(&tt.subGroupSet.SubGroupInfo, tt.topologyTree, rootLevel)

			// Check error
			if tt.expectedError != "" {
				if err == nil {
					t.Errorf("expected error '%s', but got nil", tt.expectedError)
					return
				}
				if err.Error() != tt.expectedError {
					t.Errorf("expected error '%s', but got '%s'", tt.expectedError, err.Error())
				}
				return
			}

			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}

			// Check result
			if tt.expectedLevels == nil {
				if result != nil {
					t.Errorf("expected nil result, but got %v", result)
				}
				return
			}

			if result == nil {
				t.Errorf("expected result %v, but got nil", tt.expectedLevels)
				return
			}

			// Compare maps
			if len(result) != len(tt.expectedLevels) {
				t.Errorf("expected %d levels, but got %d", len(tt.expectedLevels), len(result))
			}

			if !slices.Equal(result, tt.expectedLevels) {
				t.Errorf("expected %v, but got %v", tt.expectedLevels, result)
			}
		})
	}
}

func TestCalcTreeCapacity(t *testing.T) {
	twoRacksOneZoneTree := func() *Info {
		tree := &Info{
			Name: "test-topology",
			TopologyResource: &kaiv1alpha1.Topology{
				Spec: kaiv1alpha1.TopologySpec{
					Levels: []kaiv1alpha1.TopologyLevel{
						{NodeLabel: "zone"},
						{NodeLabel: "rack"},
					},
				},
			},
			VectorMap: testVectorMap,
			DomainsByLevel: map[DomainLevel]LevelDomainInfos{
				"rack": {
					"rack1.zone1": {
						ID:                    "rack1.zone1",
						Level:                 "rack",
						Nodes:                 map[string]*node_info.NodeInfo{},
						IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
					},
					"rack2.zone1": {
						ID:                    "rack2.zone1",
						Level:                 "rack",
						Nodes:                 map[string]*node_info.NodeInfo{},
						IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
					},
				},
				"zone": {
					"zone1": {
						ID:                    "zone1",
						Level:                 "zone",
						Nodes:                 map[string]*node_info.NodeInfo{},
						IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
					},
				},
			},
		}

		tree.DomainsByLevel[rootLevel] = map[DomainID]*DomainInfo{
			rootDomainId: tree.DomainsByLevel["zone"]["zone1"],
		}

		// Set parent relationships
		tree.DomainsByLevel["zone"]["zone1"].Children = []*DomainInfo{
			tree.DomainsByLevel["rack"]["rack1.zone1"],
			tree.DomainsByLevel["rack"]["rack2.zone1"],
		}

		return tree
	}

	tests := []struct {
		name                       string
		job                        *jobs_fake.TestJobBasic
		allocatedPodGroups         []*jobs_fake.TestJobBasic
		nodes                      map[string]nodes_fake.TestNodeBasic
		nodesToDomains             map[string]DomainID
		setupTopologyTree          func() *Info
		domainParent               map[DomainID]DomainID
		domainLevel                map[DomainID]DomainLevel
		expectedMaxAllocatablePods int
		expectedDomains            map[DomainID]*DomainInfo
	}{
		{
			name: "two level topology - parent takes child values when children can allocate full job",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				RequiredCPUsPerTask: 500,
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
				"node-2": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
			},
			nodesToDomains: map[string]DomainID{
				"node-1": "rack1.zone1",
				"node-2": "rack2.zone1",
			},
			setupTopologyTree: twoRacksOneZoneTree,
			domainParent: map[DomainID]DomainID{
				"rack1.zone1": "zone1",
				"rack2.zone1": "zone1",
			},
			domainLevel: map[DomainID]DomainLevel{
				"zone1": "zone",
			},
			expectedMaxAllocatablePods: 4,
			expectedDomains: map[DomainID]*DomainInfo{
				"rack1.zone1": {
					ID:              "rack1.zone1",
					Level:           "rack",
					AllocatablePods: 2,
				},
				"rack2.zone1": {
					ID:              "rack2.zone1",
					Level:           "rack",
					AllocatablePods: 2,
				},
				"zone1": {
					ID:              "zone1",
					Level:           "zone",
					AllocatablePods: 4,
				},
			},
		},
		{
			name: "children cannot allocate full job individually - parent sums allocations",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				RequiredCPUsPerTask: 800, // Each node can only fit 1 pod (1000/800 = 1)
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
				"node-2": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
			},
			nodesToDomains: map[string]DomainID{
				"node-1": "rack1.zone1",
				"node-2": "rack2.zone1",
			},
			setupTopologyTree: twoRacksOneZoneTree,
			domainParent: map[DomainID]DomainID{
				"rack1.zone1": "zone1",
				"rack2.zone1": "zone1",
			},
			domainLevel: map[DomainID]DomainLevel{
				"zone1": "zone",
			},
			expectedMaxAllocatablePods: 2,
			expectedDomains: map[DomainID]*DomainInfo{
				"rack1.zone1": {
					ID:              "rack1.zone1",
					Level:           "rack",
					AllocatablePods: 1, // Can only fit 1 pod
				},
				"rack2.zone1": {
					ID:              "rack2.zone1",
					Level:           "rack",
					AllocatablePods: 1, // Can only fit 1 pod
				},
				"zone1": {
					ID:              "zone1",
					Level:           "zone",
					AllocatablePods: 2, // Sum of children allocations: 1 + 1
				},
			},
		},
		{
			name: "mixed distances - parent takes minimum distance",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				RequiredCPUsPerTask: 500,
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					CPUMillis:  500,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
				"node-2": {
					CPUMillis:  500,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
				"node-3": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
			},
			nodesToDomains: map[string]DomainID{
				"node-1": "rack1.zone1",
				"node-2": "rack1.zone1",
				"node-3": "rack2.zone1",
			},
			setupTopologyTree: twoRacksOneZoneTree,
			domainParent: map[DomainID]DomainID{
				"rack1.zone1": "zone1",
				"rack2.zone1": "zone1",
			},
			domainLevel: map[DomainID]DomainLevel{
				"zone1": "zone",
			},
			expectedMaxAllocatablePods: 4,
			expectedDomains: map[DomainID]*DomainInfo{
				"rack1.zone1": {
					ID:              "rack1.zone1",
					Level:           "rack",
					AllocatablePods: 2,
				},
				"rack2.zone1": {
					ID:              "rack2.zone1",
					Level:           "rack",
					AllocatablePods: 2,
				},
				"zone1": {
					ID:              "zone1",
					Level:           "zone",
					AllocatablePods: 4,
				},
			},
		},
		{
			name: "no leaf domains - no allocatable domains",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				RequiredCPUsPerTask: 2000, // Too much for any node
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
			},
			nodesToDomains: map[string]DomainID{
				"node-1": "zone1",
			},
			setupTopologyTree: func() *Info {
				tree := &Info{
					Name: "test-topology",
					TopologyResource: &kaiv1alpha1.Topology{
						Spec: kaiv1alpha1.TopologySpec{
							Levels: []kaiv1alpha1.TopologyLevel{
								{NodeLabel: "zone"},
							},
						},
					},
					DomainsByLevel: map[DomainLevel]LevelDomainInfos{
						"zone": {
							"zone1": {
								ID:                    "zone1",
								Level:                 "zone",
								Nodes:                 map[string]*node_info.NodeInfo{},
								IdleOrReleasingVector: resource_info.NewResource(0, 0, 0).ToVector(testVectorMap),
							},
						},
					},
				}

				tree.DomainsByLevel[rootLevel] = map[DomainID]*DomainInfo{
					rootDomainId: tree.DomainsByLevel["zone"]["zone1"],
				}

				return tree
			},
			expectedMaxAllocatablePods: 0,
			expectedDomains:            map[DomainID]*DomainInfo{
				// No domains should have allocations since no nodes can accommodate the job
			},
		},
		{
			name: "Can pipeline on domain with releasing pods",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				RequiredCPUsPerTask: 500,
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			allocatedPodGroups: []*jobs_fake.TestJobBasic{
				{
					Name:                "running-job",
					RequiredCPUsPerTask: 500,
					Tasks: []*tasks_fake.TestTaskBasic{
						{
							State:    pod_status.Releasing,
							NodeName: "node-1",
						},
						{
							State:    pod_status.Releasing,
							NodeName: "node-2",
						},
					},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
				"node-2": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
			},
			nodesToDomains: map[string]DomainID{
				"node-1": "rack1.zone1",
				"node-2": "rack2.zone1",
			},
			setupTopologyTree: twoRacksOneZoneTree,
			domainParent: map[DomainID]DomainID{
				"rack1.zone1": "zone1",
				"rack2.zone1": "zone1",
			},
			domainLevel: map[DomainID]DomainLevel{
				"zone1": "zone",
			},
			expectedMaxAllocatablePods: 4,
			expectedDomains: map[DomainID]*DomainInfo{
				"rack1.zone1": {
					ID:              "rack1.zone1",
					Level:           "rack",
					AllocatablePods: 2,
				},
				"rack2.zone1": {
					ID:              "rack2.zone1",
					Level:           "rack",
					AllocatablePods: 2,
				},
				"zone1": {
					ID:              "zone1",
					Level:           "zone",
					AllocatablePods: 4,
				},
			},
		},
		{
			name: "Job requests 0 resources - set maximal amount of pods on each node",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				RequiredCPUsPerTask: 0,
				IsBestEffortJob:     true, // ensures tasks are generated with no requested resources
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
					{State: pod_status.Pending},
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
				"node-2": {
					CPUMillis:  1000,
					GPUs:       6,
					MaxTaskNum: ptr.To(100),
				},
			},
			nodesToDomains: map[string]DomainID{
				"node-1": "rack1.zone1",
				"node-2": "rack2.zone1",
			},
			setupTopologyTree: twoRacksOneZoneTree,
			domainParent: map[DomainID]DomainID{
				"rack1.zone1": "zone1",
				"rack2.zone1": "zone1",
			},
			domainLevel: map[DomainID]DomainLevel{
				"zone1": "zone",
			},
			expectedMaxAllocatablePods: 8,
			expectedDomains: map[DomainID]*DomainInfo{
				"rack1.zone1": {
					ID:              "rack1.zone1",
					Level:           "rack",
					AllocatablePods: 4,
				},
				"rack2.zone1": {
					ID:              "rack2.zone1",
					Level:           "rack",
					AllocatablePods: 4,
				},
				"zone1": {
					ID:              "zone1",
					Level:           "zone",
					AllocatablePods: 8,
				},
			},
		},
		{
			name: "fractional GPU - all devices partially allocated, remaining capacity accommodates pods",
			job: &jobs_fake.TestJobBasic{
				Name:                "pending-job",
				RequiredGPUsPerTask: 0.4,
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			allocatedPodGroups: []*jobs_fake.TestJobBasic{
				{
					Name:                "running-job",
					RequiredGPUsPerTask: 0.5,
					Tasks: []*tasks_fake.TestTaskBasic{
						{State: pod_status.Running, NodeName: "node-1", GPUGroups: []string{"GPU-0"}},
						{State: pod_status.Running, NodeName: "node-1", GPUGroups: []string{"GPU-1"}},
					},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					GPUs:       2,
					GPUMemory:  1000,
					MaxTaskNum: ptr.To(100),
				},
			},
			nodesToDomains: map[string]DomainID{
				"node-1": "rack1.zone1",
			},
			setupTopologyTree: twoRacksOneZoneTree,
			domainParent: map[DomainID]DomainID{
				"rack1.zone1": "zone1",
				"rack2.zone1": "zone1",
			},
			domainLevel: map[DomainID]DomainLevel{
				"zone1": "zone",
			},
			expectedMaxAllocatablePods: 2,
			expectedDomains: map[DomainID]*DomainInfo{
				"rack1.zone1": {
					ID:              "rack1.zone1",
					Level:           "rack",
					AllocatablePods: 2,
				},
				"rack2.zone1": {
					ID:              "rack2.zone1",
					Level:           "rack",
					AllocatablePods: 0,
				},
				"zone1": {
					ID:              "zone1",
					Level:           "zone",
					AllocatablePods: 2,
				},
			},
		},
		{
			name: "fractional GPU - single partially-used device with remaining capacity",
			job: &jobs_fake.TestJobBasic{
				Name:                "pending-job",
				RequiredGPUsPerTask: 0.4,
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
				},
			},
			allocatedPodGroups: []*jobs_fake.TestJobBasic{
				{
					Name:                "running-job",
					RequiredGPUsPerTask: 0.5,
					Tasks: []*tasks_fake.TestTaskBasic{
						{State: pod_status.Running, NodeName: "node-1", GPUGroups: []string{"GPU-0"}},
					},
				},
			},
			nodes: map[string]nodes_fake.TestNodeBasic{
				"node-1": {
					GPUs:       1,
					GPUMemory:  1000,
					MaxTaskNum: ptr.To(100),
				},
			},
			nodesToDomains: map[string]DomainID{
				"node-1": "rack1.zone1",
			},
			setupTopologyTree: twoRacksOneZoneTree,
			domainParent: map[DomainID]DomainID{
				"rack1.zone1": "zone1",
				"rack2.zone1": "zone1",
			},
			domainLevel: map[DomainID]DomainLevel{
				"zone1": "zone",
			},
			expectedMaxAllocatablePods: 1,
			expectedDomains: map[DomainID]*DomainInfo{
				"rack1.zone1": {
					ID:              "rack1.zone1",
					Level:           "rack",
					AllocatablePods: 1,
				},
				"rack2.zone1": {
					ID:              "rack2.zone1",
					Level:           "rack",
					AllocatablePods: 0,
				},
				"zone1": {
					ID:              "zone1",
					Level:           "zone",
					AllocatablePods: 1,
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			jobName := tt.job.Name
			clusterPodGroups := append(tt.allocatedPodGroups, tt.job)
			vectorMap := resource_info.NewResourceVectorMap()
			jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(clusterPodGroups, vectorMap)
			nodesInfoMap := nodes_fake.BuildNodesInfoMap(tt.nodes, tasksToNodeMap, nil, vectorMap)
			job := jobsInfoMap[common_info.NewPodGroupID(tt.job.Namespace, jobName)]

			topologyTree := tt.setupTopologyTree()
			for nodeName, domainId := range tt.nodesToDomains {
				nodeInfo := nodesInfoMap[nodeName]
				leafLevel := len(topologyTree.TopologyResource.Spec.Levels) - 1
				domain := topologyTree.DomainsByLevel[DomainLevel(topologyTree.TopologyResource.Spec.Levels[leafLevel].NodeLabel)][domainId]
				for domain != nil {
					domain.AddNode(nodeInfo)
					parentDomainId := tt.domainParent[domain.ID]
					parentDomainLevel := tt.domainLevel[parentDomainId]
					domain = topologyTree.DomainsByLevel[parentDomainLevel][parentDomainId]
				}
			}

			tasks := podgroup_info.GetTasksToAllocate(job, nil, nil, podgroup_info.RealTaskAllocation)
			calcTreeCapacity(tasks, topologyTree.DomainsByLevel[rootLevel][rootDomainId])
			maxAllocatablePods := topologyTree.DomainsByLevel[rootLevel][rootDomainId].AllocatablePods

			// Assert
			if maxAllocatablePods != tt.expectedMaxAllocatablePods {
				t.Errorf("expected max allocatable pods %d, got %d", tt.expectedMaxAllocatablePods, maxAllocatablePods)
			}

			if len(tt.expectedDomains) == 0 {
				// Check that no domains have allocations
				for _, levelDomains := range topologyTree.DomainsByLevel {
					for _, domain := range levelDomains {
						if domain.AllocatablePods != 0 {
							t.Errorf("expected domain %s to have 0 AllocatablePods, got %d",
								domain.ID, domain.AllocatablePods)
						}
					}
				}
				return
			}

			for domainID, expectedDomain := range tt.expectedDomains {
				actualDomain, exists := topologyTree.DomainsByLevel[expectedDomain.Level][domainID]
				if !exists {
					t.Errorf("expected domain %s not found", domainID)
					continue
				}
				if actualDomain.AllocatablePods != expectedDomain.AllocatablePods {
					t.Errorf("domain %s: expected AllocatablePods %d, got %d",
						domainID, expectedDomain.AllocatablePods, actualDomain.AllocatablePods)
				}
			}
		})
	}
}

func TestTopologyPlugin_getJobAllocatableDomains(t *testing.T) {
	newTestSubGroup := func(constraint *topology_info.TopologyConstraintInfo, minAvailable int32) *subgroup_info.SubGroupSet {
		sgs := subgroup_info.NewSubGroupSet("test", constraint)
		sgs.AddPodSet(subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, minAvailable, nil))
		return sgs
	}

	tests := []struct {
		name              string
		job               *jobs_fake.TestJobBasic
		topologyTree      *Info
		expectedDomains   []*DomainInfo
		expectedError     string
		expectedFitErrors []common_info.JobFitError
	}{
		{
			name: "return multi domain",
			job: &jobs_fake.TestJobBasic{
				Name: "test-job",
				RootSubGroupSet: newTestSubGroup(&topology_info.TopologyConstraintInfo{
					RequiredLevel:  "zone",
					PreferredLevel: "rack",
				}, 2),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			topologyTree: &Info{
				Name: "test-topology",
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
				DomainsByLevel: map[DomainLevel]LevelDomainInfos{
					"rack": {
						"rack1.zone1": {
							ID:              "rack1.zone1",
							Level:           "rack",
							AllocatablePods: 2,
						},
						"rack2.zone1": {
							ID:              "rack2.zone1",
							Level:           "rack",
							AllocatablePods: 1,
						},
					},
					"zone": {
						"zone1": {
							ID:              "zone1",
							Level:           "zone",
							AllocatablePods: 3,
						},
					},
				},
			},
			expectedDomains: []*DomainInfo{
				{
					ID:              "rack1.zone1",
					Level:           "rack",
					AllocatablePods: 2,
				},
				{
					ID:              "zone1",
					Level:           "zone",
					AllocatablePods: 3,
				},
			},
			expectedError: "",
		},
		{
			name: "no domains can allocate the job",
			job: &jobs_fake.TestJobBasic{
				Name:      "test-job",
				Namespace: "test-namespace",
				RootSubGroupSet: newTestSubGroup(&topology_info.TopologyConstraintInfo{
					RequiredLevel: "zone",
				}, 2),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
				DomainsByLevel: map[DomainLevel]LevelDomainInfos{
					"rack": {
						"rack1.zone1": {
							ID:              "rack1.zone1",
							Level:           "rack",
							AllocatablePods: 1, // Can only fit 1 pod, job needs 2
						},
					},
					"zone": {
						"zone1": {
							ID:              "zone1",
							Level:           "zone",
							AllocatablePods: 1, // Can only fit 1 pod, job needs 2
						},
					},
				},
			},
			expectedDomains: []*DomainInfo{},
			expectedFitErrors: []common_info.JobFitError{
				common_info.NewTopologyFitError(
					"test-job",
					"test",
					"test-namespace",
					"zone1",
					common_info.UnschedulableWorkloadReason,
					[]string{"node-group zone1 can allocate only 1 of 2 required pods"},
				),
				common_info.NewJobFitError(
					"test-job",
					"test",
					"test-namespace",
					common_info.UnschedulableWorkloadReason,
					[]string{"topology test-topology, requirement zone couldn't be satisfied for job <test-namespace/test-job>, subgroup test"}),
			},
		},
		{
			name: "no domains can allocate the job - using IdleOrReleasingResources",
			job: &jobs_fake.TestJobBasic{
				Name:                "test-job",
				Namespace:           "test-namespace",
				RequiredCPUsPerTask: 0.5,
				RootSubGroupSet: newTestSubGroup(&topology_info.TopologyConstraintInfo{
					RequiredLevel: "zone",
				}, 2),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending, RequiredGPUs: ptr.To(int64(1))},
					{State: pod_status.Pending, RequiredGPUs: ptr.To(int64(0))},
				},
			},
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: testVectorMap,
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
				DomainsByLevel: map[DomainLevel]LevelDomainInfos{
					"rack": {
						"rack1.zone1": {
							ID:                    "rack1.zone1",
							Level:                 "rack",
							IdleOrReleasingVector: resource_info.NewResourceVectorWithValues(500, 3e9, 0, testVectorMap),
							AllocatablePods:       -1,
						},
						"rack2.zone2": {
							ID:                    "rack2.zone2",
							Level:                 "rack",
							IdleOrReleasingVector: resource_info.NewResourceVectorWithValues(600, 3e9, 0, testVectorMap),
							AllocatablePods:       -1,
						},
					},
					"zone": {
						"zone1": {
							ID:                    "zone1",
							Level:                 "zone",
							IdleOrReleasingVector: resource_info.NewResourceVectorWithValues(500, 3e9, 0, testVectorMap),
							AllocatablePods:       -1,
						},
						"zone2": {
							ID:                    "zone2",
							Level:                 "zone",
							IdleOrReleasingVector: resource_info.NewResourceVectorWithValues(600, 3e9, 0, testVectorMap),
							AllocatablePods:       -1,
						},
					},
				},
			},
			expectedDomains: []*DomainInfo{},
			expectedFitErrors: []common_info.JobFitError{
				common_info.NewTopologyFitError(
					"test-job",
					"test",
					"test-namespace",
					"zone1",
					common_info.UnschedulableWorkloadReason,
					[]string{
						"node-group(s) didn't have enough resources: CPU cores",
						"node-group(s) didn't have enough resources: GPUs",
					},
					"zone1 didn't have enough resources: CPU cores, requested: 1, available: 0.5",
					"zone1 didn't have enough resource: GPUs, requested: 1, available: 0",
				),
				common_info.NewTopologyFitError(
					"test-job",
					"test",
					"test-namespace",
					"zone2",
					common_info.UnschedulableWorkloadReason,
					[]string{
						"node-group(s) didn't have enough resources: CPU cores",
						"node-group(s) didn't have enough resources: GPUs",
					},
					"zone2 didn't have enough resources: CPU cores, requested: 1, available: 0.6",
					"zone2 didn't have enough resource: GPUs, requested: 1, available: 0",
				),
				common_info.NewJobFitError(
					"test-job",
					"test",
					"test-namespace",
					common_info.UnschedulableWorkloadReason,
					[]string{"topology test-topology, requirement zone couldn't be satisfied for job <test-namespace/test-job>, subgroup test"},
				),
			},
		},
		{
			name: "no relevant domain levels",
			job: &jobs_fake.TestJobBasic{
				Name: "test-job",
				RootSubGroupSet: newTestSubGroup(&topology_info.TopologyConstraintInfo{
					RequiredLevel:  "zone",
					PreferredLevel: "rack",
				}, 1),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
				},
			},
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "datacenter"},
							{NodeLabel: "region"},
						},
					},
				},
				DomainsByLevel: map[DomainLevel]LevelDomainInfos{
					"datacenter": {
						"datacenter1": {
							ID:              "datacenter1",
							Level:           "datacenter",
							AllocatablePods: 1,
						},
					},
				},
			},
			expectedDomains: nil,
			expectedError:   "topology constraint error: sub-group test specified 'zone' as the required topology constraint level, but the topology tree 'test-topology' does not contain a level with this name",
		},
		{
			name: "complex topology with multiple levels",
			job: &jobs_fake.TestJobBasic{
				Name: "test-job",
				RootSubGroupSet: newTestSubGroup(&topology_info.TopologyConstraintInfo{
					RequiredLevel:  "region",
					PreferredLevel: "zone",
				}, 3),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "datacenter"},
							{NodeLabel: "region"},
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
				DomainsByLevel: map[DomainLevel]LevelDomainInfos{
					"rack": {
						"rack1.zone1.region1": {
							ID:              "rack1.zone1.region1",
							Level:           "rack",
							AllocatablePods: 3,
						},
						"rack2.zone1.region1": {
							ID:              "rack2.zone1.region1",
							Level:           "rack",
							AllocatablePods: 3,
						},
					},
					"zone": {
						"zone1.region1": {
							ID:              "zone1.region1",
							Level:           "zone",
							AllocatablePods: 6,
						},
					},
					"region": {
						"region1": {
							ID:              "region1",
							Level:           "region",
							AllocatablePods: 9,
						},
					},
				},
			},
			expectedDomains: []*DomainInfo{
				{
					ID:              "zone1.region1",
					Level:           "zone",
					AllocatablePods: 6,
				},
				{
					ID:              "region1",
					Level:           "region",
					AllocatablePods: 9,
				},
			},
			expectedError: "",
		},
		{
			name: "mixed task statuses - some pending, some running",
			job: &jobs_fake.TestJobBasic{
				Name: "test-job",
				RootSubGroupSet: newTestSubGroup(&topology_info.TopologyConstraintInfo{
					RequiredLevel: "zone",
				}, 2),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Running, NodeName: "node1"},
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "zone"},
						},
					},
				},
				DomainsByLevel: map[DomainLevel]LevelDomainInfos{
					"zone": {
						"zone1": {
							ID:    "zone1",
							Level: "zone",
							Nodes: map[string]*node_info.NodeInfo{
								"node1": {
									Node: &v1.Node{
										ObjectMeta: metav1.ObjectMeta{
											Name: "node1",
										},
									},
								},
							},
							AllocatablePods: 2,
						},
					},
				},
			},
			expectedDomains: []*DomainInfo{
				{
					ID:              "zone1",
					Level:           "zone",
					AllocatablePods: 2,
				},
			},
			expectedError: "",
		},
		{
			name: "mixed task statuses with required constraint - choose zone with existing pods",
			job: &jobs_fake.TestJobBasic{
				Name: "test-job",
				RootSubGroupSet: newTestSubGroup(&topology_info.TopologyConstraintInfo{
					RequiredLevel: "zone",
				}, 2),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Running, NodeName: "node2"},
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "zone"},
						},
					},
				},
				DomainsByLevel: map[DomainLevel]LevelDomainInfos{
					"zone": {
						"zone1": {
							ID:    "zone1",
							Level: "zone",
							Nodes: map[string]*node_info.NodeInfo{
								"node1": {
									Node: &v1.Node{
										ObjectMeta: metav1.ObjectMeta{
											Name: "node1",
										},
									},
								},
							},
							AllocatablePods: 2,
						},
						"zone2": {
							ID:    "zone2",
							Level: "zone",
							Nodes: map[string]*node_info.NodeInfo{
								"node2": {
									Node: &v1.Node{
										ObjectMeta: metav1.ObjectMeta{
											Name: "node2",
										},
									},
								},
							},
							AllocatablePods: 2,
						},
					},
				},
			},
			expectedDomains: []*DomainInfo{
				{
					ID:              "zone2",
					Level:           "zone",
					AllocatablePods: 2,
				},
			},
			expectedError: "",
		},
		{
			name: "Return multiple levels of domains",
			job: &jobs_fake.TestJobBasic{
				Name: "test-job",
				RootSubGroupSet: newTestSubGroup(&topology_info.TopologyConstraintInfo{
					RequiredLevel:  "region",
					PreferredLevel: "rack",
				}, 4),
				Tasks: []*tasks_fake.TestTaskBasic{
					{State: pod_status.Pending},
					{State: pod_status.Pending},
					{State: pod_status.Pending},
					{State: pod_status.Pending},
				},
			},
			topologyTree: &Info{
				Name:      "test-topology",
				VectorMap: resource_info.NewResourceVectorMap(),
				TopologyResource: &kaiv1alpha1.Topology{
					Spec: kaiv1alpha1.TopologySpec{
						Levels: []kaiv1alpha1.TopologyLevel{
							{NodeLabel: "datacenter"},
							{NodeLabel: "region"},
							{NodeLabel: "zone"},
							{NodeLabel: "rack"},
						},
					},
				},
				DomainsByLevel: map[DomainLevel]LevelDomainInfos{
					"rack": {
						"rack1.zone1.region1": {
							ID:              "rack1.zone1.region1",
							Level:           "rack",
							AllocatablePods: 3,
						},
						"rack2.zone1.region1": {
							ID:              "rack2.zone1.region1",
							Level:           "rack",
							AllocatablePods: 3,
						},
						"rack1.zone2.region1": {
							ID:              "rack1.zone2.region1",
							Level:           "rack",
							AllocatablePods: 2,
						},
						"rack2.zone2.region1": {
							ID:              "rack2.zone1.region1",
							Level:           "rack",
							AllocatablePods: 1,
						},
						"rack3.zone3.region1": {
							ID:              "rack3.zone2.region1",
							Level:           "rack",
							AllocatablePods: 1,
						},
						"rack4.zone2.region1": {
							ID:              "rack4.zone2.region1",
							Level:           "rack",
							AllocatablePods: 1,
						},
						"rack5.zone2.region1": {
							ID:              "rack5.zone2.region1",
							Level:           "rack",
							AllocatablePods: 1,
						},
					},
					"zone": {
						"zone1.region1": {
							ID:              "zone1.region1",
							Level:           "zone",
							AllocatablePods: 6,
							Children: []*DomainInfo{
								{
									ID:              "rack1.zone1.region1",
									Level:           "rack",
									AllocatablePods: 3,
								},
								{
									ID:              "rack2.zone1.region1",
									Level:           "rack",
									AllocatablePods: 3,
								},
							},
						},
						"zone2.region1": {
							ID:              "zone2.region1",
							Level:           "zone",
							AllocatablePods: 6,
							Children: []*DomainInfo{
								{
									ID:              "rack1.zone2.region1",
									Level:           "rack",
									AllocatablePods: 2,
								},
								{
									ID:              "rack2.zone1.region1",
									Level:           "rack",
									AllocatablePods: 1,
								},
								{
									ID:              "rack3.zone2.region1",
									Level:           "rack",
									AllocatablePods: 1,
								},
								{
									ID:              "rack4.zone2.region1",
									Level:           "rack",
									AllocatablePods: 1,
								},
								{
									ID:              "rack5.zone2.region1",
									Level:           "rack",
									AllocatablePods: 1,
								},
							},
						},
					},
					"region": {
						"region1": {
							ID:              "region1",
							Level:           "region",
							AllocatablePods: 9,
						},
					},
				},
			},
			expectedDomains: []*DomainInfo{
				{
					ID:              "zone1.region1",
					Level:           "zone",
					AllocatablePods: 6,
				},
				{
					ID:              "zone2.region1",
					Level:           "zone",
					AllocatablePods: 6,
				},
				{
					ID:              "region1",
					Level:           "region",
					AllocatablePods: 9,
				},
			},
			expectedError: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plugin := &topologyPlugin{}

			jobsInfoMap, _, _ := jobs_fake.BuildJobsAndTasksMaps(
				[]*jobs_fake.TestJobBasic{tt.job}, testVectorMap)
			job := jobsInfoMap[common_info.NewPodGroupID(tt.job.Namespace, tt.job.Name)]

			tasks := podgroup_info.GetTasksToAllocate(job, nil, nil, podgroup_info.RealTaskAllocation)
			tasksResources := resource_info.NewResource(0, 0, 0)
			for _, task := range tasks {
				tasksResources.AddVectorAndGpuReq(task.ResReqVector, task.VectorMap, &task.GpuRequirement)
			}
			tasksCount := len(tasks)

			relevantLevels, err := plugin.calculateRelevantDomainLevels(&job.RootSubGroupSet.SubGroupInfo, tt.topologyTree, rootLevel)
			var result []*DomainInfo
			if err == nil {
				result, err = plugin.getJobAllocatableDomains(job, &job.RootSubGroupSet.SubGroupInfo,
					tasksResources.ToVector(testVectorMap), tasksCount, tt.topologyTree, relevantLevels, nil)
			}

			// Check error
			if tt.expectedError != "" {
				if err == nil {
					t.Errorf("expected error '%s', but got nil", tt.expectedError)
					return
				}
				if err.Error() != tt.expectedError {
					t.Errorf("expected error '%s', but got '%s'", tt.expectedError, err.Error())
				}
				if len(job.JobFitErrors) != len(tt.expectedFitErrors) {
					t.Errorf("expected %d fit errors, but got %d", len(tt.expectedFitErrors), len(job.JobFitErrors))
				}
				if len(tt.expectedFitErrors) > 0 {
					for i, expectedFitError := range tt.expectedFitErrors {
						actualFitError := job.JobFitErrors[i]
						if !slices.Equal(expectedFitError.Messages(), actualFitError.Messages()) {
							t.Errorf("expected fit error %d: messages %v, but got %v", i, expectedFitError.Messages(), actualFitError.Messages())
						}
						if expectedFitError.DetailedMessage() != actualFitError.DetailedMessage() {
							t.Errorf("expected fit error %d: detailed message %s, but got %s", i, expectedFitError.DetailedMessage(), actualFitError.DetailedMessage())
						}
					}
				}
				return
			}

			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}

			// Check result
			if len(result) != len(tt.expectedDomains) {
				t.Errorf("expected %d domains, but got %d", len(tt.expectedDomains), len(result))
				return
			}

			// Sort both slices by domain ID for consistent comparison
			sortDomains := func(domains []*DomainInfo) {
				sort.Slice(domains, func(i, j int) bool {
					return domains[i].ID < domains[j].ID
				})
			}
			sortDomains(result)
			sortDomains(tt.expectedDomains)

			for i, expectedDomain := range tt.expectedDomains {
				if i >= len(result) {
					t.Errorf("expected domain at index %d not found in result", i)
					continue
				}

				actualDomain := result[i]
				if actualDomain.ID != expectedDomain.ID {
					t.Errorf("domain %d: expected ID %s, got %s", i, expectedDomain.ID, actualDomain.ID)
				}
				if actualDomain.Level != expectedDomain.Level {
					t.Errorf("domain %d: expected Level %s, got %s", i, expectedDomain.Level, actualDomain.Level)
				}
				if actualDomain.AllocatablePods != expectedDomain.AllocatablePods {
					t.Errorf("domain %d: expected AllocatablePods %d, got %d", i, expectedDomain.AllocatablePods, actualDomain.AllocatablePods)
				}
			}
		})
	}
}

func TestTopologyPlugin_subsetNodesFnSearchBoundary(t *testing.T) {
	for _, tc := range []struct {
		name       string
		required   string
		preferred  string
		singleNode bool
		active     bool
		wantFit    bool
	}{
		{name: "root constraints", required: "root", preferred: "root", wantFit: true},
		{name: "required root permits active pod outside effective required zone", required: "root", preferred: "zone", active: true, wantFit: true},
		{name: "root permits active pod outside search subtree", required: "root", preferred: "root", active: true, wantFit: true},
		{name: "zone rejects active pod outside search subtree", required: "zone", preferred: "rack", active: true},
		{name: "required ancestor without preference", required: "root", wantFit: true},
		{name: "preferred ancestor", preferred: "root", wantFit: true},
		{name: "required descendant", required: "rack", preferred: "rack", wantFit: true},
		{name: "preferred descendant with required ancestor", required: "root", preferred: "rack", wantFit: true},
		{name: "empty levels reject conflicting active pod", required: "zone", active: true, singleNode: true},
		{name: "empty levels allow required ancestor", required: "zone", singleNode: true, wantFit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			tasks := []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}}
			if tc.active {
				tasks = append(tasks, &tasks_fake.TestTaskBasic{State: pod_status.Running, NodeName: "node-west"})
			}
			jobSpec := &jobs_fake.TestJobBasic{
				Name: "test-job", RequiredCPUsPerTask: 100, Tasks: tasks,
				RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{Topology: "test-topology", RequiredLevel: tc.required, PreferredLevel: tc.preferred}),
			}
			jobs, tasksToNodes, _ := jobs_fake.BuildJobsAndTasksMaps([]*jobs_fake.TestJobBasic{jobSpec}, vectorMap)
			nodes := nodes_fake.BuildNodesInfoMap(map[string]nodes_fake.TestNodeBasic{
				"node-east-a": {CPUMillis: 1000, MaxTaskNum: ptr.To(100), Labels: map[string]string{"zone": "east", "rack": "a"}},
				"node-east-b": {CPUMillis: 1000, MaxTaskNum: ptr.To(100), Labels: map[string]string{"zone": "east", "rack": "b"}},
				"node-west":   {CPUMillis: 1000, MaxTaskNum: ptr.To(100), Labels: map[string]string{"zone": "west", "rack": "c"}},
			}, tasksToNodes, nil, vectorMap)
			plugin := &topologyPlugin{TopologyTrees: map[string]*Info{}, subGroupNodeScores: map[subgroupName]map[string]float64{}}
			plugin.initializeTopologyTree([]*kaiv1alpha1.Topology{{ObjectMeta: metav1.ObjectMeta{Name: "test-topology"},
				Spec: kaiv1alpha1.TopologySpec{Levels: []kaiv1alpha1.TopologyLevel{{NodeLabel: "zone"}, {NodeLabel: "rack"}}}}}, nodes)
			job := jobs[common_info.NewPodGroupID(jobSpec.Namespace, jobSpec.Name)]
			nodeSet := node_info.NodeSet{nodes["node-east-a"], nodes["node-east-b"]}
			if tc.singleNode {
				nodeSet = nodeSet[:1]
			}
			subsets, err := plugin.subSetNodesFn(job, &job.RootSubGroupSet.SubGroupInfo, nil,
				podgroup_info.GetTasksToAllocate(job, nil, nil, podgroup_info.RealTaskAllocation),
				nodeSet)
			assert.NoError(t, err)
			if !tc.wantFit {
				assert.Empty(t, subsets)
				return
			}
			if !assert.NotEmpty(t, subsets) {
				return
			}
			for _, subset := range subsets {
				assert.NotEmpty(t, subset)
				for _, node := range subset {
					assert.NotEqual(t, "node-west", node.Name)
				}
			}
			if tc.preferred == "root" || (tc.required == "root" && tc.preferred == "") {
				assert.Len(t, subsets, 1)
				assert.Len(t, subsets[0], 2)
			}
			if tc.preferred != "" {
				nodeScores := plugin.subGroupNodeScores[job.RootSubGroupSet.GetName()]
				for _, node := range nodeSet {
					_, exists := nodeScores[node.Name]
					assert.True(t, exists, "missing topology score for %s", node.Name)
				}
				if tc.preferred == "root" {
					assert.Equal(t, nodeScores[nodeSet[0].Name], nodeScores[nodeSet[len(nodeSet)-1].Name])
				}
			}
			root := plugin.TopologyTrees["test-topology"].DomainsByLevel[rootLevel][rootDomainId]
			assert.Zero(t, root.IdleOrReleasingVector.Get(resource_info.CPUIndex))
		})
	}
}

func TestCalculateRelevantDomainLevelsSearchBoundary(t *testing.T) {
	tree := &Info{Name: "test-topology", TopologyResource: &kaiv1alpha1.Topology{
		Spec: kaiv1alpha1.TopologySpec{Levels: []kaiv1alpha1.TopologyLevel{{NodeLabel: "zone"}, {NodeLabel: "rack"}}},
	}}
	for _, tc := range []struct {
		name      string
		required  string
		preferred string
		want      []DomainLevel
		wantError bool
	}{
		{name: "ancestors only", required: "root", preferred: "root", want: []DomainLevel{"zone"}},
		{name: "required ancestor only", required: "root", want: []DomainLevel{"zone"}},
		{name: "preferred ancestor only", preferred: "root", want: []DomainLevel{"zone"}},
		{name: "preferred descendant only", preferred: "rack", want: []DomainLevel{"rack", "zone"}},
		{name: "truncate ancestors", required: "root", preferred: "rack", want: []DomainLevel{"rack", "zone"}},
		{name: "descendants only", required: "rack", preferred: "rack", want: []DomainLevel{"rack"}},
		{name: "include boundary", required: "zone", preferred: "zone", want: []DomainLevel{"zone"}},
		{name: "validate required above boundary", required: "invalid", preferred: "rack", wantError: true},
		{name: "validate preferred above boundary", required: "root", preferred: "invalid", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subgroup := subgroup_info.NewSubGroupSet("test-subgroup", &topology_info.TopologyConstraintInfo{
				Topology: tree.Name, RequiredLevel: tc.required, PreferredLevel: tc.preferred,
			})
			plugin := &topologyPlugin{}
			levels, err := plugin.calculateRelevantDomainLevels(&subgroup.SubGroupInfo, tree, "zone")
			if tc.wantError {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.want, levels)
		})
	}
}

func TestJobFitsDomain(t *testing.T) {
	tests := []struct {
		name            string
		allocatablePods int
		idleMilliCPU    float64
		tasksMilliCPU   float64
		tasksCount      int
		want            bool
	}{
		{name: "pod count fits", allocatablePods: 2, tasksCount: 2, want: true},
		{name: "pod count too small", allocatablePods: 1, tasksCount: 2, want: false},
		{name: "pod count ignores resources", allocatablePods: 2, idleMilliCPU: 0, tasksMilliCPU: 4000, tasksCount: 2, want: true},
		{name: "resources fit", allocatablePods: allocatablePodsNotSet, idleMilliCPU: 2000, tasksMilliCPU: 1500, tasksCount: 2, want: true},
		{name: "resources fit exactly", allocatablePods: allocatablePodsNotSet, idleMilliCPU: 2000, tasksMilliCPU: 2000, tasksCount: 2, want: true},
		{name: "resources too small", allocatablePods: allocatablePodsNotSet, idleMilliCPU: 2000, tasksMilliCPU: 2500, tasksCount: 2, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			domain := &DomainInfo{
				ID:                    "zone1",
				AllocatablePods:       tt.allocatablePods,
				IdleOrReleasingVector: resource_info.NewResource(tt.idleMilliCPU, 0, 0).ToVector(testVectorMap),
			}
			tasksResources := resource_info.NewResource(tt.tasksMilliCPU, 0, 0).ToVector(testVectorMap)
			assert.Equal(t, tt.want, jobFitsDomain(tasksResources, tt.tasksCount, domain, testVectorMap, nil))
		})
	}
}

func TestTopologyPlugin_subsetNodesFnMissingLabels(t *testing.T) {
	allLabels := func(rack string) map[string]string { return map[string]string{"zone": "z1", "rack": rack} }
	onlyRack := map[string]string{"rack": "r1"}

	for _, tc := range []struct {
		name         string
		nodeLabels   []map[string]string
		cpuPerTask   float64
		wantMessages []string
	}{
		{
			name:       "label missing on every node",
			nodeLabels: []map[string]string{onlyRack, onlyRack},
			cpuPerTask: 100,
			wantMessages: []string{
				"topology test-topology, requirement rack couldn't be satisfied for job </test-job>: not enough resources in the cluster to allocate the job",
				"topology test-topology skipped 2 node(s) that have the label rack but are missing: zone",
			},
		},
		{
			name:       "nodes without the required label are not reported",
			nodeLabels: []map[string]string{{"zone": "z1"}, {}},
			cpuPerTask: 100,
			wantMessages: []string{
				"topology test-topology, requirement rack couldn't be satisfied for job </test-job>: not enough resources in the cluster to allocate the job",
			},
		},
		{
			name:       "label missing on a node the job needs",
			nodeLabels: []map[string]string{allLabels("r1"), onlyRack},
			cpuPerTask: 600,
			wantMessages: []string{
				"topology test-topology, requirement rack couldn't be satisfied for job </test-job>: not enough resources in z1.r1 to allocate the job",
				"topology test-topology skipped 1 node(s) that have the label rack but are missing: zone",
			},
		},
		{
			name:       "no rack fits and a node is skipped",
			nodeLabels: []map[string]string{allLabels("r1"), allLabels("r2"), onlyRack},
			cpuPerTask: 600,
			wantMessages: []string{
				"node-group z1.r1 can allocate only 1 of 2 required pods",
				"node-group z1.r2 can allocate only 1 of 2 required pods",
				"topology test-topology, requirement rack couldn't be satisfied for job </test-job>",
				"topology test-topology skipped 1 node(s) that have the label rack but are missing: zone",
			},
		},
		{
			name:       "no rack fits and an unlabeled node is ignored",
			nodeLabels: []map[string]string{allLabels("r1"), allLabels("r2"), {}},
			cpuPerTask: 600,
			wantMessages: []string{
				"node-group z1.r1 can allocate only 1 of 2 required pods",
				"node-group z1.r2 can allocate only 1 of 2 required pods",
				"topology test-topology, requirement rack couldn't be satisfied for job </test-job>",
			},
		},
		{
			name:       "job fits without the skipped node",
			nodeLabels: []map[string]string{allLabels("r1"), onlyRack},
			cpuPerTask: 100,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vectorMap := resource_info.NewResourceVectorMap()
			jobSpec := &jobs_fake.TestJobBasic{
				Name: "test-job", RequiredCPUsPerTask: tc.cpuPerTask,
				Tasks: []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}, {State: pod_status.Pending}},
				RootSubGroupSet: subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName,
					&topology_info.TopologyConstraintInfo{Topology: "test-topology", RequiredLevel: "rack"}),
			}
			jobs, tasksToNodes, _ := jobs_fake.BuildJobsAndTasksMaps([]*jobs_fake.TestJobBasic{jobSpec}, vectorMap)
			testNodes := map[string]nodes_fake.TestNodeBasic{}
			for i, labels := range tc.nodeLabels {
				testNodes[fmt.Sprintf("node-%d", i)] = nodes_fake.TestNodeBasic{
					CPUMillis: 1000, MaxTaskNum: ptr.To(100), Labels: labels,
				}
			}
			nodes := nodes_fake.BuildNodesInfoMap(testNodes, tasksToNodes, nil, vectorMap)
			plugin := &topologyPlugin{TopologyTrees: map[string]*Info{}, subGroupNodeScores: map[subgroupName]map[string]float64{}}
			plugin.initializeTopologyTree([]*kaiv1alpha1.Topology{{ObjectMeta: metav1.ObjectMeta{Name: "test-topology"},
				Spec: kaiv1alpha1.TopologySpec{Levels: []kaiv1alpha1.TopologyLevel{{NodeLabel: "zone"}, {NodeLabel: "rack"}}}}}, nodes)
			job := jobs[common_info.NewPodGroupID(jobSpec.Namespace, jobSpec.Name)]

			subsets, err := plugin.subSetNodesFn(job, &job.RootSubGroupSet.SubGroupInfo, nil,
				podgroup_info.GetTasksToAllocate(job, nil, nil, podgroup_info.RealTaskAllocation),
				maps.Values(nodes))
			assert.NoError(t, err)

			var messages []string
			for _, fitError := range job.JobFitErrors {
				messages = append(messages, fitError.Messages()...)
			}
			assert.ElementsMatch(t, tc.wantMessages, messages)
			if len(tc.wantMessages) > 0 {
				assert.Empty(t, subsets)
			} else {
				assert.NotEmpty(t, subsets)
			}
		})
	}
}
