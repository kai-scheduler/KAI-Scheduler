// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solver_comparison

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// scenarioCounts reads retained production instrumentation outside solver calls.
// Comparison fixtures and benchmarks must run serially because counters are global.
func scenarioCounts(tb testing.TB) map[string]float64 {
	tb.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(tb, err)
	totals := map[string]float64{"emitted": 0, "simulated": 0, "duplicate": 0, "validator_rejected": 0}
	for _, family := range families {
		if family.GetName() != "scenario_search_scenarios_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			var action, state string
			for _, label := range metric.GetLabel() {
				switch label.GetName() {
				case "action":
					action = label.GetValue()
				case "state":
					state = label.GetValue()
				}
			}
			if action == "reclaim" {
				if _, ok := totals[state]; ok {
					totals[state] += metric.GetCounter().GetValue()
				}
			}
		}
	}
	return totals
}

func scenarioDelta(before, after map[string]float64) map[string]float64 {
	for state := range after {
		after[state] -= before[state]
	}
	return after
}
