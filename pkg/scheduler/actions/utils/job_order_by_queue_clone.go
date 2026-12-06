// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package utils

import "slices"

// Clone preserves the exact heap layout and victim history while isolating all
// mutable queue bookkeeping. Jobs, queue information and the session stay shared.
func (jo *JobsOrderByQueues) Clone() *JobsOrderByQueues {
	if jo == nil {
		return nil
	}
	clone := NewJobsOrderByQueues(jo.ssn, jo.options)
	nodes := make(map[*queueNode]*queueNode, len(jo.queueNodes))
	var cloneNode func(*queueNode) *queueNode
	cloneNode = func(source *queueNode) *queueNode {
		if source == nil {
			return nil
		}
		if node := nodes[source]; node != nil {
			return node
		}
		var node *queueNode
		if source.isLeaf {
			node = clone.createLeafNode(source.queue)
		} else {
			node = clone.createNonLeafNode(source.queue)
		}
		nodes[source] = node
		node.needsReorder = source.needsReorder
		node.parent = cloneNode(source.parent)
		if source.isLeaf {
			node.children.CopyItemsFrom(source.children, nil)
		} else {
			node.children.CopyItemsFrom(source.children, func(item interface{}) interface{} {
				return cloneNode(item.(*queueNode))
			})
		}
		return node
	}
	for uid, source := range jo.queueNodes {
		clone.queueNodes[uid] = cloneNode(source)
	}
	if jo.rootNodes != nil {
		clone.ensureRootNodesInitialized()
		clone.rootNodes.CopyItemsFrom(jo.rootNodes, func(item interface{}) interface{} {
			return cloneNode(item.(*queueNode))
		})
	}
	for uid, jobs := range jo.poppedJobsByQueue {
		clone.poppedJobsByQueue[uid] = slices.Clone(jobs)
	}
	return &clone
}
