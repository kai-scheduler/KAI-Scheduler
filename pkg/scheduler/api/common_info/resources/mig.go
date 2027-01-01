// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package resources

import (
	"fmt"
	"regexp"
	"strconv"
)

var migResourceNameRegexp = regexp.MustCompile(`^nvidia.com/mig-(\d+)g\.(\d+)gb(?:\.me|\.me\.all|\.gfx|-me)?$`)

// ExtractGpuAndMemoryFromMigResourceName Returns memory in GB.
// Profiles with attributes are advertised by the NVIDIA device plugin with "+" replaced by "."
// (e.g. mig-1g.24gb+me -> nvidia.com/mig-1g.24gb.me), and profiles without media extensions
// carry a "-me" suffix. They use the same GPU slices and memory as the plain profile.
func ExtractGpuAndMemoryFromMigResourceName(migResourceName string) (int, int, error) {
	matches := migResourceNameRegexp.FindStringSubmatch(migResourceName)
	if len(matches) < 3 {
		return -1, -1, fmt.Errorf("failed to extract gpu/memory from %v", migResourceName)
	}

	gpu, err := strconv.Atoi(matches[1])
	if err != nil {
		return -1, -1, fmt.Errorf("failed parsing %v to integer", matches[2])
	}
	mem, err := strconv.Atoi(matches[2])
	if err != nil {
		return -1, -1, fmt.Errorf("failed parsing %v to integer", matches[2])
	}

	return gpu, mem, nil
}
