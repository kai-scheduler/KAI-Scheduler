// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package gpucompute

import (
	"strings"

	"github.com/kai-scheduler/api/constants"
)

// IsComputeKey reports whether the annotation is a per-container compute key (.gpu-compute.request, .limit or
// .shareable). The sharing mode key is not a compute key.
func IsComputeKey(key string) bool {
	if !strings.HasPrefix(key, constants.NvFractionsAnnotationPrefix) {
		return false
	}
	return strings.HasSuffix(key, constants.GpuComputeRequestSuffix) ||
		strings.HasSuffix(key, constants.GpuComputeLimitSuffix) ||
		strings.HasSuffix(key, constants.GpuComputeShareableSuffix)
}
