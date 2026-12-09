// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package metrics

import (
	"testing"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/metricsdoc"
	"github.com/stretchr/testify/require"
)

// TestMetricsDocMatchesRegisteredMetrics keeps the "Queue Controller Metrics"
// section of docs/metrics/METRICS.md in sync with the metrics registered in
// metrics.go.
func TestMetricsDocMatchesRegisteredMetrics(t *testing.T) {
	require.NoError(t, metricsdoc.Check("metrics.go", "../../../docs/metrics/METRICS.md", "Queue Controller Metrics"))
}
