// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scheduler_util

// CopyItemsFrom copies the heap layout without comparisons or reinitialization.
// The destination retains its comparator and capacity limit. Both comparators
// must define the same effective ordering after mapping the source items.
func (q *PriorityQueue) CopyItemsFrom(source *PriorityQueue, mapper func(interface{}) interface{}) {
	items := make([]interface{}, len(source.queue.items))
	for index, item := range source.queue.items {
		if mapper != nil {
			item = mapper(item)
		}
		items[index] = item
	}
	q.queue.items = items
}
