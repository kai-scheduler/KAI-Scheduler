// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package contractcheck

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func layeredFixture() (ComparisonCase, Outcome) {
	p, out := comparisonFixture()
	for i := 1; i <= 4; i++ {
		p.Initial.Tasks[i].Location.Node = "root"
		out.Final.Tasks[i].Location.Node = "root"
		p.VictimBatches = append(p.VictimBatches, VictimBatch{JobUID: p.Initial.Tasks[i].JobUID, TaskUIDs: []string{p.Initial.Tasks[i].UID}})
	}
	out.Final.Tasks[0].Location.Node = "root"
	return p, out
}

func layeredScore(t *testing.T, p ComparisonCase, out Outcome) Score {
	t.Helper()
	ref, err := Freeze(p)
	require.NoError(t, err)
	score, err := ref.Validate(out)
	require.NoError(t, err)
	return score
}

func TestDirectBatchRanksProtectLaterBatchesFirst(t *testing.T) {
	p, out := layeredFixture()
	a := layeredScore(t, p, removeVictims(out, 1, 2))
	b := layeredScore(t, p, removeVictims(out, 0, 3))
	require.Equal(t, []int{2, 1}, a.DirectRanks)
	require.Equal(t, []int{3, 0}, b.DirectRanks)
	require.Negative(t, a.Compare(b))
	require.Positive(t, b.Compare(a))
	require.Zero(t, a.DisruptedJobs)
	require.Zero(t, a.PodEvictions)
	require.Negative(t, (Score{DirectRanks: []int{2}}).Compare(a), "shorter proper prefix wins")
	require.Negative(t, (Score{}).Compare(Score{DirectRanks: []int{0}}))
}

func TestDirectPolicyDominatesEverySecondaryCriterion(t *testing.T) {
	for _, secondary := range []Score{
		{DisruptedJobs: 1000}, {PodEvictions: 1000}, {Relocations: 1000}, {DescendingRanks: []int{1000}},
	} {
		secondary.DirectRanks = []int{1}
		require.Negative(t, secondary.Compare(Score{DirectRanks: []int{2}}))
	}
	p, out := layeredFixture()
	earlier := removeVictims(out, 0, 4, 5, 6, 7, 8)
	require.Negative(t, layeredScore(t, p, earlier).Compare(layeredScore(t, p, removeVictims(out, 1))))
}

func TestSameJobSurplusAndCoreKeepDifferentPrimaryRanks(t *testing.T) {
	p, out := layeredFixture()
	p.Initial.Tasks[2].JobUID = "a"
	out.Final.Tasks[2].JobUID = "a"
	p.VictimBatches[1].JobUID = "a"
	require.Negative(t, layeredScore(t, p, removeVictims(out, 0)).Compare(layeredScore(t, p, removeVictims(out, 1))))
	p.VictimBatches = []VictimBatch{{JobUID: "a", TaskUIDs: []string{"0", "1"}}}
	score := layeredScore(t, p, removeVictims(out, 0, 1))
	require.Equal(t, []int{0}, score.DirectRanks, "multiple affected members count their batch once")
}

func TestNodeRuleCountsRecursiveDependenciesAndDisconnectedCollateral(t *testing.T) {
	p, out := layeredFixture()
	// Root -> a -> e -> f. Job a also has an off-root atomic companion.
	p.Initial.Tasks[5].Location.Node = "middle"
	out.Final.Tasks[5].Location.Node = "middle"
	p.Initial.Tasks[6].Location.Node = "last"
	out.Final.Tasks[6].Location.Node = "last"
	p.Initial.Tasks[7].JobUID = "a"
	out.Final.Tasks[7].JobUID = "a"
	out = removeVictims(out, 0, 4, 5, 6, 7)
	out.Final.Tasks[1].Location = Location{Node: "middle"}
	out.Final.Tasks[5].Location = Location{Node: "last"}
	// Off-root a companion returns to the root node, closing a cycle. Original
	// source node decides directness, so it remains a secondary effect.
	out.Final.Tasks[7].Location = Location{Node: "root"}
	score := layeredScore(t, p, out)
	require.Equal(t, []int{0}, score.DirectRanks)
	require.Equal(t, 4, score.DisruptedJobs)
	require.Equal(t, 4, score.PodEvictions)
	require.Equal(t, 2, score.Relocations)
	require.Equal(t, []int{7, 5, 4, 0}, score.DescendingRanks)
}

func TestDirectActualEffectsIncludeReservationAndSameNodeChanges(t *testing.T) {
	for _, kind := range []string{"device", "numa", "reservation"} {
		t.Run(kind, func(t *testing.T) {
			p, out := layeredFixture()
			if kind == "reservation" {
				p.Initial.Tasks[1].Running = false
				out.Final.Tasks[1].Running = false
				out.Final.Tasks[1].Location.Node = "other"
			} else {
				out.Evicted = []string{"0"}
				out.Final.Tasks[1].Running = false
				if kind == "device" {
					out.Final.Tasks[1].Location.Devices = []string{"gpu1"}
				} else {
					out.Final.Tasks[1].Location.NUMA = []string{"numa1"}
				}
			}
			score := layeredScore(t, p, out)
			require.Equal(t, Score{DirectRanks: []int{0}}, score)
		})
	}
	p, out := layeredFixture()
	require.Equal(t, Score{}, layeredScore(t, p, out), "fully restored speculative effects disappear")
	out.Evicted = []string{"0"}
	ref, err := Freeze(p)
	require.NoError(t, err)
	_, err = ref.Validate(out)
	require.ErrorContains(t, err, "fully undone")
}

func TestSelectedRootNodesTakePrecedenceOverIndirectReachability(t *testing.T) {
	p, out := layeredFixture()
	p.Initial.Tasks = append(p.Initial.Tasks, TaskState{UID: "q", JobUID: p.PendingJobUID})
	out.Final.Tasks = append(out.Final.Tasks, TaskState{UID: "q", JobUID: p.PendingJobUID, Active: true, Location: Location{Node: "second-root"}})
	p.RequiredTasks = append(p.RequiredTasks, "q")
	p.Initial.Tasks[2].Location.Node = "second-root"
	out.Final.Tasks[2].Location.Node = "second-root"
	out = removeVictims(out, 0, 1)
	// a now consumes b's original node; b is also adjacent to selected root q.
	out.Final.Tasks[1].Location = Location{Node: "second-root"}
	score := layeredScore(t, p, out)
	require.Equal(t, Score{DirectRanks: []int{1, 0}}, score)
}

func TestDirectEffectsRequireBatchRanksAndResizeUsesExistingRootNode(t *testing.T) {
	p, out := layeredFixture()
	p.VictimBatches = nil
	ref, err := Freeze(p)
	require.NoError(t, err)
	_, err = ref.Validate(removeVictims(out, 0))
	require.ErrorContains(t, err, "no frozen batch rank")
	p, out = layeredFixture()
	p.Mode = Resize
	p.ResizeTask = "p"
	p.RequiredTasks = nil
	p.Initial.Tasks[0] = out.Final.Tasks[0]
	out.GrowthReady = true
	score := layeredScore(t, p, removeVictims(out, 0))
	require.Equal(t, []int{0}, score.DirectRanks)
}
