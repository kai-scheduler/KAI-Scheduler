// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaimable

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	rs "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/resource_share"
	commonconstants "github.com/kai-scheduler/api/constants"
)

func gpuVictimBatch(plannedGPUs, nonPipelinedGPUs float64, hasNonPipelined bool) VictimResources {
	planned := resource_info.NewResourceVectorWithValues(0, 0, plannedGPUs, testVectorMap)
	var nonPipelined resource_info.ResourceVector
	if hasNonPipelined {
		nonPipelined = resource_info.NewResourceVectorWithValues(0, 0, nonPipelinedGPUs, testVectorMap)
	}
	return VictimResources{
		Planned:         planned,
		NonPipelined:    nonPipelined,
		HasNonPipelined: hasNonPipelined,
	}
}

func cpuMemVictimBatch(
	plannedCPU, plannedMem, nonPipelinedCPU, nonPipelinedMem float64, hasNonPipelined bool,
) VictimResources {
	planned := resource_info.NewResourceVectorWithValues(plannedCPU, plannedMem, 0, testVectorMap)
	var nonPipelined resource_info.ResourceVector
	if hasNonPipelined {
		nonPipelined = resource_info.NewResourceVectorWithValues(nonPipelinedCPU, nonPipelinedMem, 0, testVectorMap)
	}
	return VictimResources{
		Planned:         planned,
		NonPipelined:    nonPipelined,
		HasNonPipelined: hasNonPipelined,
	}
}

func gpuQueueAttr(
	uid common_info.QueueID,
	parent common_info.QueueID,
	priority int,
	deserved, fairShare, allocated, pipelined float64,
) *rs.QueueAttributes {
	return &rs.QueueAttributes{
		UID:         uid,
		Name:        string(uid),
		ParentQueue: parent,
		Priority:    priority,
		QueueResourceShare: rs.QueueResourceShare{
			GPU: rs.ResourceShare{
				Deserved:   deserved,
				FairShare:  fairShare,
				Allocated:  allocated,
				Pipelined:  pipelined,
				MaxAllowed: commonconstants.UnlimitedResourceQuantity,
			},
			CPU:    rs.ResourceShare{MaxAllowed: commonconstants.UnlimitedResourceQuantity},
			Memory: rs.ResourceShare{MaxAllowed: commonconstants.UnlimitedResourceQuantity},
		},
	}
}

func TestReclaimablePipelinedQuotaAndFairShare(t *testing.T) {
	reclaimer := &ReclaimerInfo{
		Name:              "reclaimer",
		Namespace:         "ns",
		Queue:             "inference-b",
		IsPreemptable:     true,
		RequiredResources: resource_info.NewResourceVectorWithValues(0, 0, 8, testVectorMap),
		VectorMap:         testVectorMap,
	}

	t.Run("quota reclaim protects in-quota running pod when pipelined pod pushes allocated over deserved", func(t *testing.T) {
		queues := map[common_info.QueueID]*rs.QueueAttributes{
			"inference-a": gpuQueueAttr("inference-a", "", 0, 8, 16, 16, 8),
			"inference-b": gpuQueueAttr("inference-b", "", 0, 8, 8, 0, 0),
		}
		rec := New(1.0, false)
		victims := map[common_info.QueueID][]VictimResources{
			"inference-a": {gpuVictimBatch(8, 8, true)},
		}
		assert.False(t, rec.Reclaimable(queues, reclaimer, victims))
	})

	t.Run("pipelined-only displacement succeeds when planned allocated exceeds deserved", func(t *testing.T) {
		queues := map[common_info.QueueID]*rs.QueueAttributes{
			"inference-a": gpuQueueAttr("inference-a", "", 0, 8, 16, 16, 8),
			"inference-b": gpuQueueAttr("inference-b", "", 0, 8, 8, 0, 0),
		}
		rec := New(1.0, false)
		victims := map[common_info.QueueID][]VictimResources{
			"inference-a": {gpuVictimBatch(8, 0, false)},
		}
		assert.True(t, rec.Reclaimable(queues, reclaimer, victims))
	})

	t.Run("pipelined-only batch rejected once planned remaining usage reaches deserved quota", func(t *testing.T) {
		// Deserved=8, Allocated=12, Pipelined=12 (two 4-GPU pipelined victims).
		// First 4P sees Planned=12 > 8 (leaves 8); second 4P sees Planned=8 <= 8 -> rejected.
		queues := map[common_info.QueueID]*rs.QueueAttributes{
			"inference-a": gpuQueueAttr("inference-a", "", 0, 8, 16, 12, 12),
			"inference-b": gpuQueueAttr("inference-b", "", 0, 8, 8, 0, 0),
		}
		rec := New(1.0, false)
		single := map[common_info.QueueID][]VictimResources{
			"inference-a": {gpuVictimBatch(4, 0, false)},
		}
		assert.True(t, rec.Reclaimable(queues, reclaimer, single))

		twoBatches := map[common_info.QueueID][]VictimResources{
			"inference-a": {gpuVictimBatch(4, 0, false), gpuVictimBatch(4, 0, false)},
		}
		assert.False(t, rec.Reclaimable(queues, reclaimer, twoBatches))
	})

	t.Run("fair share reclaim protects running pod when only pipelined pod exceeds fair share", func(t *testing.T) {
		// Reclaimer is already over its own deserved quota (0), so only MaintainFairShareStrategy applies.
		fairShareReclaimer := &ReclaimerInfo{
			Name:              "reclaimer",
			Namespace:         "ns",
			Queue:             "q-reclaimer",
			IsPreemptable:     true,
			RequiredResources: resource_info.NewResourceVectorWithValues(0, 0, 4, testVectorMap),
			VectorMap:         testVectorMap,
		}
		queues := map[common_info.QueueID]*rs.QueueAttributes{
			"q-victim":    gpuQueueAttr("q-victim", "", 0, 4, 8, 12, 4),
			"q-reclaimer": gpuQueueAttr("q-reclaimer", "", 0, 0, 8, 0, 0),
		}
		rec := New(1.0, false)

		// Running pod leaves non-pipelined at 8 <= fairShare 8 -> protected.
		runningVictim := map[common_info.QueueID][]VictimResources{
			"q-victim": {gpuVictimBatch(4, 4, true)},
		}
		assert.False(t, rec.Reclaimable(queues, fairShareReclaimer, runningVictim))

		// Pipelined-only victim sees planned 12 > fairShare 8 -> allowed.
		pipelinedVictim := map[common_info.QueueID][]VictimResources{
			"q-victim": {gpuVictimBatch(4, 0, false)},
		}
		assert.True(t, rec.Reclaimable(queues, fairShareReclaimer, pipelinedVictim))
	})

	t.Run("genuine over-quota reclaim still allows indivisible gang taking queue below quota", func(t *testing.T) {
		queues := map[common_info.QueueID]*rs.QueueAttributes{
			"inference-a": gpuQueueAttr("inference-a", "", 0, 8, 16, 16, 0),
			"inference-b": gpuQueueAttr("inference-b", "", 0, 8, 8, 0, 0),
		}
		rec := New(1.0, false)
		victims := map[common_info.QueueID][]VictimResources{
			"inference-a": {gpuVictimBatch(16, 16, true)},
		}
		assert.True(t, rec.Reclaimable(queues, reclaimer, victims))
	})

	t.Run("opt-in in-quota queue priority strategy stays unchanged when pipelined pods exist", func(t *testing.T) {
		queues := map[common_info.QueueID]*rs.QueueAttributes{
			"inference-a": gpuQueueAttr("inference-a", "", 0, 8, 16, 16, 8),
			"inference-b": gpuQueueAttr("inference-b", "", 1, 8, 8, 0, 0),
		}
		rec := New(1.0, true)
		victims := map[common_info.QueueID][]VictimResources{
			"inference-a": {gpuVictimBatch(8, 8, true)},
		}
		assert.True(t, rec.Reclaimable(queues, reclaimer, victims))
	})
}

func TestReclaimableMixedVictimsInOneQueue(t *testing.T) {
	reclaimer := &ReclaimerInfo{
		Name:              "reclaimer",
		Namespace:         "ns",
		Queue:             "q-reclaimer",
		IsPreemptable:     true,
		RequiredResources: resource_info.NewResourceVectorWithValues(0, 0, 8, testVectorMap),
		VectorMap:         testVectorMap,
	}

	t.Run("separate PodGroups: pipelined plus in-quota running rejected in both orders", func(t *testing.T) {
		queues := map[common_info.QueueID]*rs.QueueAttributes{
			"q-victim":    gpuQueueAttr("q-victim", "", 0, 8, 16, 16, 8),
			"q-reclaimer": gpuQueueAttr("q-reclaimer", "", 0, 8, 8, 0, 0),
		}
		rec := New(1.0, false)

		orderA := map[common_info.QueueID][]VictimResources{
			"q-victim": {gpuVictimBatch(8, 0, false), gpuVictimBatch(8, 8, true)},
		}
		orderB := map[common_info.QueueID][]VictimResources{
			"q-victim": {gpuVictimBatch(8, 8, true), gpuVictimBatch(8, 0, false)},
		}
		assert.False(t, rec.Reclaimable(queues, reclaimer, orderA))
		assert.False(t, rec.Reclaimable(queues, reclaimer, orderB))
	})

	t.Run("separate PodGroups: single-pass solver order does not exceed allocated-only eligibility", func(t *testing.T) {
		// Deserved=8, Running=12 (8+4), Pipelined=4 (Allocated=16).
		// orderA [4P, 8R]: 4P sees Planned=16 > 8 (leaves 12), then 8R sees NonPipelined=12 > 8 -> True.
		// orderB [8R, 4P]: 8R sees NonPipelined=12 > 8 (leaves Planned=8, NonPipelined=4), then 4P sees Planned=8 <= 8 -> False.
		queues := map[common_info.QueueID]*rs.QueueAttributes{
			"q-victim":    gpuQueueAttr("q-victim", "", 0, 8, 16, 16, 4),
			"q-reclaimer": gpuQueueAttr("q-reclaimer", "", 0, 8, 8, 0, 0),
		}
		rec := New(1.0, false)

		orderA := map[common_info.QueueID][]VictimResources{
			"q-victim": {gpuVictimBatch(4, 0, false), gpuVictimBatch(8, 8, true)},
		}
		orderB := map[common_info.QueueID][]VictimResources{
			"q-victim": {gpuVictimBatch(8, 8, true), gpuVictimBatch(4, 0, false)},
		}
		assert.True(t, rec.Reclaimable(queues, reclaimer, orderA))
		assert.False(t, rec.Reclaimable(queues, reclaimer, orderB))
	})

	t.Run("single indivisible mixed gang checked against non-pipelined usage", func(t *testing.T) {
		// Deserved=8, Running=8, Pipelined=8 (Allocated=16): mixed gang (8R + 8P) rejected.
		queuesInQuota := map[common_info.QueueID]*rs.QueueAttributes{
			"q-victim":    gpuQueueAttr("q-victim", "", 0, 8, 16, 16, 8),
			"q-reclaimer": gpuQueueAttr("q-reclaimer", "", 0, 8, 8, 0, 0),
		}
		rec := New(1.0, false)
		mixedGang := map[common_info.QueueID][]VictimResources{
			"q-victim": {gpuVictimBatch(16, 8, true)},
		}
		assert.False(t, rec.Reclaimable(queuesInQuota, reclaimer, mixedGang))
	})

	t.Run("single indivisible mixed gang deducts only non-pipelined portion from non-pipelined total", func(t *testing.T) {
		// Deserved=4, Running=12, Pipelined=4 (Allocated=16).
		// Batch 1 is a mixed gang (Planned=8, NonPipelined=4).
		// After Batch 1: Planned=8, NonPipelined=12-4=8 (> 4).
		// Batch 2 is a 4-GPU running pod: passes because remaining NonPipelined is 8 > 4.
		// (If Batch 1 had erroneously deducted Planned=8 from NonPipelined, NonPipelined would be 4 <= 4 and reject Batch 2.)
		queues := map[common_info.QueueID]*rs.QueueAttributes{
			"q-victim":    gpuQueueAttr("q-victim", "", 0, 4, 16, 16, 4),
			"q-reclaimer": gpuQueueAttr("q-reclaimer", "", 0, 8, 8, 0, 0),
		}
		rec := New(1.0, false)
		victims := map[common_info.QueueID][]VictimResources{
			"q-victim": {
				gpuVictimBatch(8, 4, true),
				gpuVictimBatch(4, 4, true),
			},
		}
		assert.True(t, rec.Reclaimable(queues, reclaimer, victims))
	})

	t.Run("all-non-pipelined batch aliasing Planned and NonPipelined updates remaining maps accurately", func(t *testing.T) {
		// Deserved=8, Running=12, Pipelined=4 (Allocated=16).
		// Each aliased batch reuses the same ResourceVector for Planned and NonPipelined,
		// matching getResources for all-non-pipelined batches.
		queues := map[common_info.QueueID]*rs.QueueAttributes{
			"q-victim":    gpuQueueAttr("q-victim", "", 0, 8, 16, 16, 4),
			"q-reclaimer": gpuQueueAttr("q-reclaimer", "", 0, 8, 8, 0, 0),
		}
		rec := New(1.0, false)
		aliasedBatch := func(gpus float64) VictimResources {
			vec := resource_info.NewResourceVectorWithValues(0, 0, gpus, testVectorMap)
			return VictimResources{
				Planned:         vec,
				NonPipelined:    vec,
				HasNonPipelined: true,
			}
		}

		// First 4-GPU non-pipelined batch passes and reduces NonPipelined from 12 to Deserved (8).
		assert.True(t, rec.Reclaimable(queues, reclaimer, map[common_info.QueueID][]VictimResources{
			"q-victim": {aliasedBatch(4)},
		}))
		// A second 4-GPU non-pipelined batch then sees NonPipelined=8 <= 8 and is rejected.
		assert.False(t, rec.Reclaimable(queues, reclaimer, map[common_info.QueueID][]VictimResources{
			"q-victim": {aliasedBatch(4), aliasedBatch(4)},
		}))
		// Sequential subtraction also reduces Planned from 16 to 12, allowing one 4-GPU pipelined batch
		// (leaving Planned=8) and rejecting a second 4-GPU pipelined batch.
		assert.True(t, rec.Reclaimable(queues, reclaimer, map[common_info.QueueID][]VictimResources{
			"q-victim": {aliasedBatch(4), gpuVictimBatch(4, 0, false)},
		}))
		assert.False(t, rec.Reclaimable(queues, reclaimer, map[common_info.QueueID][]VictimResources{
			"q-victim": {aliasedBatch(4), gpuVictimBatch(4, 0, false), gpuVictimBatch(4, 0, false)},
		}))
	})
}

func TestReclaimableSharedAncestorsWithPipelinedUsage(t *testing.T) {
	reclaimer := &ReclaimerInfo{
		Name:              "reclaimer",
		Namespace:         "ns",
		Queue:             "dept-b-leaf",
		IsPreemptable:     true,
		RequiredResources: resource_info.NewResourceVectorWithValues(0, 0, 8, testVectorMap),
		VectorMap:         testVectorMap,
	}

	t.Run("parent non-pipelined usage protects child B running pod when child A has pipelined work", func(t *testing.T) {
		// dept-a has Deserved=8, FairShare=16; child-a has 8P, child-b has 8R -> dept-a Allocated=16, Pipelined=8.
		queues := map[common_info.QueueID]*rs.QueueAttributes{
			"dept-a":      gpuQueueAttr("dept-a", "", 0, 8, 16, 16, 8),
			"child-a":     gpuQueueAttr("child-a", "dept-a", 0, 4, 8, 8, 8),
			"child-b":     gpuQueueAttr("child-b", "dept-a", 0, 4, 8, 8, 0),
			"dept-b":      gpuQueueAttr("dept-b", "", 0, 8, 8, 0, 0),
			"dept-b-leaf": gpuQueueAttr("dept-b-leaf", "dept-b", 0, 8, 8, 0, 0),
		}
		rec := New(1.0, false)

		// Evicting child-b's running pod checks leveled queue dept-a's NonPipelined (8 <= 8) -> rejected.
		assert.False(t, rec.Reclaimable(queues, reclaimer, map[common_info.QueueID][]VictimResources{
			"child-b": {gpuVictimBatch(8, 8, true)},
		}))

		// Evicting both child-a's pipelined pod and child-b's running pod -> still rejected.
		assert.False(t, rec.Reclaimable(queues, reclaimer, map[common_info.QueueID][]VictimResources{
			"child-a": {gpuVictimBatch(8, 0, false)},
			"child-b": {gpuVictimBatch(8, 8, true)},
		}))

		// Displacing only child-a's pipelined pod checks dept-a's Planned (16 > 8) -> allowed.
		assert.True(t, rec.Reclaimable(queues, reclaimer, map[common_info.QueueID][]VictimResources{
			"child-a": {gpuVictimBatch(8, 0, false)},
		}))
	})

	t.Run("genuine over-quota parent with mixed sibling child victims is deterministic across 50 runs", func(t *testing.T) {
		// dept-a has Deserved=8, FairShare=16; child-a has 4P, child-b has 12R -> dept-a Allocated=16, Pipelined=4, NonPipelined=12.
		// Evicting 4P from child-a + 8R from child-b must pass on EVERY run regardless of Go map iteration order.
		rec := New(1.0, false)
		for range 50 {
			queues := map[common_info.QueueID]*rs.QueueAttributes{
				"dept-a":      gpuQueueAttr("dept-a", "", 0, 8, 16, 16, 4),
				"child-a":     gpuQueueAttr("child-a", "dept-a", 0, 4, 8, 4, 4),
				"child-b":     gpuQueueAttr("child-b", "dept-a", 0, 4, 8, 12, 0),
				"dept-b":      gpuQueueAttr("dept-b", "", 0, 8, 8, 0, 0),
				"dept-b-leaf": gpuQueueAttr("dept-b-leaf", "dept-b", 0, 8, 8, 0, 0),
			}
			victims := map[common_info.QueueID][]VictimResources{
				"child-a": {gpuVictimBatch(4, 0, false)},
				"child-b": {gpuVictimBatch(8, 8, true)},
			}
			assert.True(t, rec.Reclaimable(queues, reclaimer, victims))
		}
	})
}

func TestReclaimableCPUMemoryOnlyPipelinedProtection(t *testing.T) {
	reclaimer := &ReclaimerInfo{
		Name:              "cpu-reclaimer",
		Namespace:         "ns",
		Queue:             "q-b",
		IsPreemptable:     true,
		RequiredResources: resource_info.NewResourceVectorWithValues(4000, 4096, 0, testVectorMap),
		VectorMap:         testVectorMap,
	}
	queues := map[common_info.QueueID]*rs.QueueAttributes{
		"q-a": {
			UID:  "q-a",
			Name: "q-a",
			QueueResourceShare: rs.QueueResourceShare{
				CPU: rs.ResourceShare{
					Deserved:   4000,
					FairShare:  8000,
					Allocated:  8000,
					Pipelined:  4000,
					MaxAllowed: commonconstants.UnlimitedResourceQuantity,
				},
				Memory: rs.ResourceShare{
					Deserved:   4096,
					FairShare:  8192,
					Allocated:  8192,
					Pipelined:  4096,
					MaxAllowed: commonconstants.UnlimitedResourceQuantity,
				},
				GPU: rs.ResourceShare{MaxAllowed: commonconstants.UnlimitedResourceQuantity},
			},
		},
		"q-b": {
			UID:  "q-b",
			Name: "q-b",
			QueueResourceShare: rs.QueueResourceShare{
				CPU: rs.ResourceShare{
					Deserved:   4000,
					FairShare:  4000,
					Allocated:  0,
					MaxAllowed: commonconstants.UnlimitedResourceQuantity,
				},
				Memory: rs.ResourceShare{
					Deserved:   4096,
					FairShare:  4096,
					Allocated:  0,
					MaxAllowed: commonconstants.UnlimitedResourceQuantity,
				},
				GPU: rs.ResourceShare{MaxAllowed: commonconstants.UnlimitedResourceQuantity},
			},
		},
	}

	rec := New(1.0, false)

	// Non-pipelined CPU/Memory running pod is protected (Allocated - Pipelined == Deserved).
	assert.False(t, rec.Reclaimable(queues, reclaimer, map[common_info.QueueID][]VictimResources{
		"q-a": {cpuMemVictimBatch(4000, 4096, 4000, 4096, true)},
	}))

	// Pipelined-only CPU/Memory pod can still be displaced (Planned Allocated > Deserved).
	assert.True(t, rec.Reclaimable(queues, reclaimer, map[common_info.QueueID][]VictimResources{
		"q-a": {cpuMemVictimBatch(4000, 4096, 0, 0, false)},
	}))
}
