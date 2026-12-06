// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package contractcheck

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func comparisonFixture() (ComparisonCase, Outcome) {
	p := ComparisonCase{PendingJobUID: "pending", Mode: Admission, RequiredTasks: []string{"p"}, VictimOrder: []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "a"}, Initial: Snapshot{Tasks: []TaskState{{UID: "p", JobUID: "pending"}}}}
	for i, job := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"} {
		p.Initial.Tasks = append(p.Initial.Tasks, TaskState{UID: fmt.Sprint(i), JobUID: job, Location: Location{Node: "n", Devices: []string{"gpu0"}, NUMA: []string{"numa0"}}, Running: true, Active: true})
	}
	out := Outcome{Solved: true, LiveStatement: true, PolicyAccepted: true, Final: clone(p.Initial)}
	out.Final.Tasks[0].Location.Node = "n2"
	out.Final.Tasks[0].Active = true
	return p, out
}

func removeVictims(out Outcome, ids ...int) Outcome {
	out = clone(out)
	for _, id := range ids {
		task := &out.Final.Tasks[id+1]
		task.Location = Location{}
		task.Running = false
		task.Active = false
		out.Evicted = append(out.Evicted, task.UID)
	}
	return out
}

func TestComparisonLexicographicPriorities(t *testing.T) {
	p, unchanged := comparisonFixture()
	ref, err := Freeze(p)
	require.NoError(t, err)
	cases := []struct {
		name          string
		better, worse Outcome
	}{
		{"fewer disrupted jobs", removeVictims(unchanged, 8), removeVictims(unchanged, 0, 1)},
		{"descending rank protects highest index", removeVictims(unchanged, 3, 5), removeVictims(unchanged, 1, 8)},
	}
	// Same job, two distinct running pods exercises the second criterion.
	p.Initial.Tasks[2].JobUID = "a"
	unchanged.Final.Tasks[2].JobUID = "a"
	sameJobRef, err := Freeze(p)
	require.NoError(t, err)
	lessEviction := removeVictims(unchanged, 0)
	moreEviction := removeVictims(unchanged, 0, 1)
	a, err := sameJobRef.Validate(lessEviction)
	require.NoError(t, err)
	b, err := sameJobRef.Validate(moreEviction)
	require.NoError(t, err)
	require.Equal(t, -1, a.Compare(b))
	require.Equal(t, 1, b.Compare(a))
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			a, err := ref.Validate(test.better)
			require.NoError(t, err)
			b, err := ref.Validate(test.worse)
			require.NoError(t, err)
			require.Equal(t, -1, a.Compare(b))
			require.Equal(t, 1, b.Compare(a))
		})
	}
	require.Equal(t, []int{8, 1}, func() []int {
		score, err := ref.Validate(removeVictims(cases[0].better, 1))
		require.NoError(t, err)
		return score.DescendingRanks
	}())
}

func TestComparisonRelocationAndCancellation(t *testing.T) {
	for _, kind := range []string{"node", "device", "numa"} {
		for _, running := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/running=%t", kind, running), func(t *testing.T) {
				p, out := comparisonFixture()
				p.Initial.Tasks[1].Running = running
				out.Final.Tasks[1].Running = running
				ref, err := Freeze(p)
				require.NoError(t, err)
				location := &out.Final.Tasks[1].Location
				switch kind {
				case "node":
					location.Node = "other"
				case "device":
					location.Devices = []string{"gpu1"}
				case "numa":
					location.NUMA = []string{"numa1"}
				}
				if running {
					out.Evicted = []string{"0"}
				}
				score, err := ref.Validate(out)
				require.NoError(t, err)
				require.Equal(t, 1, score.DisruptedJobs)
				require.Equal(t, 1, score.Relocations)
				require.Equal(t, []int{0}, score.DescendingRanks)
				if running {
					require.Equal(t, 1, score.PodEvictions)
					out.Evicted = nil
					_, err = ref.Validate(out)
					require.ErrorContains(t, err, "without actual eviction")
				} else {
					require.Zero(t, score.PodEvictions)
					out.Evicted = []string{"0"}
					_, err = ref.Validate(out)
					require.ErrorContains(t, err, "invalid actual eviction")
				}
			})
		}
	}
	p, out := comparisonFixture()
	ref, err := Freeze(p)
	require.NoError(t, err)
	score, err := ref.Validate(out)
	require.NoError(t, err)
	require.Zero(t, score.DisruptedJobs)
	out.Evicted = []string{"0"}
	_, err = ref.Validate(out)
	require.ErrorContains(t, err, "fully undone")
	// Equal job/eviction counters defer to relocated tasks, each counted once.
	relocated := removeVictims(out, 0)
	relocated.Evicted = []string{"0"}
	relocated.Final.Tasks[1] = clone(p.Initial.Tasks[1])
	relocated.Final.Tasks[1].Location.Node = "elsewhere"
	moved, err := ref.Validate(relocated)
	require.NoError(t, err)
	removed, err := ref.Validate(removeVictims(Outcome{Solved: true, LiveStatement: true, PolicyAccepted: true, Final: clone(out.Final)}, 0))
	require.NoError(t, err)
	require.Equal(t, -1, removed.Compare(moved))
	require.Equal(t, 1, moved.Compare(removed))
}

func TestPairedRunnerValidityCoverageAndIsolation(t *testing.T) {
	p, out := comparisonFixture()
	baseline := removeVictims(out, 0)
	accept := func(Snapshot, Outcome) error { return nil }
	run := func(out Outcome) Runner { return func(Snapshot) (Outcome, error) { return out, nil } }
	result, err := RunPaired(p, run(baseline), run(baseline), accept)
	require.NoError(t, err)
	require.True(t, result.CoverageRequired)
	_, err = RunPaired(p, run(baseline), run(removeVictims(out, 0, 1)), accept)
	require.ErrorContains(t, err, "lost successful baseline")
	unknown := Outcome{Final: clone(p.Initial)}
	_, err = RunPaired(p, run(baseline), run(unknown), accept)
	require.ErrorContains(t, err, "lost successful baseline")
	result, err = RunPaired(p, run(unknown), run(baseline), accept)
	require.NoError(t, err)
	require.False(t, result.CoverageRequired)
	result, err = RunPaired(p, run(unknown), run(unknown), accept)
	require.NoError(t, err)
	require.False(t, result.CoverageRequired)
	calls := 0
	_, err = RunPaired(p, run(baseline), run(baseline), func(Snapshot, Outcome) error { calls++; return nil })
	require.NoError(t, err)
	require.Equal(t, 2, calls)
	_, err = RunPaired(p, run(baseline), run(baseline), func(Snapshot, Outcome) error { return fmt.Errorf("protected victim") })
	require.ErrorContains(t, err, "protected victim")
	_, err = RunPaired(p, func(input Snapshot) (Outcome, error) { input.Tasks[0].JobUID = "corrupt"; return baseline, nil }, run(baseline), accept)
	require.ErrorContains(t, err, "mutated starting snapshot")
	ref, err := Freeze(p)
	require.NoError(t, err)
	p.VictimOrder[0] = "corrupt"
	p.Initial.Tasks[1].Location.Devices[0] = "corrupt"
	copy := ref.Case()
	copy.VictimOrder[0] = "also corrupt"
	copy.Initial.Tasks[1].Location.Node = "corrupt"
	score, err := ref.Validate(baseline)
	require.NoError(t, err)
	require.Equal(t, []int{0}, score.DescendingRanks)
}

func TestComparisonRejectsInvalidEffectsAndOwnership(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Outcome)
	}{
		{"no statement", func(o *Outcome) { o.LiveStatement = false }},
		{"policy rejection", func(o *Outcome) { o.PolicyAccepted = false }},
		{"partial selected batch", func(o *Outcome) { o.Final.Tasks[0].Active = false }},
		{"invented eviction", func(o *Outcome) { o.Evicted = []string{"missing"} }},
		{"duplicate eviction", func(o *Outcome) { *o = removeVictims(*o, 0); o.Evicted = append(o.Evicted, "0") }},
		{"changed job identity", func(o *Outcome) { o.Final.Tasks[1].JobUID = "invented" }},
		{"missing final task", func(o *Outcome) { o.Final.Tasks = o.Final.Tasks[1:] }},
		{"failure leaks state", func(o *Outcome) { o.Solved = false; o.LiveStatement = false }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			p, out := comparisonFixture()
			ref, err := Freeze(p)
			require.NoError(t, err)
			test.mutate(&out)
			_, err = ref.Validate(out)
			require.Error(t, err)
		})
	}
	p, out := comparisonFixture()
	p.VictimOrder = nil
	ref, err := Freeze(p)
	require.NoError(t, err)
	_, err = ref.Validate(removeVictims(out, 0))
	require.ErrorContains(t, err, "no frozen policy rank")
}

func TestComparisonResizeHasDistinctSuccessCriterion(t *testing.T) {
	p, out := comparisonFixture()
	p.Mode = Resize
	p.RequiredTasks = nil
	p.ResizeTask = "p"
	p.Initial.Tasks[0].Location.Node = "n"
	p.Initial.Tasks[0].Running = true
	p.Initial.Tasks[0].Active = true
	out.Final = clone(p.Initial)
	out.GrowthReady = true
	ref, err := Freeze(p)
	require.NoError(t, err)
	_, err = ref.Validate(out)
	require.NoError(t, err, "resize must not require task-count progress")
	out.GrowthReady = false
	_, err = ref.Validate(out)
	require.Error(t, err)
	out.GrowthReady = true
	out.Final.Tasks[0].Location.Node = "other"
	_, err = ref.Validate(out)
	require.Error(t, err)
}

func TestComparisonRejectsUnexplainedAndUnselectedChanges(t *testing.T) {
	p, out := comparisonFixture()
	ref, err := Freeze(p)
	require.NoError(t, err)
	out.Final.Tasks[1].Running = false
	_, err = ref.Validate(out)
	require.ErrorContains(t, err, "unexplained victim state")
	p.Initial.Tasks = append(p.Initial.Tasks, TaskState{UID: "unselected", JobUID: "pending"})
	out.Final = clone(p.Initial)
	out.Final.Tasks[0].Location.Node = "n2"
	out.Final.Tasks[0].Active = true
	ref, err = Freeze(p)
	require.NoError(t, err)
	out.Final.Tasks[len(out.Final.Tasks)-1].Location.Node = "n2"
	out.Final.Tasks[len(out.Final.Tasks)-1].Active = true
	_, err = ref.Validate(out)
	require.ErrorContains(t, err, "outside selected batch")
	p, out = comparisonFixture()
	ref, err = Freeze(p)
	require.NoError(t, err)
	out.Final.Tasks[1].Location.Devices = []string{"gpu0", "gpu0"}
	_, err = ref.Validate(out)
	require.ErrorContains(t, err, "duplicate/empty placement identity")
	// A retained real eviction with the same-node reservation still counts as an
	// eviction, without counting a relocation. A fully cancelled probe does not.
	p, out = comparisonFixture()
	ref, err = Freeze(p)
	require.NoError(t, err)
	out.Final.Tasks[1].Running = false
	out.Evicted = []string{"0"}
	score, err := ref.Validate(out)
	require.NoError(t, err)
	require.Equal(t, 1, score.PodEvictions)
	require.Equal(t, 1, score.DisruptedJobs)
	require.Zero(t, score.Relocations)
}

func TestPersistedBaselineRevalidatesAndCompares(t *testing.T) {
	p, out := comparisonFixture()
	out = removeVictims(out, 0)
	validate := func(Snapshot, Outcome) error { return nil }
	data, err := EncodeBaseline("baseline revision/workload/configuration", p, out, validate)
	require.NoError(t, err)
	result, err := CompareBaseline(data, func(Snapshot) (Outcome, error) { return out, nil }, validate)
	require.NoError(t, err)
	require.True(t, result.CoverageRequired)
	_, err = CompareBaseline(data, func(Snapshot) (Outcome, error) { return Outcome{Final: clone(p.Initial)}, nil }, validate)
	require.ErrorContains(t, err, "lost successful baseline")
	_, err = CompareBaseline(data, func(Snapshot) (Outcome, error) { return out, nil }, func(Snapshot, Outcome) error { return fmt.Errorf("policy changed") })
	require.ErrorContains(t, err, "policy changed")
	_, err = CompareBaseline([]byte(`{"Version":1}`), func(Snapshot) (Outcome, error) { return out, nil }, validate)
	require.ErrorContains(t, err, "unsupported baseline")
}

func TestFrozenRankUsesFirstAppearanceIndex(t *testing.T) {
	p, out := comparisonFixture()
	p.VictimOrder = []string{"a", "a", "b"}
	ref, err := Freeze(p)
	require.NoError(t, err)
	score, err := ref.Validate(removeVictims(out, 1))
	require.NoError(t, err)
	require.Equal(t, []int{2}, score.DescendingRanks)
}

func TestComparisonRejectsRawStatusOnlyChanges(t *testing.T) {
	p, out := comparisonFixture()
	p.Initial.Tasks[0].Status = "Pending"
	out.Final = clone(p.Initial)
	ref, err := Freeze(p)
	require.NoError(t, err)
	failure := Outcome{Final: clone(p.Initial)}
	failure.Final.Tasks[0].Status = "Gated"
	_, err = ref.Validate(failure)
	require.ErrorContains(t, err, "unsuccessful return has effects")
	out.Final.Tasks[0].Location.Node = "n2"
	out.Final.Tasks[0].Active = true
	out.Final.Tasks[1].Status = "changed-without-effects"
	_, err = ref.Validate(out)
	require.ErrorContains(t, err, "unexplained victim state")
}

func TestComparisonRejectsPolicyMutationOnSuccessfulResult(t *testing.T) {
	problem, outcome := comparisonFixture()
	problem.Initial.Policy = []byte(`{"minSubGroup":2}`)
	outcome.Final.Policy = []byte(`{"minSubGroup":2}`)
	reference, err := Freeze(problem)
	require.NoError(t, err)
	_, err = reference.Validate(outcome)
	require.NoError(t, err)
	outcome.Final.Policy = []byte(`{"minSubGroup":0}`)
	_, err = reference.Validate(outcome)
	require.ErrorContains(t, err, "immutable policy inputs changed")
}
