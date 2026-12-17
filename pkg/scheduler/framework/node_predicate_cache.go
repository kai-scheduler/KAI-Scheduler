// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
)

type predicateKey struct {
	pod    common_info.PodID
	node   *node_info.NodeInfo
	plugin string
}

type predicateResult struct {
	version uint64
	err     error
}

// CachedNodePredicate reuses a plugin's node-local checks during a solve. The
// callback must be pure and depend only on the pod and the candidate node.
// Keep checks of other nodes, queue usage and device reservations outside it.
func (ssn *Session) CachedNodePredicate(plugin string, task *pod_info.PodInfo, node *node_info.NodeInfo, check func() error) error {
	c := ssn.nodeScoreCache
	if c == nil || task.UID == "" || task.IsSharedGPURequest() || usesDRA(task) || len(task.ResourceClaimInfo) > 0 {
		return check()
	}
	key := predicateKey{pod: task.UID, node: node, plugin: plugin}
	state := c.nodes[node]
	if state != nil {
		if result, ok := c.predicates[key]; ok && result.version == state.version {
			return result.err
		}
	}
	err := check()
	// Cache ordinary, reproducible fit failures. Retry unexpected plugin errors.
	if _, rejected := err.(*common_info.TasksFitError); c.readOnly || (err != nil && !rejected) {
		return err
	}
	if c.predicates == nil {
		c.predicates = make(map[predicateKey]predicateResult)
	}
	c.predicates[key] = predicateResult{version: c.node(node).version, err: err}
	return err
}
