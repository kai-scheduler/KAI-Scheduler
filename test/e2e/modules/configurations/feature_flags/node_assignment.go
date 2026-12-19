// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package feature_flags

import (
	"context"

	testContext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const nodeAssignmentPluginName = "nodeassignment"

// EnableNodeAssignment turns on the alpha nodeassignment plugin on the default shard with the given arguments.
// The plugin is not in the default plugin list, so the shard has to list it.
func EnableNodeAssignment(ctx context.Context, testCtx *testContext.TestContext, arguments map[string]string) error {
	return patchShard(
		ctx, testCtx, defaultShardName,
		func(shard *kaiv1.SchedulingShard) {
			if shard.Spec.Plugins == nil {
				shard.Spec.Plugins = map[string]kaiv1.PluginConfig{}
			}
			shard.Spec.Plugins[nodeAssignmentPluginName] = kaiv1.PluginConfig{
				Enabled:   ptr.To(true),
				Arguments: arguments,
			}
			shard.Status = kaiv1.SchedulingShardStatus{}
		},
	)
}

// DisableNodeAssignment removes the nodeassignment override from the default shard.
// It goes through patchShard so the next spec runs on a scheduler restarted with the plugin off.
func DisableNodeAssignment(ctx context.Context, testCtx *testContext.TestContext) error {
	shard := &kaiv1.SchedulingShard{}
	if err := testCtx.ControllerClient.Get(ctx, client.ObjectKey{Name: defaultShardName}, shard); err != nil {
		return err
	}
	if _, found := shard.Spec.Plugins[nodeAssignmentPluginName]; !found {
		return nil
	}
	return patchShard(
		ctx, testCtx, defaultShardName,
		func(shard *kaiv1.SchedulingShard) {
			delete(shard.Spec.Plugins, nodeAssignmentPluginName)
			shard.Status = kaiv1.SchedulingShardStatus{}
		},
	)
}
