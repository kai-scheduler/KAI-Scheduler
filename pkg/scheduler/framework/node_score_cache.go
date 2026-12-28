// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"encoding/binary"
	"math"
	"slices"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
)

// NodeScoreCacheKey runs after pre-order. Return a comparable key for any inputs
// shared across candidates (e.g. the binpack range), or false to bypass reuse.
type NodeScoreCacheKey func(*pod_info.PodInfo) (key any, cacheable bool)

// AddCacheableNodeOrderFn opts a pure scorer into reuse within one solve. Besides
// its key, a scorer may depend on immutable pod and node data and the active
// statement operations on this node.
// A nil key means there are no additional inputs.
func (ssn *Session) AddCacheableNodeOrderFn(fn api.NodeOrderFn, key NodeScoreCacheKey) {
	ssn.AddNodeOrderFn(fn)
	ssn.nodeScoreKeys = append(ssn.nodeScoreKeys, key)
}

// AddReplicaInvariantNodeOrderFn additionally allows reuse when a different
// replica of the pending job is pipelined on the scored node. The scorer must
// be insensitive to the identity and metadata of that resident replica.
func (ssn *Session) AddReplicaInvariantNodeOrderFn(fn api.NodeOrderFn, key NodeScoreCacheKey) {
	ssn.AddCacheableNodeOrderFn(fn, key)
	ssn.replicaInvariantScorers++
}

// AddSharedNodeOrderFn also permits different pods to share one ordered row.
// The key must cover any scoring input beyond the scheduling constraints,
// request vector and node state, including any job-specific inputs.
func (ssn *Session) AddSharedNodeOrderFn(fn api.NodeOrderFn, key NodeScoreCacheKey) {
	ssn.AddReplicaInvariantNodeOrderFn(fn, key)
	ssn.sharedScorers++
}

type scoreGroup struct {
	signature common_info.SchedulingConstraintsSignature
	vectorMap *resource_info.ResourceVectorMap
	request   string
	cpuOnly   bool
}

type nodeScoreCache struct {
	shared     map[scoreGroup]*podScores
	pendingJob common_info.PodGroupID
	pods       map[common_info.PodID]*podScores
	nodes      map[*node_info.NodeInfo]*simulationNode
	predicates map[predicateKey]predicateResult
	readOnly   bool
	// Only the session goroutine manages the sorted rows and scratch space.
	// Scoring workers receive disjoint ranges of misses, and finish before merge.
	misses []nodeScore
	hits   []cachedScore
}

type podScores struct {
	first  common_info.PodID
	shared bool
	keys   []any
	scores []cachedScore // sorted by score, then name
}

type cachedScore struct {
	state   *simulationNode
	version uint64
	score   float64
}

// BeginNodeScoreCache scopes reuse to the probes of a single job. The returned
// cleanup also drops victim scores before a successful statement is committed.
func (ssn *Session) BeginNodeScoreCache(pending ...*pod_info.PodInfo) func() {
	c := &nodeScoreCache{nodes: make(map[*node_info.NodeInfo]*simulationNode)}
	// Unknown scorers may read arbitrary cluster state. Node-local predicates
	// opt in independently and can still be reused.
	if len(ssn.NodeOrderFns) > 0 && len(ssn.nodeScoreKeys) == len(ssn.NodeOrderFns) {
		c.pods = make(map[common_info.PodID]*podScores)
		if ssn.sharedScorers == len(ssn.NodeOrderFns) {
			c.shared = make(map[scoreGroup]*podScores)
		}
		if len(pending) > 1 && ssn.replicaInvariantScorers == len(ssn.NodeOrderFns) {
			c.pendingJob = pending[0].Job
		}
	}
	ssn.nodeScoreCache = c
	return func() { ssn.nodeScoreCache = nil }
}

// SetNodeScoreCacheReadOnly prevents admitting new rows or predicate results.
// A row used by multiple pods may still refresh for the next pod in this probe.
func (ssn *Session) SetNodeScoreCacheReadOnly(readOnly bool) {
	if ssn.nodeScoreCache != nil {
		ssn.nodeScoreCache.readOnly = readOnly
	}
}

func (c *nodeScoreCache) forTask(task *pod_info.PodInfo, keys []NodeScoreCacheKey) *podScores {
	if c.pods == nil || task.UID == "" {
		return nil
	}
	row := c.rowFor(task, len(keys))
	if row == nil {
		return nil
	}
	for i, key := range keys {
		if key == nil {
			continue
		}
		value, ok := key(task)
		if !ok {
			return nil
		}
		if row.keys[i] != value {
			if c.readOnly && !row.shared {
				return nil
			}
			row.scores = row.scores[:0]
			row.keys[i] = value
		}
	}
	return row
}

// Immutable pod requests use the same session resource indices. Preserve
// every element, including extended resources, without rounding or hashing.
func groupForScore(task *pod_info.PodInfo) (scoreGroup, bool) {
	if task.Pod == nil || !task.IsRegularGPURequest() || len(task.ResReqVector) == 0 ||
		task.IsResizeStandIn || task.IsLegacyMIGtask || task.HasDRAGPUClaim || usesDRA(task) ||
		len(task.ResourceClaimInfo) > 0 || len(task.GetAllStorageClaims()) > 0 ||
		!task.NUMAPlacement.IsEmpty() || task.GpuRequirement.IsFractionalRequest() ||
		task.GpuRequirement.GetDraGpusCount() > 0 || pod_info.IsKaiUtilityPod(task.Pod) {
		return scoreGroup{}, false
	}
	var buf [64]byte
	data := buf[:0]
	for _, q := range task.ResReqVector {
		data = binary.LittleEndian.AppendUint64(data, math.Float64bits(q))
	}
	return scoreGroup{task.GetSchedulingConstraintsSignature(), task.VectorMap, string(data), task.IsCPUOnlyRequest()}, true
}

func (c *nodeScoreCache) rowFor(task *pod_info.PodInfo, n int) *podScores {
	if c.shared != nil {
		if group, ok := groupForScore(task); ok {
			row := c.shared[group]
			if row == nil && !c.readOnly {
				row = &podScores{keys: make([]any, n), first: task.UID}
				c.shared[group] = row
			}
			if row != nil && row.first != task.UID {
				row.shared = true
			}
			return row
		}
	}
	row := c.pods[task.UID]
	if row == nil && !c.readOnly {
		row = &podScores{keys: make([]any, n)}
		c.pods[task.UID] = row
	}
	return row
}

// A candidate list can change membership and arrive in any order. Mark each
// candidate's current position, then walk the last sorted row once. The pointer
// check excludes nodes whose position was recorded in a previous call.
func (c *nodeScoreCache) partition(nodes []*node_info.NodeInfo, row *podScores) {
	c.misses = slices.Grow(c.misses[:0], len(nodes))[:len(nodes)]
	c.hits = c.hits[:0]
	for i, node := range nodes {
		c.misses[i] = nodeScore{node: node}
		if len(row.scores) > 0 {
			if state := c.nodes[node]; state != nil {
				state.index = i
			}
		}
	}
	for _, entry := range row.scores {
		state := entry.state
		i := state.index
		if i >= len(nodes) || c.misses[i].node != state.node || entry.version != state.scoreVersion {
			continue
		}
		c.hits = append(c.hits, entry)
		c.misses[i].node = nil
	}
	if len(c.hits) > 0 {
		c.misses = slices.DeleteFunc(c.misses, func(s nodeScore) bool { return s.node == nil })
	}
}

// Only the misses need sorting. Merge them with the still-ordered hits and
// replace the old row in place. The caller owns the returned slice.
func (c *nodeScoreCache) merge(row *podScores) []*node_info.NodeInfo {
	// In the first full attempt keep an existing shared row current for
	// later replicas, without admitting a row for each new pod.
	store := !c.readOnly || row.shared
	hits, misses := c.hits, c.misses
	size := len(hits) + len(misses)
	if size == 0 {
		if store {
			row.scores = row.scores[:0]
		}
		return nil
	}
	ordered := make([]*node_info.NodeInfo, size)
	if len(misses) == 0 {
		for i, hit := range hits {
			ordered[i] = hit.state.node
		}
		return ordered
	}
	if store {
		row.scores = slices.Grow(row.scores[:0], size)[:size]
	}
	for i := range ordered {
		if len(hits) > 0 && (len(misses) == 0 || compareNodeScores(hits[0].nodeScore(), misses[0]) <= 0) {
			ordered[i] = hits[0].state.node
			if store {
				row.scores[i] = hits[0]
			}
			hits = hits[1:]
			continue
		}
		next := misses[0]
		misses = misses[1:]
		ordered[i] = next.node
		if store {
			state := c.node(next.node)
			row.scores[i] = cachedScore{state: state, version: state.scoreVersion, score: next.score}
		}
	}
	return ordered
}

func (s cachedScore) nodeScore() nodeScore {
	return nodeScore{node: s.state.node, score: s.score}
}
