// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package core

// OverlayCounts returns how many PodGroups and pods the overlay adds to the cluster state.
func OverlayCounts(e *Engine) (int, int) {
	e.overlay.mu.RLock()
	defer e.overlay.mu.RUnlock()
	return len(e.overlay.podGroups), len(e.overlay.pods)
}
