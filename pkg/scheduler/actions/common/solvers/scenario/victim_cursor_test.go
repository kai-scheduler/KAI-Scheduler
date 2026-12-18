// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scenario

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
)

func TestVictimCursorsAdvanceIndependently(t *testing.T) {
	a, b, c := &pod_info.PodInfo{UID: "a"}, &pod_info.PodInfo{UID: "b"}, &pod_info.PodInfo{UID: "c"}
	sn := &ByNodeScenario{BaseScenario: &BaseScenario{
		recordedVictimsTasks:  []*pod_info.PodInfo{a},
		potentialVictimsTasks: []*pod_info.PodInfo{b},
	}}
	var early, late VictimCursor
	recorded, potential, first := early.Advance(sn)
	require.True(t, first)
	require.Equal(t, []*pod_info.PodInfo{a}, recorded)
	require.Equal(t, []*pod_info.PodInfo{b}, potential)

	sn.potentialVictimsTasks = append(sn.potentialVictimsTasks, c)
	recorded, potential, first = early.Advance(sn)
	require.False(t, first)
	require.Empty(t, recorded)
	require.Equal(t, []*pod_info.PodInfo{c}, potential)
	recorded, potential, first = late.Advance(sn)
	require.True(t, first)
	require.Equal(t, []*pod_info.PodInfo{a}, recorded)
	require.Equal(t, []*pod_info.PodInfo{b, c}, potential)
	recorded, potential, _ = early.Advance(sn)
	require.Empty(t, recorded)
	require.Empty(t, potential)
}
