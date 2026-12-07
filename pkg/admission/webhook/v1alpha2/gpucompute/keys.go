// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package gpucompute

import (
	"strings"

	"github.com/kai-scheduler/api/constants"
)

// IsRequestKey reports whether the annotation is a per-container compute request key
// (.gpu-compute.request, .limit or .shareable). The mode and the applied keys are not request keys.
func IsRequestKey(key string) bool {
	if !strings.HasPrefix(key, constants.NvFractionsAnnotationPrefix) {
		return false
	}
	return strings.HasSuffix(key, constants.GpuComputeRequestSuffix) ||
		strings.HasSuffix(key, constants.GpuComputeLimitSuffix) ||
		strings.HasSuffix(key, constants.GpuComputeShareableSuffix)
}

// IsModeKey reports whether the annotation is a per-container compute sharing mode key.
func IsModeKey(key string) bool {
	return strings.HasPrefix(key, constants.NvFractionsAnnotationPrefix) &&
		strings.HasSuffix(key, constants.GpuComputeSharingModeSuffix)
}
