// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package utils

import "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"

// PeekNextJob performs the same pending reorder as PopNextJob without consuming
// the leaf or changing victim history. A later pop retains the same order.
func (jo *JobsOrderByQueues) PeekNextJob() *podgroup_info.PodGroupInfo {
	if jo == nil || jo.IsEmpty() {
		return nil
	}
	leaf := jo.traverseToLeaf(jo.rootNodes)
	if leaf == nil {
		return nil
	}
	return leaf.children.Peek().(*podgroup_info.PodGroupInfo)
}
