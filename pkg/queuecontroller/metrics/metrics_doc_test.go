// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package metrics

import (
	"testing"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/metricsdoc"
)

func TestMetricsDocMatchesRegisteredMetrics(t *testing.T) {
	metricsdoc.RequireDocMatchesRegistered(t, "../../../docs/metrics/METRICS.md", "Queue Controller Metrics", ".")
}
