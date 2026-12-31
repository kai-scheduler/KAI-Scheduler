// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package metricsdoc

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

const doc = "# Metrics\n\n" +
	"## Component Metrics\n\n" +
	"| Metric Name | Type | Labels | Description |\n" +
	"|-------------|------|--------|-------------|\n" +
	"| `first_metric` | Gauge | - | First |\n" +
	"| `second_metric` | Counter | queue | Second |\n\n" +
	"## Other Metrics\n\n" +
	"| Metric Name | Type | Labels | Description |\n" +
	"|-------------|------|--------|-------------|\n" +
	"| `other_metric` | Gauge | - | Other |\n"

// metricsSource returns a Go file that registers one promauto gauge per name.
func metricsSource(names ...string) string {
	source := "package metrics\n\nvar (\n"
	for i, name := range names {
		source += fmt.Sprintf("\tmetric%d = promauto.NewGauge(prometheus.GaugeOpts{Name: %q})\n", i, name)
	}
	return source + ")\n"
}

func TestCheck(t *testing.T) {
	tests := []struct {
		name    string
		source  string
		section string
		wantErr string
	}{
		{
			name:    "registered and documented metrics match",
			source:  metricsSource("first_metric", "second_metric"),
			section: "Component Metrics",
		},
		{
			name:    "registered metric missing from the doc",
			source:  metricsSource("first_metric", "second_metric", "third_metric"),
			section: "Component Metrics",
			wantErr: `metrics registered in metrics.go but missing from the "Component Metrics" section of METRICS.md: [third_metric]`,
		},
		{
			name:    "documented metric no longer registered",
			source:  metricsSource("first_metric"),
			section: "Component Metrics",
			wantErr: `metrics listed in the "Component Metrics" section of METRICS.md but not registered in metrics.go: [second_metric]`,
		},
		{
			name:    "only the given section is compared",
			source:  metricsSource("first_metric", "second_metric"),
			section: "Other Metrics",
			wantErr: "but not registered in metrics.go: [other_metric]",
		},
		{
			name:    "section not in the doc",
			source:  metricsSource("first_metric", "second_metric"),
			section: "Missing Metrics",
			wantErr: `section "Missing Metrics" not found in METRICS.md`,
		},
		{
			name:    "metric name that isn't a string literal",
			source:  "package metrics\n\nvar first = promauto.NewGauge(prometheus.GaugeOpts{Name: metricName})\n",
			section: "Component Metrics",
			wantErr: "metric name is not a string literal at metrics.go:3",
		},
		{
			name:    "no promauto metrics",
			source:  metricsSource(),
			section: "Component Metrics",
			wantErr: "no promauto metrics found in metrics.go",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			require.NoError(t, os.WriteFile("metrics.go", []byte(tt.source), 0o600))
			require.NoError(t, os.WriteFile("METRICS.md", []byte(doc), 0o600))

			err := Check("metrics.go", "METRICS.md", tt.section)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}
