// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaimable

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
)

var _ = Describe("Reclaim scenarios with pipelined allocations", func() {
	gpu := func(gpus float64) resource_info.ResourceVector {
		return resource_info.NewResourceVectorWithValues(0, 0, gpus, testVectorMap)
	}
	request := &ReclaimerInfo{
		Queue:             "reclaimer",
		RequiredResources: gpu(8),
		VectorMap:         testVectorMap,
		IsPreemptable:     true,
	}

	DescribeTable("evaluates victim batches against quota",
		func(allocated, pipelined float64, victims []VictimResources, priorityReclaim, want bool) {
			queues := buildQueues(map[common_info.QueueID]queuesTestData{
				"reclaimer": {deserved: 8, fairShare: 8},
				"victim":    {deserved: 8, fairShare: 16, allocated: allocated},
			})
			queues["victim"].GPU.Pipelined = pipelined
			queues["reclaimer"].Priority = 1

			Expect(New(1, priorityReclaim).Reclaimable(queues, request, map[common_info.QueueID][]VictimResources{
				"victim": victims,
			})).To(Equal(want))
		},
		Entry("rejects a mixed gang when its nonpipelined allocation equals quota",
			16.0, 8.0, []VictimResources{{NonPipelined: gpu(8), Pipelined: gpu(8)}}, false, false),
		Entry("rejects running victims at quota after a pipeline-only batch",
			16.0, 8.0, []VictimResources{{Pipelined: gpu(8)}, {NonPipelined: gpu(8)}}, false, false),
		Entry("can reclaim a pipeline-only batch from a queue counted over quota",
			16.0, 8.0, []VictimResources{{Pipelined: gpu(8)}}, false, true),
		Entry("does not reclaim a pipeline-only batch from within quota",
			8.0, 8.0, []VictimResources{{Pipelined: gpu(8)}}, false, false),
		Entry("can reclaim a whole gang when nonpipelined allocation is over quota",
			17.0, 8.0, []VictimResources{{NonPipelined: gpu(9), Pipelined: gpu(8)}}, false, true),
		Entry("a pipeline-only batch leaves nonpipelined allocation for the next batch",
			17.0, 8.0, []VictimResources{{Pipelined: gpu(8)}, {NonPipelined: gpu(9)}}, false, true),
		Entry("preserves opt-in priority reclaim when nonpipelined allocation equals quota",
			16.0, 8.0, []VictimResources{{NonPipelined: gpu(8)}}, true, true),
	)

	It("requires nonpipelined usage to exceed fair share for a reclaimer above quota", func() {
		queues := buildQueues(map[common_info.QueueID]queuesTestData{
			"reclaimer": {deserved: 4, fairShare: 8},
			"victim":    {deserved: 8, fairShare: 16, allocated: 24},
		})
		queues["victim"].GPU.Pipelined = 8
		victims := map[common_info.QueueID][]VictimResources{"victim": {{NonPipelined: gpu(8)}}}
		reclaim := New(1, false)
		Expect(reclaim.Reclaimable(queues, request, victims)).To(BeFalse())

		queues["victim"].GPU.Allocated++
		Expect(reclaim.Reclaimable(queues, request, victims)).To(BeTrue())
	})

	It("excludes a sibling leaf's pipelined allocation when comparing ancestor queues", func() {
		queues := buildQueues(map[common_info.QueueID]queuesTestData{
			"reclaimer-parent": {deserved: 8, fairShare: 8},
			"reclaimer":        {parentQueue: "reclaimer-parent", deserved: 8, fairShare: 8},
			"victim-parent":    {deserved: 8, fairShare: 16, allocated: 16},
			"running-leaf":     {parentQueue: "victim-parent", fairShare: 8, allocated: 8},
			"pipelined-leaf":   {parentQueue: "victim-parent", deserved: 8, fairShare: 8, allocated: 8},
		})
		queues["victim-parent"].GPU.Pipelined = 8
		queues["pipelined-leaf"].GPU.Pipelined = 8
		victims := map[common_info.QueueID][]VictimResources{
			"running-leaf": {{NonPipelined: gpu(8)}},
		}
		reclaim := New(1, false)

		Expect(reclaim.Reclaimable(queues, request, victims)).To(BeFalse())

		// The same allocation permits reclaim when it is no longer tentative.
		queues["victim-parent"].GPU.Pipelined = 0
		queues["pipelined-leaf"].GPU.Pipelined = 0
		Expect(reclaim.Reclaimable(queues, request, victims)).To(BeTrue())
	})
})
