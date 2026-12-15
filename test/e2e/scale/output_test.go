// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteTestResultsRetainsFailures(t *testing.T) {
	previousDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previousDir); err != nil {
			t.Error(err)
		}
	})

	if err := writeTestResults("failed spec", false, map[string]string{"message": "failure reason"}); err != nil {
		t.Fatal(err)
	}
	if err := writeTestResults("later spec", true, nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Clean(outputFileName))
	if err != nil {
		t.Fatal(err)
	}
	var results SuiteResult
	if err := json.Unmarshal(data, &results); err != nil {
		t.Fatal(err)
	}
	if results.Status != "failure" || len(results.Tests) != 2 ||
		results.Tests[0].TestName != "failed spec" || results.Tests[0].Status != "failure" ||
		results.Tests[1].TestName != "later spec" || results.Tests[1].Status != "success" {
		t.Fatalf("unexpected results: %+v", results)
	}
	details, ok := results.Tests[0].Details.(map[string]interface{})
	if !ok || details["message"] != "failure reason" {
		t.Fatalf("failure details were not retained: %#v", results.Tests[0].Details)
	}
}
