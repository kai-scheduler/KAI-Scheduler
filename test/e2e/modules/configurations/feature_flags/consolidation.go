// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package feature_flags

import (
	"context"
	"strconv"

	"github.com/onsi/ginkgo/v2"

	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/configurations"
	testContext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
)

const (
	defaultShardName              = "default"
	maxConsolidationPreempteesArg = "max-consolidation-preemptees"
)

func SetMaxConsolidationPreemptees(
	ctx context.Context, testCtx *testContext.TestContext, maxConsolidationPreemptees int,
) error {
	return patchShard(
		ctx, testCtx, defaultShardName,
		func(shard *kaiv1.SchedulingShard) {
			if shard.Spec.Args == nil {
				shard.Spec.Args = map[string]string{}
			}

			// The scale runner disables consolidation for the other workloads.
			// Restore its original value even if this spec fails.
			var previous *string
			if value, found := shard.Spec.Args[maxConsolidationPreempteesArg]; found {
				previous = &value
			}
			ginkgo.DeferCleanup(func(ctx context.Context) error {
				return configurations.SetShardArg(ctx, testCtx, defaultShardName, maxConsolidationPreempteesArg, previous)
			})
			shard.Spec.Args[maxConsolidationPreempteesArg] = strconv.Itoa(maxConsolidationPreemptees)
			shard.Status = kaiv1.SchedulingShardStatus{}
		},
	)
}
