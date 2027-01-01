// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scheduler_util

import (
	"reflect"
	"testing"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
)

func TestPriorityQueue_PushAndPop(t *testing.T) {
	type fields struct {
		lessFn       common_info.LessFn
		maxQueueSize int
	}
	type args struct {
		previouslyPushed []interface{}
		it               interface{}
	}
	type want struct {
		mostPrioritized interface{}
		queueLength     int
	}
	tests := []struct {
		name   string
		fields fields
		args   args
		want   want
	}{
		{
			name: "add item",
			fields: fields{
				lessFn: func(l interface{}, r interface{}) bool {
					lv := l.(int)
					rv := r.(int)
					return lv < rv
				},
				maxQueueSize: QueueCapacityInfinite,
			},
			args: args{
				previouslyPushed: []interface{}{2, 3},
				it:               interface{}(1),
			},
			want: want{
				mostPrioritized: 1,
				queueLength:     3,
			},
		},
		{
			name: "add less prioritized item",
			fields: fields{
				lessFn: func(l interface{}, r interface{}) bool {
					lv := l.(int)
					rv := r.(int)
					return lv < rv
				},
				maxQueueSize: QueueCapacityInfinite,
			},
			args: args{
				previouslyPushed: []interface{}{1, 3},
				it:               interface{}(2),
			},
			want: want{
				mostPrioritized: 1,
				queueLength:     3,
			},
		},
		{
			name: "add item - limited queue size",
			fields: fields{
				lessFn: func(l interface{}, r interface{}) bool {
					lv := l.(int)
					rv := r.(int)
					return lv < rv
				},
				maxQueueSize: 2,
			},
			args: args{
				previouslyPushed: []interface{}{2, 3, 4},
				it:               interface{}(1),
			},
			want: want{
				mostPrioritized: 1,
				queueLength:     2,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := NewPriorityQueue(tt.fields.lessFn, tt.fields.maxQueueSize)
			for _, queueFill := range tt.args.previouslyPushed {
				q.Push(queueFill)
			}
			q.Push(tt.args.it)

			if q.Len() != tt.want.queueLength {
				t.Errorf("got %v, want %v", q.Len(), tt.want.queueLength)
			}

			mostPrioritized := q.Pop()
			if !reflect.DeepEqual(mostPrioritized, tt.want.mostPrioritized) {
				t.Errorf("got %v, want %v", mostPrioritized, tt.want.mostPrioritized)
			}
		})
	}
}

func TestPriorityQueue_LimitedSizeKeepsMostPrioritized(t *testing.T) {
	ascending := func(l, r interface{}) bool { return l.(int) < r.(int) }
	tests := []struct {
		name             string
		lessFn           common_info.LessFn
		maxQueueSize     int
		pushed           []interface{}
		popThenPushAgain int
		want             []interface{}
	}{
		{
			name:         "lowest priority item is not in the last heap slot",
			lessFn:       ascending,
			maxQueueSize: 3,
			pushed:       []interface{}{1, 2, 10, 3},
			want:         []interface{}{1, 2, 3},
		},
		{
			name:         "descending order",
			lessFn:       ascending,
			maxQueueSize: 4,
			pushed:       []interface{}{8, 7, 6, 5, 4, 3, 2, 1},
			want:         []interface{}{1, 2, 3, 4},
		},
		{
			name:             "item popped and pushed again",
			lessFn:           ascending,
			maxQueueSize:     3,
			pushed:           []interface{}{5, 1, 4, 2, 3},
			popThenPushAgain: 6,
			want:             []interface{}{2, 3, 6},
		},
		{
			name:         "equal priorities",
			lessFn:       ascending,
			maxQueueSize: 3,
			pushed:       []interface{}{2, 2, 1, 2, 1},
			want:         []interface{}{1, 1, 2},
		},
		{
			name:         "limit of one",
			lessFn:       ascending,
			maxQueueSize: 1,
			pushed:       []interface{}{3, 1, 2},
			want:         []interface{}{1},
		},
		{
			name:         "limit of zero",
			lessFn:       ascending,
			maxQueueSize: 0,
			pushed:       []interface{}{2, 1},
			want:         nil,
		},
		{
			name:         "no order function keeps the first items",
			maxQueueSize: 2,
			pushed:       []interface{}{3, 1, 2},
			want:         []interface{}{3, 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := NewPriorityQueue(tt.lessFn, tt.maxQueueSize)
			for _, item := range tt.pushed {
				q.Push(item)
			}
			if tt.popThenPushAgain != 0 {
				q.Pop()
				q.Push(tt.popThenPushAgain)
			}

			var got []interface{}
			for !q.Empty() {
				got = append(got, q.Pop())
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPriorityQueue_Peek(t *testing.T) {
	type fields struct {
		lessFn       common_info.LessFn
		maxQueueSize int
	}
	type args struct {
		previouslyPushed []interface{}
	}
	type want struct {
		mostPrioritized interface{}
		queueLength     int
	}
	tests := []struct {
		name   string
		fields fields
		args   args
		want   want
	}{
		{
			name: "basic peek",
			fields: fields{
				lessFn: func(l interface{}, r interface{}) bool {
					lv := l.(int)
					rv := r.(int)
					return lv < rv
				},
				maxQueueSize: QueueCapacityInfinite,
			},
			args: args{
				previouslyPushed: []interface{}{2, 3},
			},
			want: want{
				mostPrioritized: 2,
				queueLength:     2,
			},
		},
		{
			name: "no items",
			fields: fields{
				lessFn: func(l interface{}, r interface{}) bool {
					lv := l.(int)
					rv := r.(int)
					return lv < rv
				},
				maxQueueSize: QueueCapacityInfinite,
			},
			args: args{
				previouslyPushed: []interface{}{},
			},
			want: want{
				mostPrioritized: nil,
				queueLength:     0,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := NewPriorityQueue(tt.fields.lessFn, tt.fields.maxQueueSize)
			for _, queueFill := range tt.args.previouslyPushed {
				q.Push(queueFill)
			}

			if q.Len() != tt.want.queueLength {
				t.Errorf("before peek, queue length got %v, want %v", q.Len(), tt.want.queueLength)
			}

			mostPrioritized := q.Peek()
			if !reflect.DeepEqual(mostPrioritized, tt.want.mostPrioritized) {
				t.Errorf("got %v, want %v", mostPrioritized, tt.want.mostPrioritized)
			}

			if q.Len() != tt.want.queueLength {
				t.Errorf("after peek, queue length got %v, want %v", q.Len(), tt.want.queueLength)
			}
		})
	}
}

func TestPriorityQueue_Fix(t *testing.T) {
	type item struct {
		Value int
	}
	type fields struct {
		lessFn       common_info.LessFn
		maxQueueSize int
	}
	type args struct {
		previouslyPushed []*item
		valueToFix       int
	}
	type want struct {
		mostPrioritized item
	}
	tests := []struct {
		name   string
		fields fields
		args   args
		want   want
	}{
		{
			name: "basic fix",
			fields: fields{
				lessFn: func(l interface{}, r interface{}) bool {
					lv := l.(*item)
					rv := r.(*item)
					return lv.Value < rv.Value
				},
				maxQueueSize: QueueCapacityInfinite,
			},
			args: args{
				previouslyPushed: []*item{{Value: 2}, {Value: 3}},
				valueToFix:       4,
			},
			want: want{
				mostPrioritized: item{Value: 3},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := NewPriorityQueue(tt.fields.lessFn, tt.fields.maxQueueSize)
			for _, queueFill := range tt.args.previouslyPushed {
				q.Push(queueFill)
			}

			firstMostPrioritized := q.Peek().(*item)
			firstMostPrioritized.Value = tt.args.valueToFix
			q.Fix(0)

			mostPrioritized := q.Peek().(*item)
			if !reflect.DeepEqual(*mostPrioritized, tt.want.mostPrioritized) {
				t.Errorf("got %v, want %v", *mostPrioritized, tt.want.mostPrioritized)
			}
		})
	}
}

func TestPriorityQueue_EmptyAndLen(t *testing.T) {
	type expected struct {
		empty bool
		len   int
	}
	tests := []struct {
		name     string
		setup    func(*PriorityQueue)
		expected expected
	}{
		{
			name:  "Empty queue",
			setup: func(q *PriorityQueue) {},
			expected: expected{
				empty: true,
				len:   0,
			},
		},
		{
			name: "Queue with one item",
			setup: func(q *PriorityQueue) {
				q.Push("test")
			},
			expected: expected{
				empty: false,
				len:   1,
			},
		},
		{
			name: "Queue with multiple items",
			setup: func(q *PriorityQueue) {
				q.Push("test1")
				q.Push("test2")
			},
			expected: expected{
				empty: false,
				len:   2,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lessFn := func(a, b interface{}) bool {
				return a.(string) < b.(string)
			}
			q := NewPriorityQueue(lessFn, QueueCapacityInfinite)

			tt.setup(q)

			if got := q.Empty(); got != tt.expected.empty {
				t.Errorf("PriorityQueue.Empty() = %v, want %v", got, tt.expected.empty)
			}
			if got := q.Len(); got != tt.expected.len {
				t.Errorf("PriorityQueue.Len() = %v, want %v", got, tt.expected.len)
			}
		})
	}
}
