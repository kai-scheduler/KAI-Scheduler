// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scheduler_util

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPriorityQueueCopyItemsFromPreservesLayoutWithoutComparisons(t *testing.T) {
	less := func(l, r interface{}) bool { return l.(int) < r.(int) }
	source := NewPriorityQueue(less, QueueCapacityInfinite)
	for _, value := range []int{4, 1, 3, 2} {
		source.Push(value)
	}
	comparisons := 0
	clone := NewPriorityQueue(func(l, r interface{}) bool {
		comparisons++
		return less(l, r)
	}, 4)
	clone.CopyItemsFrom(source, func(item interface{}) interface{} { return item.(int) + 10 })
	require.Zero(t, comparisons)
	require.Equal(t, 4, clone.maxQueueSize)
	for index, item := range source.queue.items {
		require.Equal(t, item.(int)+10, clone.queue.items[index])
	}
	require.Equal(t, 11, clone.Pop())
	require.Equal(t, 1, source.Pop())
	clone.Push(10)
	require.Equal(t, 2, source.Peek())
	require.Greater(t, comparisons, 0)
}
