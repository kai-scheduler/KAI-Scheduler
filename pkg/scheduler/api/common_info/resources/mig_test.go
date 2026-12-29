// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package resources

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	nonExistingResourceName = "nvidia.com/mig-1g.5gb111"
	migResourcePrefix       = "nvidia.com/mig-"
)

func TestExtractGpuAndMemoryFromMigDeviceName(t *testing.T) {
	gpu, memory, err := ExtractGpuAndMemoryFromMigResourceName(fmt.Sprintf("%s%s", migResourcePrefix, "1g.5gb"))
	assert.Equal(t, 1, gpu)
	assert.Equal(t, 5, memory)
	assert.Nil(t, err)
}

func TestExtractGpuAndMemoryFromMigDeviceNameError(t *testing.T) {
	gpu, memory, err := ExtractGpuAndMemoryFromMigResourceName(nonExistingResourceName)
	assert.NotNil(t, err)
	assert.Equal(t, fmt.Sprintf("failed to extract gpu/memory from %s", nonExistingResourceName), err.Error())
	assert.Equal(t, -1, gpu)
	assert.Equal(t, -1, memory)
}

func TestExtractGpuAndMemoryFromMigDeviceNameWithAttributes(t *testing.T) {
	for _, profile := range []string{"2g.48gb.me", "2g.48gb.me.all", "2g.48gb.gfx", "2g.48gb-me"} {
		gpu, memory, err := ExtractGpuAndMemoryFromMigResourceName(migResourcePrefix + profile)
		assert.Nil(t, err, profile)
		assert.Equal(t, 2, gpu, profile)
		assert.Equal(t, 48, memory, profile)
	}
}

func TestExtractGpuAndMemoryFromMigDeviceNameUnknownAttribute(t *testing.T) {
	_, _, err := ExtractGpuAndMemoryFromMigResourceName(migResourcePrefix + "2g.48gb.foo")
	assert.NotNil(t, err)
}

func TestExtractGpuAndMemoryFromMigDeviceNameDoesNotRecompilePattern(t *testing.T) {
	allocs := testing.AllocsPerRun(100, func() {
		_, _, _ = ExtractGpuAndMemoryFromMigResourceName(migResourcePrefix + "1g.5gb")
	})
	assert.Less(t, allocs, 10.0)
}
