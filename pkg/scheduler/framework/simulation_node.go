// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"slices"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
)

// Each node assigns one bit to each distinct (pod, operation) seen in this
// solve. The active bits identify a set exactly, independent of eviction order.
// Undo clears a bit, so replaying the same victims restores the same version.
type simulationNode struct {
	node         *node_info.NodeInfo
	changes      map[nodeChange]uint64
	active       uint64
	version      uint64 // exact identities for predicates
	scoreVersion uint64
	replica      *pod_info.PodInfo
	replicaBits  uint64
	index        int // position in the current unordered candidate slice

	// Use fresh versions while any operation beyond the bit budget is active.
	// Once they roll back we can recognize the tracked set again.
	overflow int
	serial   uint64
}

type nodeChange struct {
	pod       common_info.PodID
	operation string
}

func (c *nodeScoreCache) node(n *node_info.NodeInfo) *simulationNode {
	state := c.nodes[n]
	if state == nil {
		state = &simulationNode{node: n}
		c.nodes[n] = state
	}
	return state
}

// Fresh versions never collide with a replayable set of up to 63 changes.
const noReplay uint64 = 1 << 63

func (s *simulationNode) freshVersion() {
	s.serial++
	s.version = noReplay | s.serial
	s.scoreVersion = s.version
}

func (s *simulationNode) invalidate() {
	s.changes = nil
	s.freshVersion()
}

// Some node methods can fail after modifying the node. Never restore a
// previously cached version if the operation did not finish cleanly.
func (ssn *Session) invalidateNode(node *node_info.NodeInfo) {
	if ssn.nodeScoreCache != nil {
		ssn.nodeScoreCache.node(node).invalidate()
	}
}

func (ssn *Session) recordNodeChange(n *node_info.NodeInfo, task *pod_info.PodInfo, operation string, reversed bool) {
	if ssn.nodeScoreCache == nil || n == nil {
		return
	}
	s := ssn.nodeScoreCache.node(n)
	// A different device placement can accompany an otherwise identical
	// operation. Also stop replaying a node after any ambiguous transition.
	if (s.changes == nil && s.serial != 0) || task.UID == "" || task.IsSharedGPURequest() ||
		task.IsSharedGPUAllocation() || usesDRA(task) || len(task.ResourceClaimInfo) > 0 {
		s.invalidate()
		return
	}
	change := nodeChange{task.UID, operation}
	bit := s.changes[change]
	if bit == 0 && !reversed && len(s.changes) < 63 {
		if s.changes == nil {
			s.changes = make(map[nodeChange]uint64)
		}
		bit = 1 << len(s.changes)
		s.changes[change] = bit
		if operation == pipeline && task.Job != "" && task.Job == ssn.nodeScoreCache.pendingJob {
			s.trackReplica(task, bit)
		}
	}
	switch {
	case bit == 0:
		if reversed {
			if s.overflow == 0 {
				s.invalidate()
				return
			}
			s.overflow--
		} else {
			s.overflow++
		}
	case (s.active&bit != 0) != reversed:
		// Never let a duplicate change cancel a live operation.
		s.invalidate()
		return
	default:
		s.active ^= bit
	}
	if s.overflow > 0 {
		s.freshVersion()
	} else {
		s.version = s.active
		s.scoreVersion = s.active
		// With exactly one replica present, use the first replica's bit for
		// scoring. Multiple simultaneous placements keep distinct identities.
		if active := s.active & s.replicaBits; active != 0 && active&(active-1) == 0 {
			first := s.replicaBits & -s.replicaBits
			s.scoreVersion = s.active&^active | first
		}
	}
}

// Recognize one group of interchangeable placements per node. Compare the
// pods only when a new pipeline operation is recorded, never on score lookup.
func (s *simulationNode) trackReplica(task *pod_info.PodInfo, bit uint64) {
	if task.Pod == nil || !task.IsRegularGPURequest() || task.HasDRAGPUClaim ||
		task.IsResizeStandIn || !task.NUMAPlacement.IsEmpty() || len(task.GetAllStorageClaims()) > 0 ||
		pod_info.IsKaiUtilityPod(task.Pod) || len(task.ResReqVector) == 0 ||
		!slices.Equal(task.ResReqVector, task.AcceptedResourceVector) {
		return
	}
	if s.replica == nil {
		s.replica = task
	} else if r := s.replica; r.SubGroupName != task.SubGroupName || r.Namespace != task.Namespace ||
		r.VectorMap != task.VectorMap || !slices.Equal(r.ResReqVector, task.ResReqVector) ||
		r.GetSchedulingConstraintsSignature() != task.GetSchedulingConstraintsSignature() {
		return
	}
	s.replicaBits |= bit
}
