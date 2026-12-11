// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaimable

import (
	"testing"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	rs "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/resource_share"
	commonconstants "github.com/kai-scheduler/api/constants"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var testVectorMap = resource_info.NewResourceVectorMap()

func testPodInfo(uid common_info.PodID, gpus float64, status pod_status.PodStatus) *pod_info.PodInfo {
	return &pod_info.PodInfo{
		UID:            uid,
		GpuRequirement: *resource_info.NewGpuResourceRequirementWithGpus(gpus, 0),
		ResReqVector:   resource_info.NewResourceVectorWithValues(0, 0, gpus, testVectorMap),
		VectorMap:      testVectorMap,
		Status:         status,
	}
}

func testReclaimee(name string, queue common_info.QueueID, pods pod_info.PodsMap) *podgroup_info.PodGroupInfo {
	return &podgroup_info.PodGroupInfo{
		Name:      name,
		Queue:     queue,
		VectorMap: testVectorMap,
		PodSets: map[string]*subgroup_info.PodSet{
			podgroup_info.DefaultSubGroup: subgroup_info.NewPodSet(podgroup_info.DefaultSubGroup, 1, nil).WithPodInfos(pods),
		},
	}
}

type queuesTestData struct {
	parentQueue common_info.QueueID
	deserved    float64
	fairShare   float64
	allocated   float64
}

func TestReclaimable(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Test reclaimable")
}

var _ = Describe("Can Reclaim Resources", func() {
	Context("Preemptible job", func() {
		tests := []struct {
			name          string
			reclaimerInfo *ReclaimerInfo
			queue         *rs.QueueAttributes
			canReclaim    bool
		}{
			{
				name: "No allocated resources, below fair share",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1000, 1000, 1).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     true,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							FairShare: 2,
							Allocated: 0,
						},
						CPU: rs.ResourceShare{
							FairShare: 2000,
							Allocated: 0,
						},
						Memory: rs.ResourceShare{
							FairShare: 2000,
							Allocated: 0,
						},
					},
				},
				canReclaim: true,
			},
			{
				name: "Some resources allocated, below fair share",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1000, 1000, 1).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     true,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							FairShare: 3,
							Allocated: 1,
						},
						CPU: rs.ResourceShare{
							FairShare: 3000,
							Allocated: 1000,
						},
						Memory: rs.ResourceShare{
							FairShare: 3000,
							Allocated: 1000,
						},
					},
				},
				canReclaim: true,
			},
			{
				name: "Some resources at fair share with job, other stay below",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(500, 1000, 0).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     true,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							FairShare: 2,
							Allocated: 1,
						},
						CPU: rs.ResourceShare{
							FairShare: 2000,
							Allocated: 1000,
						},
						Memory: rs.ResourceShare{
							FairShare: 2000,
							Allocated: 1000,
						},
					},
				},
				canReclaim: true,
			},
			{
				name: "Exactly at fair share with job",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1000, 1000, 1).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     true,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							FairShare: 2,
							Allocated: 1,
						},
						CPU: rs.ResourceShare{
							FairShare: 2000,
							Allocated: 1000,
						},
						Memory: rs.ResourceShare{
							FairShare: 2000,
							Allocated: 1000,
						},
					},
				},
				canReclaim: true,
			},
			{
				name: "Partially above fair share",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1, 1000, 1000).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     true,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							FairShare: 1,
							Allocated: 1,
						},
						CPU: rs.ResourceShare{
							FairShare: 1500,
							Allocated: 1000,
						},
						Memory: rs.ResourceShare{
							FairShare: 3000,
							Allocated: 1000,
						},
					},
				},
				canReclaim: false,
			},
			{
				name: "Fully above fair share",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1, 1000, 1000).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     true,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							FairShare: 1,
							Allocated: 1,
						},
						CPU: rs.ResourceShare{
							FairShare: 1500,
							Allocated: 1000,
						},
						Memory: rs.ResourceShare{
							FairShare: 1500,
							Allocated: 1000,
						},
					},
				},
				canReclaim: false,
			},
			{
				name: "Queue partially above fair share without job resources",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1, 1000, 1000).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     true,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							FairShare: 0,
							Allocated: 1,
						},
						CPU: rs.ResourceShare{
							FairShare: 3000,
							Allocated: 2000,
						},
						Memory: rs.ResourceShare{
							FairShare: 3000,
							Allocated: 1000,
						},
					},
				},
				canReclaim: false,
			},
		}

		for _, data := range tests {
			testData := data
			It(testData.name, func() {
				reclaimable := New(1.0, false)
				queues := map[common_info.QueueID]*rs.QueueAttributes{
					testData.queue.UID: testData.queue,
				}
				result := reclaimable.CanReclaimResources(queues, testData.reclaimerInfo)
				Expect(result).To(Equal(testData.canReclaim))
			})
		}
	})

	Context("Non-Preemptible job", func() {
		tests := []struct {
			name          string
			reclaimerInfo *ReclaimerInfo
			queue         *rs.QueueAttributes
			canReclaim    bool
		}{
			{
				name: "No allocated resources, below quota",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1000, 1000, 1).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     false,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							Deserved:                2,
							FairShare:               2,
							Allocated:               0,
							AllocatedNotPreemptible: 0,
						},
						CPU: rs.ResourceShare{
							Deserved:                2000,
							FairShare:               2000,
							Allocated:               0,
							AllocatedNotPreemptible: 0,
						},
						Memory: rs.ResourceShare{
							Deserved:                2000,
							FairShare:               2000,
							Allocated:               0,
							AllocatedNotPreemptible: 0,
						},
					},
				},
				canReclaim: true,
			},
			{
				name: "No allocated resources, exactly at quota",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1000, 1000, 1).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     false,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							Deserved:                1,
							FairShare:               2,
							Allocated:               0,
							AllocatedNotPreemptible: 0,
						},
						CPU: rs.ResourceShare{
							Deserved:                1000,
							FairShare:               2000,
							Allocated:               0,
							AllocatedNotPreemptible: 0,
						},
						Memory: rs.ResourceShare{
							Deserved:                1000,
							FairShare:               2000,
							Allocated:               0,
							AllocatedNotPreemptible: 0,
						},
					},
				},
				canReclaim: true,
			},
			{
				name: "Fractional GPU allocation exactly matches quota",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1, 1, 0.2).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     false,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							Deserved:                0.3,
							FairShare:               0.3,
							Allocated:               0.1,
							AllocatedNotPreemptible: 0.1,
						},
						CPU: rs.ResourceShare{
							Deserved:                2,
							FairShare:               2,
							Allocated:               1,
							AllocatedNotPreemptible: 1,
						},
						Memory: rs.ResourceShare{
							Deserved:                2,
							FairShare:               2,
							Allocated:               1,
							AllocatedNotPreemptible: 1,
						},
					},
				},
				canReclaim: true,
			},
			{
				name: "No allocated resources, partially above quota",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1, 1000, 1000).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     false,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							Deserved:                0,
							FairShare:               2,
							Allocated:               0,
							AllocatedNotPreemptible: 0,
						},
						CPU: rs.ResourceShare{
							Deserved:                1000,
							FairShare:               2000,
							Allocated:               0,
							AllocatedNotPreemptible: 0,
						},
						Memory: rs.ResourceShare{
							Deserved:                500,
							FairShare:               2000,
							Allocated:               0,
							AllocatedNotPreemptible: 0,
						},
					},
				},
				canReclaim: false,
			},
			{
				name: "Some resources allocated, below quota",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1000, 1000, 1).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     false,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							Deserved:                3,
							FairShare:               3,
							Allocated:               1,
							AllocatedNotPreemptible: 1,
						},
						CPU: rs.ResourceShare{
							Deserved:                3000,
							FairShare:               3000,
							Allocated:               1000,
							AllocatedNotPreemptible: 1000,
						},
						Memory: rs.ResourceShare{
							Deserved:                3000,
							FairShare:               3000,
							Allocated:               1000,
							AllocatedNotPreemptible: 1000,
						},
					},
				},
				canReclaim: true,
			},
			{
				name: "Some preemptible resources allocated, zero quota",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1, 1000, 1000).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     false,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							Deserved:                0,
							FairShare:               3,
							Allocated:               1,
							AllocatedNotPreemptible: 0,
						},
						CPU: rs.ResourceShare{
							Deserved:                0,
							FairShare:               3000,
							Allocated:               1000,
							AllocatedNotPreemptible: 0,
						},
						Memory: rs.ResourceShare{
							Deserved:                0,
							FairShare:               3000,
							Allocated:               1000,
							AllocatedNotPreemptible: 0,
						},
					},
				},
				canReclaim: false,
			},
			{
				name: "Partially above quota",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1, 1000, 1000).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     false,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							Deserved:                0,
							FairShare:               3,
							Allocated:               1,
							AllocatedNotPreemptible: 1,
						},
						CPU: rs.ResourceShare{
							Deserved:                1500,
							FairShare:               3000,
							Allocated:               1000,
							AllocatedNotPreemptible: 1000,
						},
						Memory: rs.ResourceShare{
							Deserved:                3000,
							FairShare:               3000,
							Allocated:               1000,
							AllocatedNotPreemptible: 1000,
						},
					},
				},
				canReclaim: false,
			},
			{
				name: "Fully above quota",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1, 1000, 1000).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     false,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							Deserved:                1,
							FairShare:               3,
							Allocated:               1,
							AllocatedNotPreemptible: 1,
						},
						CPU: rs.ResourceShare{
							Deserved:                1500,
							FairShare:               3000,
							Allocated:               1000,
							AllocatedNotPreemptible: 1000,
						},
						Memory: rs.ResourceShare{
							Deserved:                1500,
							FairShare:               3000,
							Allocated:               1000,
							AllocatedNotPreemptible: 1000,
						},
					},
				},
				canReclaim: false,
			},
			{
				name: "Queue partially over quota without job resources",
				reclaimerInfo: &ReclaimerInfo{
					Queue:             "queue1",
					RequiredResources: resource_info.NewResource(1, 1000, 1000).ToVector(testVectorMap),
					VectorMap:         testVectorMap,
					IsPreemptable:     false,
				},
				queue: &rs.QueueAttributes{
					UID:         "queue1",
					ParentQueue: "",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							Deserved:                0,
							FairShare:               3,
							Allocated:               1,
							AllocatedNotPreemptible: 1,
						},
						CPU: rs.ResourceShare{
							Deserved:                1500,
							FairShare:               3000,
							Allocated:               1000,
							AllocatedNotPreemptible: 1000,
						},
						Memory: rs.ResourceShare{
							Deserved:                3000,
							FairShare:               3000,
							Allocated:               1000,
							AllocatedNotPreemptible: 1000,
						},
					},
				},
				canReclaim: false,
			},
		}

		for _, data := range tests {
			testData := data
			It(testData.name, func() {
				reclaimable := New(1.0, false)
				queues := map[common_info.QueueID]*rs.QueueAttributes{
					testData.queue.UID: testData.queue,
				}
				result := reclaimable.CanReclaimResources(queues, testData.reclaimerInfo)
				Expect(result).To(Equal(testData.canReclaim))
			})
		}
	})
})

var _ = Describe("Reclaimable - Single department", func() {
	var (
		reclaimerInfo *ReclaimerInfo
		reclaimees    []*podgroup_info.PodGroupInfo
		queues        map[common_info.QueueID]*rs.QueueAttributes
		reclaimable   *Reclaimable
	)
	BeforeEach(func() {
		reclaimerInfo = &ReclaimerInfo{
			Name:              "reclaimer",
			Namespace:         "n1",
			Queue:             "p1",
			IsPreemptable:     true,
			RequiredResources: resource_info.NewResource(0, 0, 1).ToVector(testVectorMap),
			VectorMap:         testVectorMap,
		}

		reclaimee := testReclaimee("reclaimee", "p2", pod_info.PodsMap{
			"1": testPodInfo("1", 1, pod_status.Running),
		})
		reclaimees = []*podgroup_info.PodGroupInfo{reclaimee}

		queues = map[common_info.QueueID]*rs.QueueAttributes{
			"p1": {
				UID:         "p1",
				Name:        "p1",
				ParentQueue: "default",
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{
						Deserved:                3,
						FairShare:               3,
						Allocated:               2,
						AllocatedNotPreemptible: 0,
						MaxAllowed:              commonconstants.UnlimitedResourceQuantity,
					},
					CPU:    rs.ResourceShare{},
					Memory: rs.ResourceShare{},
				},
			},
			"p2": {
				UID:         "p2",
				Name:        "p2",
				ParentQueue: "default",
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{
						Deserved:                2,
						FairShare:               2,
						Allocated:               3,
						AllocatedNotPreemptible: 0,
						MaxAllowed:              commonconstants.UnlimitedResourceQuantity,
					},
					CPU:    rs.ResourceShare{},
					Memory: rs.ResourceShare{},
				},
			},
			"default": {
				UID:  "default",
				Name: "default",
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{
						Deserved:                5,
						FairShare:               5,
						Allocated:               5,
						AllocatedNotPreemptible: 0,
						MaxAllowed:              commonconstants.UnlimitedResourceQuantity,
					},
					CPU:    rs.ResourceShare{},
					Memory: rs.ResourceShare{},
				},
			},
		}
		reclaimable = New(1.0, false)
	})
	It("Reclaimer is below fair share, reclaimee above fair share", func() {
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(true))
	})
	It("Reclaimer is below fair share, reclaimer exactly at fair share", func() {
		queues["p2"].GPU.Allocated = 2
		queues["default"].GPU.Allocated = 4
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(false))
	})
	It("Reclaimer and reclaimee are below fair share", func() {
		queues["p2"].GPU.Allocated = 1
		queues["default"].GPU.Allocated = 3
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(false))
	})
	It("Reclaimer below deserved and reclaimee above deserved (within fair share)", func() {
		//Set fair share to 3
		queues["p2"].QueueResourceShare.AddResourceShare(rs.GpuResource, 3-queues["p2"].GPU.FairShare)
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(true))
	})
	It("Reclaimer at fair share, reclaimee above fair share, department below fair share", func() {
		queues["p1"].GPU.Allocated = 3
		queues["default"].GPU.Allocated = 6
		queues["default"].GPU.Deserved = 7
		queues["default"].QueueResourceShare.AddResourceShare(rs.GpuResource, 7-queues["p2"].GPU.FairShare)
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(false))
	})
	It("Reclaimer at fair share, reclaimee above fair share, department above fair share", func() {
		queues["p1"].GPU.Allocated = 3
		queues["default"].GPU.Allocated = 6
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(false))
	})
	It("Reclaimer above deserved, attempting to reclaim for non preemptible job", func() {
		queues["p1"].GPU.Deserved = 2
		reclaimerInfo.IsPreemptable = false
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(true))
	})
	It("Reclaimer department only preemptible above deserved, attempting to reclaim for non preemptible job", func() {
		queues["p1"].GPU.Deserved = 2
		reclaimerInfo.IsPreemptable = false
		queues["default"].GPU.Deserved = 3
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(true))
	})
	It("Reclaimer department nonpreemtible equal to deserved, attempting to reclaim for non preemptible job", func() {
		queues["p1"].GPU.Deserved = 2
		reclaimerInfo.IsPreemptable = false
		queues["default"].GPU.Deserved = 3
		queues["default"].GPU.AllocatedNotPreemptible = 3
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(false))
	})
	It("Reclaimer department allocated above fair share, attempting to reclaim for job", func() {
		queues["p1"].GPU.Deserved = 2
		queues["p1"].GPU.Deserved = 2
		reclaimerInfo.IsPreemptable = true
		queues["default"].GPU.Deserved = 1
		queues["default"].GPU.FairShare = 1
		queues["default"].GPU.Allocated = 3
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(true))
	})
})

var _ = Describe("Reclaimable - Multiple departments", func() {
	var (
		reclaimerInfo *ReclaimerInfo
		reclaimees    []*podgroup_info.PodGroupInfo
		queues        map[common_info.QueueID]*rs.QueueAttributes
		reclaimable   *Reclaimable
	)
	BeforeEach(func() {
		reclaimerInfo = &ReclaimerInfo{
			Name:              "reclaimer",
			Namespace:         "n1",
			Queue:             "p1",
			IsPreemptable:     true,
			RequiredResources: resource_info.NewResource(0, 0, 1).ToVector(testVectorMap),
			VectorMap:         testVectorMap,
		}

		reclaimee := testReclaimee("reclaimee", "p2", pod_info.PodsMap{
			"1": testPodInfo("1", 1, pod_status.Running),
		})
		reclaimees = []*podgroup_info.PodGroupInfo{reclaimee}

		queues = map[common_info.QueueID]*rs.QueueAttributes{
			"p1": {
				UID:         "p1",
				Name:        "p1",
				ParentQueue: "d1",
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{
						Deserved:   3,
						FairShare:  3,
						Allocated:  2,
						MaxAllowed: commonconstants.UnlimitedResourceQuantity,
					},
					CPU:    rs.ResourceShare{},
					Memory: rs.ResourceShare{},
				},
			},
			"p2": {
				UID:         "p2",
				Name:        "p2",
				ParentQueue: "d2",
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{
						Deserved:   2,
						FairShare:  2,
						Allocated:  3,
						MaxAllowed: commonconstants.UnlimitedResourceQuantity,
					},
					CPU:    rs.ResourceShare{},
					Memory: rs.ResourceShare{},
				},
			},
			"d1": {
				UID:  "d1",
				Name: "d1",
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{
						Deserved:   3,
						FairShare:  3,
						Allocated:  2,
						MaxAllowed: commonconstants.UnlimitedResourceQuantity,
					},
					CPU:    rs.ResourceShare{},
					Memory: rs.ResourceShare{},
				},
			},
			"d2": {
				UID:  "d2",
				Name: "d2",
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{
						Deserved:   2,
						FairShare:  2,
						Allocated:  3,
						MaxAllowed: commonconstants.UnlimitedResourceQuantity,
					},
					CPU:    rs.ResourceShare{},
					Memory: rs.ResourceShare{},
				},
			},
		}
		reclaimable = New(1.0, false)
	})
	It("Reclaimer is below fair share, reclaimee above fair share - sanity", func() {
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(true))
	})
	It("Reclaimee department goes below fair share", func() {
		queues["p2"].GPU.Allocated = 2
		queues["d2"].GPU.Allocated = 2
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(false))
	})
	It("Reclaimer department is below deserved and reclaimee department is above deserved but within fair share", func() {
		queues["p1"].GPU.Allocated = 1
		queues["d1"].GPU.Allocated = 1
		queues["p2"].GPU.FairShare = 4
		queues["d2"].GPU.FairShare = 4
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(true))
	})
})

var _ = Describe("Reclaimable - Multiple hierarchy levels", func() {
	var (
		reclaimerInfo *ReclaimerInfo
		reclaimee     *podgroup_info.PodGroupInfo
		queuesData    map[common_info.QueueID]queuesTestData
		reclaimable   *Reclaimable
	)
	BeforeEach(func() {
		reclaimerInfo = &ReclaimerInfo{
			Name:              "reclaimer",
			Namespace:         "n1",
			Queue:             "left-leaf",
			IsPreemptable:     true,
			RequiredResources: resource_info.NewResource(0, 0, 1).ToVector(testVectorMap),
			VectorMap:         testVectorMap,
		}

		reclaimee = testReclaimee("reclaimee", "right-leaf", pod_info.PodsMap{
			"1": testPodInfo("1", 2, pod_status.Running),
		})
	})
	It("Reclaimer is below fair share, reclaimee above fair share - sanity", func() {
		queuesData = map[common_info.QueueID]queuesTestData{
			"left-top": {
				"",
				1,
				1,
				0,
			},
			"left-mid": {
				"left-top",
				1,
				1,
				0,
			},
			"left-leaf": {
				"left-mid",
				1,
				1,
				0,
			},

			"right-top": {
				"",
				1,
				1,
				2,
			},
			"right-mid": {
				"right-top",
				1,
				1,
				2,
			},
			"right-leaf": {
				"right-mid",
				1,
				1,
				2,
			},
		}
		queues := buildQueues(queuesData)
		reclaimable = New(1.0, false)
		reclaimees := []*podgroup_info.PodGroupInfo{reclaimee}
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(true))
	})
	It("Reclaimer top queue will go over quota - don't reclaim", func() {
		queuesData = map[common_info.QueueID]queuesTestData{
			"left-top": {
				"",
				1,
				1,
				1,
			},
			"left-top-oq-leaf": {
				"left-top",
				0,
				0,
				1,
			},
			"left-mid": {
				"left-top",
				1,
				1,
				0,
			},
			"left-leaf": {
				"left-mid",
				1,
				1,
				0,
			},

			"right-top": {
				"",
				1,
				1,
				2,
			},
			"right-mid": {
				"right-top",
				1,
				1,
				2,
			},
			"right-leaf": {
				"right-mid",
				1,
				1,
				2,
			},
		}
		queues := buildQueues(queuesData)
		reclaimable = New(1.0, false)
		reclaimees := []*podgroup_info.PodGroupInfo{reclaimee}
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(false))
	})
	It("Reclaimer in the same tree branch and will go over fair share - don't reclaim", func() {
		queuesData = map[common_info.QueueID]queuesTestData{
			"top": {
				"",
				2,
				2,
				2,
			},
			"mid1": {
				"top",
				1,
				1,
				0.5,
			},
			"mid2": {
				"top",
				1,
				1,
				1.5,
			},
			"left-leaf1": {
				"mid1",
				1,
				1,
				0,
			},
			"left-leaf2": {
				"mid1",
				0,
				0,
				0.5,
			},
			"right-leaf": {
				"mid2",
				1,
				1,
				1.5,
			},
		}
		queues := buildQueues(queuesData)
		reclaimable = New(1.0, false)

		pod := reclaimee.GetAllPodsMap()["1"]
		pod.GpuRequirement = *resource_info.NewGpuResourceRequirementWithGpus(1.5, 0)
		pod.ResReqVector = resource_info.NewResourceVectorWithValues(0, 0, 1.5, testVectorMap)
		reclaimerInfo.RequiredResources = resource_info.NewResource(0, 0, 1).ToVector(testVectorMap)
		reclaimerInfo.Queue = "left-leaf1"

		reclaimees := []*podgroup_info.PodGroupInfo{reclaimee}
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(false))
	})
	It("Reclaimer in the same tree branch - reclaim", func() {
		queuesData = map[common_info.QueueID]queuesTestData{
			"top": {
				"",
				2,
				2,
				2,
			},
			"mid1": {
				"top",
				1,
				1,
				0.5,
			},
			"mid2": {
				"top",
				1,
				1,
				1.5,
			},
			"left-leaf1": {
				"mid1",
				1,
				1,
				0,
			},
			"left-leaf2": {
				"mid1",
				0,
				0,
				0.5,
			},
			"right-leaf": {
				"mid2",
				1,
				1,
				1.5,
			},
		}
		queues := buildQueues(queuesData)
		reclaimable = New(1.0, false)

		reclaimerInfo.RequiredResources = resource_info.NewResource(0, 0, 1).ToVector(testVectorMap)
		reclaimerInfo.Queue = "left-leaf1"
		pod := reclaimee.GetAllPodsMap()["1"]
		pod.GpuRequirement = *resource_info.NewGpuResourceRequirementWithGpus(1.5, 0)
		pod.ResReqVector = resource_info.NewResourceVectorWithValues(0, 0, 1.5, testVectorMap)
		reclaimee2 := testReclaimee("reclaimee", "left-leaf2", pod_info.PodsMap{
			"1": testPodInfo("1", 0.5, pod_status.Running),
		})

		reclaimees := []*podgroup_info.PodGroupInfo{reclaimee, reclaimee2}
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(true))
	})
	It("Reclaimer has lower utilization ratio than reclaimee but over 1", func() {
		queuesData = map[common_info.QueueID]queuesTestData{
			"d1": {
				"",
				4,
				4,
				4,
			},
			"d1-project-1": {
				"d1",
				3,
				1,
				0,
			},
			"d1-project-2": {
				"d1",
				1,
				3,
				4,
			},
			"d2": {
				"",
				3,
				3,
				7,
			},
			"d2-project-1": {
				"d2",
				3,
				3,
				7,
			},
		}
		queues := buildQueues(queuesData)
		reclaimable = New(1.0, false)

		reclaimerInfo.RequiredResources = resource_info.NewResource(0, 0, 1).ToVector(testVectorMap)
		reclaimerInfo.Queue = "d1-project-1"
		reclaimee2 := testReclaimee("reclaimee2", "d2-project-1", pod_info.PodsMap{
			"1": testPodInfo("1", 1, pod_status.Running),
		})

		reclaimees := []*podgroup_info.PodGroupInfo{reclaimee2}
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(true))
	})
	It("Reclamation with uninvolved resources", func() {
		queuesData = map[common_info.QueueID]queuesTestData{
			"d1": {
				"",
				4,
				4,
				4,
			},
			"d1-project-1": {
				"d1",
				1,
				1,
				1,
			},
			"d2": {
				"",
				3,
				3,
				7,
			},
			"d2-project-1": {
				"d2",
				3,
				3,
				7,
			},
		}
		queues := buildQueues(queuesData)
		// Set high CPU allocation for d1 to create a high utilization ratio
		queues["d1"].CPU.Allocated = 3000
		queues["d1"].CPU.FairShare = 1000 // This creates a 3.0 utilization ratio
		queues["d2"].CPU.Allocated = 1000
		queues["d2"].CPU.FairShare = 1000 // This creates a 1.0 utilization ratio

		reclaimable = New(1.0, false)

		reclaimerInfo.RequiredResources = resource_info.NewResource(0, 0, 1).ToVector(testVectorMap) // Only requests GPU
		reclaimerInfo.Queue = "d1-project-1"
		reclaimee2 := testReclaimee("reclaimee2", "d2-project-1", pod_info.PodsMap{
			"1": testPodInfo("1", 1, pod_status.Running),
		})

		reclaimees := []*podgroup_info.PodGroupInfo{reclaimee2}
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(true))
	})
})

var _ = Describe("Reclaimable - In-quota queue priority strategy", func() {
	var (
		reclaimerInfo *ReclaimerInfo
		reclaimees    []*podgroup_info.PodGroupInfo
		queues        map[common_info.QueueID]*rs.QueueAttributes
	)
	BeforeEach(func() {
		reclaimerInfo = &ReclaimerInfo{
			Name:              "reclaimer",
			Namespace:         "n1",
			Queue:             "high-priority",
			IsPreemptable:     true,
			RequiredResources: resource_info.NewResource(0, 0, 1).ToVector(testVectorMap),
			VectorMap:         testVectorMap,
		}

		reclaimee := testReclaimee("reclaimee", "low-priority", pod_info.PodsMap{
			"1": testPodInfo("1", 3, pod_status.Running),
		})
		reclaimees = []*podgroup_info.PodGroupInfo{reclaimee}

		// Both queues are within their deserved quota, so neither MaintainFairShareStrategy nor
		// GuaranteeDeservedQuotaStrategy would allow this reclaim.
		queues = map[common_info.QueueID]*rs.QueueAttributes{
			"high-priority": {
				UID:      "high-priority",
				Name:     "high-priority",
				Priority: 1,
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{
						Deserved:   5,
						FairShare:  5,
						Allocated:  0,
						MaxAllowed: commonconstants.UnlimitedResourceQuantity,
					},
					CPU:    rs.ResourceShare{},
					Memory: rs.ResourceShare{},
				},
			},
			"low-priority": {
				UID:      "low-priority",
				Name:     "low-priority",
				Priority: 0,
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{
						Deserved:   5,
						FairShare:  5,
						Allocated:  3,
						MaxAllowed: commonconstants.UnlimitedResourceQuantity,
					},
					CPU:    rs.ResourceShare{},
					Memory: rs.ResourceShare{},
				},
			},
		}
	})

	It("does not reclaim an in-quota victim when the flag is disabled", func() {
		reclaimable := New(1.0, false)
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(false))
	})

	It("reclaims an in-quota victim from a strictly lower priority queue when the flag is enabled", func() {
		reclaimable := New(1.0, true)
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(true))
	})

	It("does not reclaim when queues have equal priority even if the flag is enabled", func() {
		queues["low-priority"].Priority = 1
		reclaimable := New(1.0, true)
		result := reclaimable.Reclaimable(queues, reclaimerInfo, reclaimeeResourcesByQueue(reclaimees))
		Expect(result).To(Equal(false))
	})
})

var _ = Describe("FilterVictim", func() {
	reclaimerInfo := &ReclaimerInfo{
		Queue:             "reclaimer",
		RequiredResources: resource_info.NewResource(0, 0, 2).ToVector(testVectorMap),
		VectorMap:         testVectorMap,
		IsPreemptable:     true,
	}

	It("filters victims whose leveled queue is strictly under deserved quota", func() {
		reclaimable := New(1, false)
		queues := buildQueues(map[common_info.QueueID]queuesTestData{
			"reclaimer": {deserved: 4, fairShare: 4, allocated: 0},
			"victim":    {deserved: 4, fairShare: 4, allocated: 2},
		})

		Expect(reclaimable.FilterVictim(queues, reclaimerInfo, "victim")).To(BeFalse())
	})

	It("keeps victims whose leveled queue is over deserved quota", func() {
		reclaimable := New(1, false)
		queues := buildQueues(map[common_info.QueueID]queuesTestData{
			"reclaimer": {deserved: 4, fairShare: 4, allocated: 0},
			"victim":    {deserved: 0, fairShare: 4, allocated: 4},
		})

		Expect(reclaimable.FilterVictim(queues, reclaimerInfo, "victim")).To(BeTrue())
	})

	It("keeps victims exactly at deserved quota for consolidation", func() {
		reclaimable := New(1, false)
		queues := buildQueues(map[common_info.QueueID]queuesTestData{
			"reclaimer": {deserved: 4, fairShare: 4, allocated: 0},
			"victim":    {deserved: 2, fairShare: 4, allocated: 2},
		})

		Expect(reclaimable.FilterVictim(queues, reclaimerInfo, "victim")).To(BeTrue())
	})

	It("filters victims under allocatable share when the reclaimer cannot use deserved quota", func() {
		reclaimable := New(1, false)
		queues := buildQueues(map[common_info.QueueID]queuesTestData{
			"reclaimer": {deserved: 1, fairShare: 4, allocated: 0},
			"victim":    {deserved: 2, fairShare: 4, allocated: 3},
		})

		Expect(reclaimable.FilterVictim(queues, reclaimerInfo, "victim")).To(BeFalse())
	})

	It("keeps victims over allocatable share when the reclaimer cannot use deserved quota", func() {
		reclaimable := New(1, false)
		queues := buildQueues(map[common_info.QueueID]queuesTestData{
			"reclaimer": {deserved: 1, fairShare: 4, allocated: 0},
			"victim":    {deserved: 2, fairShare: 4, allocated: 5},
		})

		Expect(reclaimable.FilterVictim(queues, reclaimerInfo, "victim")).To(BeTrue())
	})

	It("filters an in-quota victim from a strictly lower priority queue when the flag is disabled", func() {
		reclaimable := New(1, false)
		queues := map[common_info.QueueID]*rs.QueueAttributes{
			"reclaimer": {
				UID: "reclaimer", Priority: 1,
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{Deserved: 4, FairShare: 4, Allocated: 0, MaxAllowed: commonconstants.UnlimitedResourceQuantity},
				},
			},
			"victim": {
				UID: "victim", Priority: 0,
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{Deserved: 4, FairShare: 4, Allocated: 2, MaxAllowed: commonconstants.UnlimitedResourceQuantity},
				},
			},
		}

		Expect(reclaimable.FilterVictim(queues, reclaimerInfo, "victim")).To(BeFalse())
	})

	It("keeps an in-quota victim from a strictly lower priority queue when the flag is enabled", func() {
		reclaimable := New(1, true)
		queues := map[common_info.QueueID]*rs.QueueAttributes{
			"reclaimer": {
				UID: "reclaimer", Priority: 1,
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{Deserved: 4, FairShare: 4, Allocated: 0, MaxAllowed: commonconstants.UnlimitedResourceQuantity},
				},
			},
			"victim": {
				UID: "victim", Priority: 0,
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{Deserved: 4, FairShare: 4, Allocated: 2, MaxAllowed: commonconstants.UnlimitedResourceQuantity},
				},
			},
		}

		Expect(reclaimable.FilterVictim(queues, reclaimerInfo, "victim")).To(BeTrue())
	})

	It("still filters an in-quota victim with equal priority even when the flag is enabled", func() {
		reclaimable := New(1, true)
		queues := map[common_info.QueueID]*rs.QueueAttributes{
			"reclaimer": {
				UID: "reclaimer", Priority: 1,
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{Deserved: 4, FairShare: 4, Allocated: 0, MaxAllowed: commonconstants.UnlimitedResourceQuantity},
				},
			},
			"victim": {
				UID: "victim", Priority: 1,
				QueueResourceShare: rs.QueueResourceShare{
					GPU: rs.ResourceShare{Deserved: 4, FairShare: 4, Allocated: 2, MaxAllowed: commonconstants.UnlimitedResourceQuantity},
				},
			},
		}

		Expect(reclaimable.FilterVictim(queues, reclaimerInfo, "victim")).To(BeFalse())
	})
})

var _ = Describe("Reclaimable - Victims in sibling queues under a shared parent", func() {
	gpus := func(n float64) resource_info.ResourceVector {
		return resource_info.NewResourceVectorWithValues(0, 0, n, testVectorMap)
	}
	// Go randomizes map iteration order, so repeating a call covers every order of the victim queues.
	const attempts = 200

	var (
		queues      map[common_info.QueueID]*rs.QueueAttributes
		reclaimer   *ReclaimerInfo
		reclaimable *Reclaimable
	)
	BeforeEach(func() {
		queues = buildQueues(map[common_info.QueueID]queuesTestData{
			"dept-a":  {deserved: 8, fairShare: 16, allocated: 16},
			"child-a": {parentQueue: "dept-a", allocated: 4},
			"child-b": {parentQueue: "dept-a", allocated: 12},
			"dept-b":  {deserved: 8, fairShare: 8},
		})
		reclaimer = &ReclaimerInfo{
			Name:              "reclaimer",
			Namespace:         "n1",
			Queue:             "dept-b",
			IsPreemptable:     true,
			RequiredResources: gpus(8),
			VectorMap:         testVectorMap,
		}
		reclaimable = New(1.0, false)
	})

	It("rejects batches that would take the parent to deserved in some order, every time", func() {
		victims := map[common_info.QueueID][]resource_info.ResourceVector{
			"child-a": {gpus(4)},
			"child-b": {gpus(8)},
		}
		for range attempts {
			Expect(reclaimable.Reclaimable(queues, reclaimer, victims)).To(BeFalse())
		}
	})

	It("accepts batches that keep the parent above deserved in every order", func() {
		victims := map[common_info.QueueID][]resource_info.ResourceVector{
			"child-a": {gpus(2)},
			"child-b": {gpus(6)},
		}
		for range attempts {
			Expect(reclaimable.Reclaimable(queues, reclaimer, victims)).To(BeTrue())
		}
	})

	It("checks a single batch against the parent before it is taken", func() {
		victims := map[common_info.QueueID][]resource_info.ResourceVector{
			"child-b": {gpus(12)},
		}
		Expect(reclaimable.Reclaimable(queues, reclaimer, victims)).To(BeTrue())
	})

	It("does not depend on the order of batches from one queue", func() {
		for _, batches := range [][]resource_info.ResourceVector{
			{gpus(4), gpus(8)},
			{gpus(8), gpus(4)},
		} {
			victims := map[common_info.QueueID][]resource_info.ResourceVector{"child-b": batches}
			Expect(reclaimable.Reclaimable(queues, reclaimer, victims)).To(BeFalse())
		}
	})
})

func buildQueues(queuesData map[common_info.QueueID]queuesTestData) map[common_info.QueueID]*rs.QueueAttributes {
	queues := map[common_info.QueueID]*rs.QueueAttributes{}
	for name, queueData := range queuesData {
		queues[name] = &rs.QueueAttributes{
			UID:         name,
			Name:        string(name),
			ParentQueue: queueData.parentQueue,
			QueueResourceShare: rs.QueueResourceShare{
				GPU: rs.ResourceShare{
					Deserved:   queueData.deserved,
					FairShare:  queueData.fairShare,
					Allocated:  queueData.allocated,
					MaxAllowed: commonconstants.UnlimitedResourceQuantity,
				},
				CPU:    rs.ResourceShare{},
				Memory: rs.ResourceShare{},
			},
		}
	}
	return queues
}

func reclaimeeResourcesByQueue(reclaimees []*podgroup_info.PodGroupInfo) map[common_info.QueueID][]resource_info.ResourceVector {
	resources := make(map[common_info.QueueID][]resource_info.ResourceVector)
	for _, reclaimee := range reclaimees {

		if _, found := resources[reclaimee.Queue]; !found {
			resources[reclaimee.Queue] = make([]resource_info.ResourceVector, 0)
		}
		resources[reclaimee.Queue] = append(resources[reclaimee.Queue], reclaimee.GetTasksActiveAllocatedReqResourceVector())
	}

	return resources
}
