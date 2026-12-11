// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package contractcheck

import (
	"math"
	"strings"
	"testing"
)

func example() (Problem, Candidate) {
	return Problem{
		Nodes:  []Node{{"a", Resources{"cpu": 4}}, {"b", Resources{"cpu": 4}}},
		Groups: []Group{{"pending", 2}, {"victim", 2}, {"unrelated", 1}},
		Tasks: []Task{
			{ID: "p1", Group: "pending", Demand: Resources{"cpu": 2}, EligibleNodes: []string{"a", "b"}},
			{ID: "p2", Group: "pending", Demand: Resources{"cpu": 2}, EligibleNodes: []string{"a", "b"}},
			{ID: "v1", Group: "victim", Node: "a", Demand: Resources{"cpu": 2}, Evictable: true},
			{ID: "v2", Group: "victim", Node: "a", Demand: Resources{"cpu": 2}, Evictable: true},
			{ID: "u1", Group: "unrelated", Node: "b", Demand: Resources{"cpu": 1}},
		},
		PendingGroup: "pending", RequiredTasks: []string{"p1", "p2"},
	}, Candidate{Solved: true, Placements: []Placement{{"p1", "a"}, {"p2", "a"}}, Victims: []string{"v1", "v2"}}
}

func TestCheckPositive(t *testing.T) {
	problem, candidate := example()
	if err := Check(problem, candidate); err != nil {
		t.Fatal(err)
	}
	if err := Check(problem, Candidate{}); err != nil {
		t.Fatal(err)
	}
	// Existing pending-group members count towards the declared minimum.
	problem.Tasks[0].Node = "b"
	problem.RequiredTasks = []string{"p2"}
	candidate.Placements = candidate.Placements[1:]
	if err := Check(problem, candidate); err != nil {
		t.Fatal(err)
	}
}

func TestCheckRejectsMutations(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Problem, *Candidate)
		want   string
	}{
		{"duplicate placement", func(_ *Problem, c *Candidate) { c.Placements = append(c.Placements, c.Placements[0]) }, "duplicate placement"},
		{"unknown task", func(_ *Problem, c *Candidate) { c.Placements[0].Task = "missing" }, "ineligible placement"},
		{"resident placement", func(_ *Problem, c *Candidate) { c.Placements[0].Task = "u1" }, "ineligible placement"},
		{"foreign pending group", func(p *Problem, _ *Candidate) { p.Tasks[0].Group = "unrelated" }, "invalid required task"},
		{"unknown node", func(_ *Problem, c *Candidate) { c.Placements[0].Node = "missing" }, "cannot use node"},
		{"disallowed node", func(p *Problem, _ *Candidate) { p.Tasks[0].EligibleNodes = []string{"b"} }, "cannot use node"},
		{"empty eligibility", func(p *Problem, _ *Candidate) { p.Tasks[0].EligibleNodes = nil }, "cannot use node"},
		{"capacity", func(_ *Problem, c *Candidate) { c.Victims = nil }, "exceeds capacity"},
		{"missing dimension", func(p *Problem, _ *Candidate) { p.Tasks[0].Demand["memory"] = 1 }, "exceeds capacity"},
		{"partial victim gang", func(_ *Problem, c *Candidate) { c.Victims = c.Victims[:1] }, "group \"victim\""},
		{"missing required task", func(p *Problem, c *Candidate) { p.Groups[0].MinActive = 1; c.Placements = c.Placements[:1] }, "missing required"},
		{"pending gang", func(p *Problem, _ *Candidate) { p.Groups[0].MinActive = 3 }, "group \"pending\""},
		{"unselected pending task", func(p *Problem, c *Candidate) { p.RequiredTasks = []string{"p1"}; c.Placements = c.Placements[1:] }, "ineligible placement"},
		{"duplicate required task", func(p *Problem, _ *Candidate) { p.RequiredTasks = []string{"p1", "p1"} }, "invalid required task"},
		{"unknown required task", func(p *Problem, _ *Candidate) { p.RequiredTasks = []string{"missing"} }, "invalid required task"},
		{"empty atomic batch", func(p *Problem, _ *Candidate) { p.AtomicVictimBatches = [][]string{{}} }, "empty atomic"},
		{"unknown atomic task", func(p *Problem, _ *Candidate) { p.AtomicVictimBatches = [][]string{{"missing"}} }, "invalid atomic"},
		{"duplicate atomic task", func(p *Problem, _ *Candidate) { p.AtomicVictimBatches = [][]string{{"v1", "v1"}} }, "invalid atomic"},
		{"pending atomic task", func(p *Problem, _ *Candidate) { p.AtomicVictimBatches = [][]string{{"p1"}} }, "invalid atomic"},
		{"no progress", func(_ *Problem, c *Candidate) { c.Placements = nil }, "no progress"},
		{"duplicate victim", func(_ *Problem, c *Candidate) { c.Victims = append(c.Victims, "v1") }, "duplicate victim"},
		{"protected victim", func(p *Problem, _ *Candidate) { p.Tasks[2].Evictable = false }, "ineligible victim"},
		{"unknown victim", func(_ *Problem, c *Candidate) { c.Victims[0] = "missing" }, "ineligible victim"},
		{"pending victim", func(_ *Problem, c *Candidate) { c.Victims[0] = "p1" }, "ineligible victim"},
		{"self victim", func(p *Problem, _ *Candidate) { p.Tasks[2].Group = "pending" }, "ineligible victim"},
		{"unsolved effects", func(_ *Problem, c *Candidate) { c.Solved = false }, "unsolved candidate has effects"},
		{"duplicate input task", func(p *Problem, _ *Candidate) { p.Tasks[1].ID = "p1" }, "duplicate task"},
		{"duplicate input node", func(p *Problem, _ *Candidate) { p.Nodes[1].ID = "a" }, "duplicate node"},
		{"duplicate input group", func(p *Problem, _ *Candidate) { p.Groups[1].ID = "pending" }, "duplicate group"},
		{"negative demand", func(p *Problem, _ *Candidate) { p.Tasks[0].Demand["cpu"] = -1 }, "invalid resource"},
		{"negative capacity", func(p *Problem, _ *Candidate) { p.Nodes[0].Capacity["cpu"] = -1 }, "invalid resource"},
		{"negative minimum", func(p *Problem, _ *Candidate) { p.Groups[0].MinActive = -1 }, "invalid group"},
		{"initial overcommit", func(p *Problem, _ *Candidate) { p.Nodes[0].Capacity["cpu"] = 3 }, "invalid initial occupancy"},
		{"unknown initial node", func(p *Problem, _ *Candidate) { p.Tasks[2].Node = "missing" }, "unknown initial node"},
		{"unknown input group", func(p *Problem, _ *Candidate) { p.Tasks[0].Group = "missing" }, "unknown group"},
		{"unknown pending group", func(p *Problem, _ *Candidate) { p.PendingGroup = "missing" }, "unknown pending group"},
		{"unknown eligibility", func(p *Problem, _ *Candidate) { p.Tasks[0].EligibleNodes = []string{"missing"} }, "unknown eligible node"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problem, candidate := example()
			tt.mutate(&problem, &candidate)
			err := Check(problem, candidate)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want error containing %q", err, tt.want)
			}
		})
	}
}

func TestCapacityArithmeticDoesNotOverflow(t *testing.T) {
	problem := Problem{
		Nodes: []Node{{"n", Resources{"r": math.MaxInt64}}}, Groups: []Group{{"p", 1}}, PendingGroup: "p", RequiredTasks: []string{"a"},
		Tasks: []Task{
			{ID: "a", Group: "p", Demand: Resources{"r": math.MaxInt64}, EligibleNodes: []string{"n"}},
			{ID: "b", Group: "p", Demand: Resources{"r": 1}, EligibleNodes: []string{"n"}},
		},
	}
	candidate := Candidate{Solved: true, Placements: []Placement{{"a", "n"}}}
	if err := Check(problem, candidate); err != nil {
		t.Fatal(err)
	}
	problem.RequiredTasks = append(problem.RequiredTasks, "b")
	candidate.Placements = append(candidate.Placements, Placement{"b", "n"})
	if err := Check(problem, candidate); err == nil {
		t.Fatal("overflow must not turn an overcommit into a valid certificate")
	}
}

// Enumerate every placement (including omission) and victim subset in a small
// two-node universe. The reference is direct arithmetic on loop indices; it
// shares no checker indexing, gang helper, or capacity helper.
func TestExhaustiveSmallCertificates(t *testing.T) {
	for capA := 1; capA <= 3; capA++ {
		for capB := 1; capB <= 3; capB++ {
			for demandA := 1; demandA <= 2; demandA++ {
				for demandB := 1; demandB <= 2; demandB++ {
					for victims := 0; victims < 4; victims++ {
						for placeA := 0; placeA <= 2; placeA++ {
							for placeB := 0; placeB <= 2; placeB++ {
								p := Problem{
									Nodes:  []Node{{"a", Resources{"r": int64(capA)}}, {"b", Resources{"r": int64(capB)}}},
									Groups: []Group{{"p", 2}, {"v", 2}}, PendingGroup: "p", RequiredTasks: []string{"p1", "p2"}, AtomicVictimBatches: [][]string{{"v1", "v2"}},
									Tasks: []Task{
										{ID: "p1", Group: "p", Demand: Resources{"r": int64(demandA)}, EligibleNodes: []string{"a", "b"}},
										{ID: "p2", Group: "p", Demand: Resources{"r": int64(demandB)}, EligibleNodes: []string{"a", "b"}},
										{ID: "v1", Group: "v", Node: "a", Demand: Resources{"r": 1}, Evictable: true},
										{ID: "v2", Group: "v", Node: "b", Demand: Resources{"r": 1}, Evictable: true},
									},
								}
								c := Candidate{Solved: true}
								loadA, loadB := 1, 1
								if victims&1 != 0 {
									c.Victims = append(c.Victims, "v1")
									loadA--
								}
								if victims&2 != 0 {
									c.Victims = append(c.Victims, "v2")
									loadB--
								}
								for i, place := range []int{placeA, placeB} {
									if place == 0 {
										continue
									}
									id, demand := "p1", demandA
									if i == 1 {
										id, demand = "p2", demandB
									}
									node := "a"
									if place == 1 {
										loadA += demand
									} else {
										node = "b"
										loadB += demand
									}
									c.Placements = append(c.Placements, Placement{id, node})
								}
								want := placeA != 0 && placeB != 0 && (victims == 0 || victims == 3) && loadA <= capA && loadB <= capB
								if err := Check(p, c); (err == nil) != want {
									t.Fatalf("capacity=%d,%d demand=%d,%d victims=%d placement=%d,%d: error=%v want valid=%v", capA, capB, demandA, demandB, victims, placeA, placeB, err, want)
								}
							}
						}
					}
				}
			}
		}
	}
}

func TestCrossNodeAtomicVictimBatch(t *testing.T) {
	problem, candidate := example()
	problem.Groups[1].MinActive = 1
	problem.Groups = append(problem.Groups, Group{ID: "other", MinActive: 1})
	problem.Tasks[3].Group, problem.Tasks[3].Node = "other", "b"
	problem.AtomicVictimBatches = [][]string{{"v1", "v2"}}
	if err := Check(problem, candidate); err != nil {
		t.Fatal(err)
	}
	candidate.Victims = []string{"v1"}
	if err := Check(problem, candidate); err == nil || !strings.Contains(err.Error(), "partial atomic victim batch") {
		t.Fatalf("partial cross-node/cross-group victim batch: got %v", err)
	}
	// Scalar capacities and per-group minima alone allow this partial eviction.
	problem.AtomicVictimBatches = nil
	if err := Check(problem, candidate); err != nil {
		t.Fatal(err)
	}
}
