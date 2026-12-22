// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package feature_flags

import (
	"context"

	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/configurations"
	testContext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/testconfig"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/wait"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	nodeAffinityPluginName = "nodeaffinity"
	// Same priority as the default plugin list in kai-scheduler/api.
	nodeAffinityPriority = 1350
)

// EnableNodeAffinity turns on preferred node-affinity scoring on the default shard.
// Pods without preferred terms skip the plugin.
func EnableNodeAffinity(ctx context.Context, testCtx *testContext.TestContext) error {
	return patchShard(
		ctx, testCtx, defaultShardName,
		func(shard *kaiv1.SchedulingShard) {
			if shard.Spec.Plugins == nil {
				shard.Spec.Plugins = map[string]kaiv1.PluginConfig{}
			}
			shard.Spec.Plugins[nodeAffinityPluginName] = kaiv1.PluginConfig{
				Enabled:  ptr.To(true),
				Priority: ptr.To(nodeAffinityPriority),
			}
			shard.Status = kaiv1.SchedulingShardStatus{}
		},
	)
}

// DisableNodeAffinity removes the nodeaffinity override from the default shard and waits for the
// scheduler deployment to roll, the same way SetPlacementStrategy applies a shard change.
func DisableNodeAffinity(ctx context.Context, testCtx *testContext.TestContext) error {
	shard := &kaiv1.SchedulingShard{}
	if err := testCtx.ControllerClient.Get(ctx, client.ObjectKey{Name: defaultShardName}, shard); err != nil {
		return err
	}
	if _, found := shard.Spec.Plugins[nodeAffinityPluginName]; !found {
		return nil
	}

	if err := configurations.PatchSchedulingShard(
		ctx, testCtx, defaultShardName,
		func(shard *kaiv1.SchedulingShard) {
			delete(shard.Spec.Plugins, nodeAffinityPluginName)
		},
	); err != nil {
		return err
	}
	cfg := testconfig.GetConfig()
	wait.WaitForDeploymentPodsRunning(
		ctx, testCtx.ControllerClient, cfg.SchedulerDeploymentName, cfg.SystemPodsNamespace,
	)
	return nil
}
