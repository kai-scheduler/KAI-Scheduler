// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package proportion

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	rec "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/reclaimable"
	rs "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/resource_share"
	commonconstants "github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

var _ = Describe("reclaimVictimFilterFn", func() {
	const (
		reclaimerQueue   common_info.QueueID = "reclaimer-queue"
		smallQueue       common_info.QueueID = "small-queue"
		overQuotaQueue   common_info.QueueID = "over-quota-queue"
		underQuotaQueue  common_info.QueueID = "under-quota-queue"
		underQuotaJobUID                     = "under-quota-job"
		migProfile                           = "nvidia.com/mig-2g.10gb"
	)

	var (
		vectorMap            *resource_info.ResourceVectorMap
		pp                   *proportionPlugin
		ssn                  *framework.Session
		allocate, deallocate func(event *framework.Event)
	)

	gpuQueue := func(uid common_info.QueueID, deserved, allocated float64) *rs.QueueAttributes {
		return &rs.QueueAttributes{
			UID:  uid,
			Name: string(uid),
			QueueResourceShare: rs.QueueResourceShare{
				GPU: rs.ResourceShare{
					Deserved:   deserved,
					FairShare:  4,
					Allocated:  allocated,
					MaxAllowed: commonconstants.UnlimitedResourceQuantity,
				},
			},
		}
	}

	gpuTask := func(uid common_info.PodID, job common_info.PodGroupID, gpus float64) *pod_info.PodInfo {
		vector := resource_info.NewResourceRequirementsWithGpus(gpus).ToVector(vectorMap)
		return &pod_info.PodInfo{
			UID:                    uid,
			Name:                   string(uid),
			Job:                    job,
			Status:                 pod_status.Pending,
			ResReqVector:           vector,
			AcceptedResourceVector: vector,
			VectorMap:              vectorMap,
		}
	}

	pendingJob := func(
		uid common_info.PodGroupID, queue common_info.QueueID, gpus float64,
	) *podgroup_info.PodGroupInfo {
		job := podgroup_info.NewPodGroupInfoWithVectorMap(uid, vectorMap, gpuTask("task-b-"+common_info.PodID(uid), uid, gpus))
		job.Name = string(uid)
		job.Queue = queue
		job.Preemptibility = v2alpha2.Preemptible
		return job
	}

	victimIn := func(uid common_info.PodGroupID, queue common_info.QueueID) *podgroup_info.PodGroupInfo {
		return &podgroup_info.PodGroupInfo{UID: uid, Queue: queue}
	}

	reclaimerRequesting := func(uid common_info.PodGroupID, vm *resource_info.ResourceVectorMap,
		name v1.ResourceName, count float64,
	) *podgroup_info.PodGroupInfo {
		vm.AddResource(name)
		request := resource_info.NewResourceVector(vm)
		request.Set(vm.GetIndex(name), count)
		task := &pod_info.PodInfo{
			UID: common_info.PodID("task-" + uid), Name: "task-" + string(uid), Job: uid,
			Status: pod_status.Pending, ResReqVector: request, AcceptedResourceVector: request, VectorMap: vm,
		}
		job := podgroup_info.NewPodGroupInfoWithVectorMap(uid, vm, task)
		job.Queue = reclaimerQueue
		return job
	}

	requestedGPUs := func(reclaimer *podgroup_info.PodGroupInfo) float64 {
		info := pp.buildReclaimerInfo(reclaimer, pp.minNodeGPUMemory, podgroup_info.PartialTaskAllocation)
		return info.RequiredResources.Get(resource_info.GPUIndex)
	}

	BeforeEach(func() {
		vectorMap = resource_info.NewResourceVectorMap()
		pp = &proportionPlugin{
			queues: map[common_info.QueueID]*rs.QueueAttributes{
				// A 2 GPU request fits the deserved quota here, so victims are judged against their
				// own deserved quota.
				reclaimerQueue: gpuQueue(reclaimerQueue, 4, 0),
				// A 2 GPU request exceeds the deserved quota here, so victims are judged against
				// their fair share of 4.
				smallQueue:      gpuQueue(smallQueue, 1, 0),
				overQuotaQueue:  gpuQueue(overQuotaQueue, 2, 3),
				underQuotaQueue: gpuQueue(underQuotaQueue, 4, 2),
			},
			reclaimablePlugin: rec.New(1, false),
			subGroupOrderFn: func(l, r interface{}) bool {
				return false
			},
			taskOrderFunc: func(l, r interface{}) bool {
				return l.(*pod_info.PodInfo).UID < r.(*pod_info.PodInfo).UID
			},
			lastSemiPreemptibleCore: map[common_info.PodGroupID]rs.ResourceQuantities{},
			victimFilterMemo:        reclaimVictimFilterMemo{byVictimQueue: map[common_info.QueueID]bool{}},
		}

		ssn = &framework.Session{ClusterInfo: api.NewClusterInfo()}
		ssn.ClusterInfo.PodGroupInfos[underQuotaJobUID] = pendingJob(underQuotaJobUID, underQuotaQueue, 3)
		// Built once, before any filter call, as OnSessionOpen registers them.
		allocate, deallocate = pp.allocateHandlerFn(ssn), pp.deallocateHandlerFn(ssn)
	})

	It("distinguishes sibling victim queues when the reclaimer shares their parent", func() {
		const department common_info.QueueID = "department"
		pp.queues[department] = gpuQueue(department, 10, 5)
		for _, queue := range []common_info.QueueID{reclaimerQueue, overQuotaQueue, underQuotaQueue} {
			pp.queues[queue].ParentQueue = department
		}

		reclaimer := pendingJob("reclaimer", reclaimerQueue, 2)
		Expect(pp.reclaimVictimFilterFn(reclaimer, victimIn("over", overQuotaQueue))).To(BeTrue())
		Expect(pp.reclaimVictimFilterFn(reclaimer, victimIn("under", underQuotaQueue))).To(BeFalse())
	})

	It("follows the victim queue's usage after allocate and deallocate events", func() {
		reclaimer := pendingJob("reclaimer", reclaimerQueue, 2)
		victim := victimIn("victim", underQuotaQueue)
		// 2 of 4 deserved GPUs allocated: under quota, not a victim.
		Expect(pp.reclaimVictimFilterFn(reclaimer, victim)).To(BeFalse())

		// 5 of 4 deserved GPUs allocated: over quota.
		event := &framework.Event{Task: gpuTask("allocated-task", underQuotaJobUID, 3)}
		allocate(event)
		Expect(pp.reclaimVictimFilterFn(reclaimer, victim)).To(BeTrue())

		// Back to 2 of 4.
		deallocate(event)
		Expect(pp.reclaimVictimFilterFn(reclaimer, victim)).To(BeFalse())
	})

	It("follows the usage of the reclaimer's own queue", func() {
		reclaimer := pendingJob("reclaimer", reclaimerQueue, 2)
		victim := victimIn("victim", overQuotaQueue)
		// 0 + 2 GPUs fit the reclaimer queue's deserved 4, and the victim queue is over its deserved 2.
		Expect(pp.reclaimVictimFilterFn(reclaimer, victim)).To(BeTrue())

		// 3 + 2 GPUs exceed the deserved 4, and the victim queue's 3 GPUs are within its fair share of 4.
		ssn.ClusterInfo.PodGroupInfos["running-job"] = pendingJob("running-job", reclaimerQueue, 3)
		allocate(&framework.Event{Task: gpuTask("running-task", "running-job", 3)})
		Expect(pp.reclaimVictimFilterFn(reclaimer, victim)).To(BeFalse())
	})

	It("follows a usage event in a sibling of the victim queue", func() {
		const (
			department common_info.QueueID = "department"
			projectA   common_info.QueueID = "project-a"
			projectB   common_info.QueueID = "project-b"
		)
		// The reclaimer queue is compared with the department, which has 3 of 4 deserved GPUs allocated.
		pp.queues[department] = gpuQueue(department, 4, 3)
		pp.queues[projectA] = gpuQueue(projectA, 4, 3)
		pp.queues[projectA].ParentQueue = department
		pp.queues[projectB] = gpuQueue(projectB, 4, 0)
		pp.queues[projectB].ParentQueue = department

		reclaimer := pendingJob("reclaimer", reclaimerQueue, 2)
		victim := victimIn("victim", projectA)
		Expect(pp.reclaimVictimFilterFn(reclaimer, victim)).To(BeFalse())

		// 2 more GPUs in the other project take the department to 5 of 4.
		ssn.ClusterInfo.PodGroupInfos["project-b-job"] = pendingJob("project-b-job", projectB, 2)
		allocate(&framework.Event{Task: gpuTask("project-b-task", "project-b-job", 2)})
		Expect(pp.reclaimVictimFilterFn(reclaimer, victim)).To(BeTrue())
	})

	It("reuses the results of every victim queue for other jobs and reclaimers with the same inputs until a usage event", func() {
		reclaimer := pendingJob("reclaimer", reclaimerQueue, 2)
		sameQueueAndRequest := pendingJob("same-queue-and-request", reclaimerQueue, 2)
		expectResults := func(reclaimer *podgroup_info.PodGroupInfo, victim string, overQuota, underQuota bool) {
			Expect(pp.reclaimVictimFilterFn(reclaimer, victimIn(common_info.PodGroupID("over-quota-"+victim), overQuotaQueue))).To(Equal(overQuota))
			Expect(pp.reclaimVictimFilterFn(reclaimer, victimIn(common_info.PodGroupID("under-quota-"+victim), underQuotaQueue))).To(Equal(underQuota))
		}
		expectResults(reclaimer, "victim-1", true, false)

		// Queue usage only changes through the usage events in a session. Written past them here, so
		// the filter has no reason to evaluate again: 1 of 2 deserved GPUs would protect the first
		// queue, and 5 of 4 would expose the second.
		pp.queues[overQuotaQueue].GPU.Allocated = 1
		pp.queues[underQuotaQueue].GPU.Allocated = 5
		expectResults(reclaimer, "victim-2", true, false)
		expectResults(sameQueueAndRequest, "victim-3", true, false)

		// A usage event for any queue makes the filter read the queues again.
		ssn.ClusterInfo.PodGroupInfos["other-job"] = pendingJob("other-job", smallQueue, 1)
		allocate(&framework.Event{Task: gpuTask("other-task", "other-job", 1)})
		expectResults(reclaimer, "victim-1", false, true)

		// The results read after the event are kept as well. Usage is written past the events again:
		// 3 of 2 deserved GPUs would expose the first queue, and 2 of 4 would protect the second.
		pp.queues[overQuotaQueue].GPU.Allocated = 3
		pp.queues[underQuotaQueue].GPU.Allocated = 2
		expectResults(sameQueueAndRequest, "victim-4", false, true)
	})

	It("does not reuse a result for a reclaimer in another queue with the same request", func() {
		fitsQuota := pendingJob("fits-quota", reclaimerQueue, 2)
		exceedsQuota := pendingJob("exceeds-quota", smallQueue, 2)
		victim := victimIn("victim", overQuotaQueue)

		// 3 allocated GPUs are over the deserved 2 and under the fair share of 4.
		Expect(pp.reclaimVictimFilterFn(fitsQuota, victim)).To(BeTrue())
		Expect(pp.reclaimVictimFilterFn(exceedsQuota, victim)).To(BeFalse())
		Expect(pp.reclaimVictimFilterFn(fitsQuota, victim)).To(BeTrue())
	})

	It("follows a reclaimer whose request changes without a usage event", func() {
		reclaimer := pendingJob("reclaimer", reclaimerQueue, 2)
		victim := victimIn("victim", overQuotaQueue)
		Expect(requestedGPUs(reclaimer)).To(Equal(float64(2)))
		Expect(pp.reclaimVictimFilterFn(reclaimer, victim)).To(BeTrue())

		// The new task sorts first and becomes the one the job asks for. 6 GPUs exceed the
		// reclaimer queue's deserved 4, so the victim is now judged against its fair share.
		reclaimer.AddTaskInfo(gpuTask("task-a-reclaimer", reclaimer.UID, 6))
		Expect(requestedGPUs(reclaimer)).To(Equal(float64(6)))
		Expect(pp.reclaimVictimFilterFn(reclaimer, victim)).To(BeFalse())
	})

	It("distinguishes MIG slice counts in the same vector map", func() {
		oneSlice := reclaimerRequesting("one-slice", vectorMap, migProfile, 1)
		threeSlices := reclaimerRequesting("three-slices", vectorMap, migProfile, 3)
		victim := victimIn("victim", overQuotaQueue)

		// One 2g slice fits the reclaimer's quota of 4. Three slices exceed it, so the
		// victim's 3 GPUs are compared with its fair share of 4 instead of its quota of 2.
		Expect(pp.reclaimVictimFilterFn(oneSlice, victim)).To(BeTrue())
		Expect(pp.reclaimVictimFilterFn(threeSlices, victim)).To(BeFalse())
	})

	It("does not reuse a result for a reclaimer whose vector map reads the same request differently", func() {
		// Both requests are 1 of the resource at index 4. With a 2g MIG profile there it counts as 2 GPUs,
		// which leaves the victim queue's 2 of 4 deserved GPUs protected. With another resource there the
		// request has no GPUs, so the victim queue is not protected.
		migReclaimer := reclaimerRequesting("mig", vectorMap, migProfile, 1)
		otherReclaimer := reclaimerRequesting("other", resource_info.NewResourceVectorMap(), "example.com/other", 1)

		Expect(pp.reclaimVictimFilterFn(migReclaimer, victimIn("victim-1", underQuotaQueue))).To(BeFalse())
		Expect(pp.reclaimVictimFilterFn(otherReclaimer, victimIn("victim-2", underQuotaQueue))).To(BeTrue())
	})
})
