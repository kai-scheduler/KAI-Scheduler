// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package feature_flags

import (
	"testing"

	"github.com/spf13/pflag"

	"github.com/kai-scheduler/KAI-scheduler/cmd/scheduler/app/options"
)

func TestConsolidationLimitUsesRegisteredSchedulerFlag(t *testing.T) {
	flags := pflag.NewFlagSet("scheduler", pflag.ContinueOnError)
	opts := options.NewServerOption()
	opts.AddFlags(flags)
	if err := flags.Set(maxConsolidationPreempteesArg, "4000"); err != nil {
		t.Fatal(err)
	}
	if opts.MaxNumberConsolidationPreemptees != 4000 {
		t.Fatalf("expected 4000 consolidation preemptees, got %d", opts.MaxNumberConsolidationPreemptees)
	}
}
