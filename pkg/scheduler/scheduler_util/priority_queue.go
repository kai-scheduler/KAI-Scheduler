/*
Copyright 2017 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scheduler_util

import (
	"container/heap"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
)

const QueueCapacityInfinite = -1

type PriorityQueue struct {
	queue        priorityQueue
	maxQueueSize int
}

type priorityQueue struct {
	items    []interface{}
	lessFn   common_info.LessFn
	setIndex func(interface{}, int)
}

func NewPriorityQueue(lessFn common_info.LessFn, maxQueueSize int) *PriorityQueue {
	return NewPriorityQueueWithIndex(lessFn, maxQueueSize, nil)
}

func NewPriorityQueueWithIndex(lessFn common_info.LessFn, maxQueueSize int,
	setIndex func(interface{}, int)) *PriorityQueue {
	return &PriorityQueue{
		queue: priorityQueue{
			items:    make([]interface{}, 0),
			lessFn:   lessFn,
			setIndex: setIndex,
		},
		maxQueueSize: maxQueueSize,
	}
}

func (q *PriorityQueue) Push(it interface{}) {
	heap.Push(&q.queue, it)
	if q.maxQueueSize != QueueCapacityInfinite && q.queue.Len() > q.maxQueueSize {
		heap.Remove(&q.queue, q.maxQueueSize)
	}
}

func (q *PriorityQueue) Pop() interface{} {
	if q.Len() == 0 {
		return nil
	}

	return heap.Pop(&q.queue)
}

func (q *PriorityQueue) Peek() interface{} {
	if q.Len() == 0 {
		return nil
	}

	return q.queue.Peek()
}

func (q *PriorityQueue) Fix(index int) {
	heap.Fix(&q.queue, index)
}

func (q *PriorityQueue) Init() {
	heap.Init(&q.queue)
}

func (q *PriorityQueue) Empty() bool {
	return q.queue.Len() == 0
}

func (q *PriorityQueue) Len() int {
	return q.queue.Len()
}

func (pq *priorityQueue) Len() int { return len(pq.items) }

func (pq *priorityQueue) Less(i, j int) bool {
	if pq.lessFn == nil {
		return i < j
	}

	// We want Pop to give us the highest, not lowest, priority so we use greater than here.
	return pq.lessFn(pq.items[i], pq.items[j])
}

func (pq priorityQueue) Swap(i, j int) {
	pq.items[i], pq.items[j] = pq.items[j], pq.items[i]
	if pq.setIndex != nil {
		pq.setIndex(pq.items[i], i)
		pq.setIndex(pq.items[j], j)
	}
}

func (pq *priorityQueue) Push(x interface{}) {
	(*pq).items = append((*pq).items, x)
	if pq.setIndex != nil {
		pq.setIndex(x, len(pq.items)-1)
	}
}

func (pq *priorityQueue) Pop() interface{} {
	old := (*pq).items
	n := len(old)
	item := old[n-1]
	if pq.setIndex != nil {
		pq.setIndex(item, -1)
	}
	(*pq).items = old[0 : n-1]
	return item
}

func (pq *priorityQueue) Peek() interface{} {
	if pq.Len() == 0 {
		return nil
	}

	return pq.items[0]
}
