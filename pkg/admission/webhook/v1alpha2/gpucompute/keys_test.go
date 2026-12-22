// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package gpucompute

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kai-scheduler/api/constants"
)

func TestIsComputeKey(t *testing.T) {
	key := func(suffix string) string { return constants.NvFractionsAnnotationPrefix + "c" + suffix }

	for _, suffix := range []string{
		constants.GpuComputeRequestSuffix, constants.GpuComputeLimitSuffix, constants.GpuComputeShareableSuffix,
	} {
		assert.True(t, IsComputeKey(key(suffix)), suffix)
	}
	for _, suffix := range []string{constants.GpuComputeSharingModeSuffix, ".gpu-memory.request"} {
		assert.False(t, IsComputeKey(key(suffix)), suffix)
	}
	assert.False(t, IsComputeKey("example.com/c"+constants.GpuComputeRequestSuffix))
}
