// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package contractcheck

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFreezeVictimBatchesPreservesDistinctSameJobRemovals(t *testing.T) {
	problem, _ := comparisonFixture()
	problem.Initial.Tasks[2].JobUID = "a"
	problem.Initial.Tasks[2].Running = false // Existing reservations are victims too.
	problem.VictimBatches = []VictimBatch{{JobUID: "a", TaskUIDs: []string{"0"}}, {JobUID: "a", TaskUIDs: []string{"1"}}}
	reference, err := Freeze(problem)
	require.NoError(t, err)
	want := clone(problem.VictimBatches)
	problem.VictimBatches[0].TaskUIDs[0] = "changed"
	problem.VictimBatches[1].JobUID = "changed"
	require.Equal(t, want, reference.Case().VictimBatches)
	exported := reference.Case()
	exported.VictimBatches[0].TaskUIDs[0] = "changed again"
	require.Equal(t, want, reference.Case().VictimBatches)
}

func TestFreezeRejectsInvalidVictimBatches(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*ComparisonCase)
	}{
		{"empty job", func(p *ComparisonCase) { p.VictimBatches[0].JobUID = "" }},
		{"root job", func(p *ComparisonCase) { p.VictimBatches[0].JobUID = p.PendingJobUID }},
		{"empty batch", func(p *ComparisonCase) { p.VictimBatches[0].TaskUIDs = nil }},
		{"empty task", func(p *ComparisonCase) { p.VictimBatches[0].TaskUIDs[0] = "" }},
		{"unknown task", func(p *ComparisonCase) { p.VictimBatches[0].TaskUIDs[0] = "missing" }},
		{"wrong job", func(p *ComparisonCase) { p.VictimBatches[0].JobUID = "b" }},
		{"inactive task", func(p *ComparisonCase) { p.Initial.Tasks[1].Active = false }},
		{"unplaced task", func(p *ComparisonCase) {
			p.Initial.Tasks[1].Location = Location{}
			p.Initial.Tasks[1].Running = false
			p.Initial.Tasks[1].Active = false
		}},
		{"duplicate within batch", func(p *ComparisonCase) { p.VictimBatches[0].TaskUIDs = []string{"0", "0"} }},
		{"duplicate across batches", func(p *ComparisonCase) { p.VictimBatches = append(p.VictimBatches, p.VictimBatches[0]) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			problem, _ := comparisonFixture()
			problem.VictimBatches = []VictimBatch{{JobUID: "a", TaskUIDs: []string{"0"}}}
			test.change(&problem)
			_, err := Freeze(problem)
			require.ErrorContains(t, err, "invalid victim batch")
		})
	}
	problem, _ := comparisonFixture()
	_, err := Freeze(problem)
	require.NoError(t, err, "legacy cases may omit frozen batches")
}
