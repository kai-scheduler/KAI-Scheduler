// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package version

import (
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestStartupMessage(t *testing.T) {
	useTestBuildInfo(t)

	got := StartupMessage("helm-hooks")
	want := "KAI build info: component=helm-hooks version=\"v1.2.3 test\" git_commit=\"abc123\" go_version=\"" + runtime.Version() + "\""
	if got != want {
		t.Fatalf("StartupMessage() = %q, want %q", got, want)
	}
}

func TestVersionOutput(t *testing.T) {
	useTestBuildInfo(t)

	want := []string{
		"Go Version: " + runtime.Version(),
		"Go OS/Arch: " + runtime.GOOS + "/" + runtime.GOARCH,
		"buildDate: " + buildDate,
		"gitCommit: abc123",
		"gitTreeState: " + gitTreeState,
		"gitVersion: v1.2.3 test",
	}
	if got := Info(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Info() = %q, want %q", got, want)
	}

	f, err := os.CreateTemp(t.TempDir(), "version")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	stdout := os.Stdout
	os.Stdout = f
	defer func() { os.Stdout = stdout }()
	PrintVersion()
	os.Stdout = stdout

	output, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Join(want, "\n") + "\n"; string(output) != want {
		t.Fatalf("PrintVersion() wrote %q, want %q", output, want)
	}
}

// These tests override the metadata normally supplied by the linker.
func useTestBuildInfo(t *testing.T) {
	t.Helper()
	oldVersion, oldCommit := gitVersion, gitCommit
	gitVersion, gitCommit = "v1.2.3 test", "abc123"
	t.Cleanup(func() { gitVersion, gitCommit = oldVersion, oldCommit })
}
