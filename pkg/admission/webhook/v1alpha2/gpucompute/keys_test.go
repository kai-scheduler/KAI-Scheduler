// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package gpucompute

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kai-scheduler/api/constants"
)

func TestKeys(t *testing.T) {
	key := func(suffix string) string { return constants.NvFractionsAnnotationPrefix + "c" + suffix }

	for _, suffix := range []string{
		constants.GpuComputeRequestSuffix, constants.GpuComputeLimitSuffix, constants.GpuComputeShareableSuffix,
	} {
		assert.True(t, IsRequestKey(key(suffix)), suffix)
		assert.False(t, IsModeKey(key(suffix)), suffix)
	}
	for _, suffix := range []string{
		constants.GpuComputeSharingModeSuffix, constants.GpuComputeAppliedSuffix, ".gpu-memory.request",
	} {
		assert.False(t, IsRequestKey(key(suffix)), suffix)
	}
	assert.True(t, IsModeKey(key(constants.GpuComputeSharingModeSuffix)))
	assert.False(t, IsRequestKey("example.com/c"+constants.GpuComputeRequestSuffix))
	assert.False(t, IsModeKey("example.com/c"+constants.GpuComputeSharingModeSuffix))
}
