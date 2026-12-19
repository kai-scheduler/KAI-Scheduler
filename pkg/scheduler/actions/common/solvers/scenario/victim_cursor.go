// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scenario

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/allocprobe"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
)

// VictimCursor belongs to one filter. Earlier filters can reject a scenario
// before the others run, so each must advance independently.
type VictimCursor struct {
	base      *BaseScenario
	potential int
}

// Advance returns all victims on the first visit to a scenario. Recorded victims
// are fixed at construction and potential victims are only appended, even when a
// simulation rolls back. A new scenario starts a different accumulation.
func (c *VictimCursor) Advance(sn *ByNodeScenario) (recorded, potential []*pod_info.PodInfo, first bool) {
	allocprobe.Cursor.Add(1)
	tasks := sn.PotentialVictimsTasks()
	first = c.base != sn.BaseScenario
	if first {
		c.base = sn.BaseScenario
		c.potential = 0
		recorded = sn.RecordedVictimsTasks()
	}
	potential = tasks[c.potential:]
	c.potential = len(tasks)
	return recorded, potential, first
}
