// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package contractcheck

import (
	"encoding/json"
	"fmt"
)

// BaselineArtifact persists the common input and explicit final baseline effects.
// Source should identify the code revision, workload and configuration. Specialized
// policy validation must still be supplied when replaying the artifact.
type BaselineArtifact struct {
	Version  int
	Source   string
	Case     ComparisonCase
	Baseline Outcome
}

func EncodeBaseline(source string, problem ComparisonCase, baseline Outcome, validate Validator) ([]byte, error) {
	if _, err := RunPaired(problem, func(Snapshot) (Outcome, error) { return baseline, nil }, func(Snapshot) (Outcome, error) { return baseline, nil }, validate); err != nil {
		return nil, err
	}
	return json.MarshalIndent(BaselineArtifact{Version: 1, Source: source, Case: problem, Baseline: baseline}, "", "  ")
}

func CompareBaseline(data []byte, candidate Runner, validate Validator) (Comparison, error) {
	var artifact BaselineArtifact
	if err := json.Unmarshal(data, &artifact); err != nil {
		return Comparison{}, err
	}
	if artifact.Version != 1 {
		return Comparison{}, fmt.Errorf("unsupported baseline artifact version %d", artifact.Version)
	}
	return RunPaired(artifact.Case, func(Snapshot) (Outcome, error) { return artifact.Baseline, nil }, candidate, validate)
}
