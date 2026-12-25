// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package resources

import (
	"fmt"
	"regexp"
	"strconv"
)

// migResourcePattern must stay the same as in the scheduler's ExtractGpuAndMemoryFromMigResourceName.
var migResourcePattern = regexp.MustCompile(`^nvidia.com/mig-(\d+)g\.(\d+)gb(?:\.me|\.me\.all|\.gfx|-me)?$`)

// migGpuSlices returns the GPU slice count encoded in a MIG resource name (e.g. 3 for
// "nvidia.com/mig-3g.20gb"). Both numeric fields must parse, matching the scheduler's MIG name parsing, so
// the queue webhook does not depend on scheduler packages.
func migGpuSlices(name string) (int, error) {
	matches := migResourcePattern.FindStringSubmatch(name)
	if len(matches) < 3 {
		return 0, fmt.Errorf("not a MIG resource name: %v", name)
	}
	slices, err := strconv.Atoi(matches[1])
	if err != nil {
		return 0, err
	}
	if _, err := strconv.Atoi(matches[2]); err != nil {
		return 0, err
	}
	return slices, nil
}
