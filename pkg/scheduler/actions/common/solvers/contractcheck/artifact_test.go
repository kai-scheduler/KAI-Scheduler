// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package contractcheck

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLayeredBaselineArtifactVersionAndFrozenBatches(t *testing.T) {
	p, out := layeredFixture()
	out = removeVictims(out, 1, 2)
	validate := func(Snapshot, Outcome) error { return nil }
	data, err := EncodeBaseline("layered fixture", p, out, validate)
	require.NoError(t, err)
	var artifact BaselineArtifact
	require.NoError(t, json.Unmarshal(data, &artifact))
	require.Equal(t, 2, artifact.Version)
	require.Equal(t, p.VictimBatches, artifact.Case.VictimBatches)
	candidate := func(Snapshot) (Outcome, error) { return out, nil }
	result, err := CompareBaseline(data, candidate, validate)
	require.NoError(t, err)
	require.Equal(t, []int{2, 1}, result.BaselineScore.DirectRanks)
	require.Equal(t, result.BaselineScore, result.CandidateScore)
	artifact.Version = 1
	legacy, err := json.Marshal(artifact)
	require.NoError(t, err)
	_, err = CompareBaseline(legacy, candidate, validate)
	require.ErrorContains(t, err, "unsupported baseline artifact version 1")
	artifact.Version = 2
	artifact.Case.VictimBatches = nil
	missing, err := json.Marshal(artifact)
	require.NoError(t, err)
	_, err = CompareBaseline(missing, candidate, validate)
	require.ErrorContains(t, err, "no frozen batch rank")
}
