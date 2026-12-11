// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Package contractcheck checks explicit scalar scheduling certificates without
// invoking the scheduler's search, predicates, resource types, or plugins.
// It is a developer/test oracle, not a production scheduling admission check.
package contractcheck

import "fmt"

// Resources uses caller-selected integral units, consistently across a Problem.
// Omitted dimensions have zero capacity or demand. Negative values are invalid.
type Resources map[string]int64

type Node struct {
	ID       string
	Capacity Resources
}

// Group describes a flat gang: it may be empty or have at least MinActive tasks.
// Hierarchical subgroups and elastic scheduling policies need separate checks.
type Group struct {
	ID        string
	MinActive int
}

// Task has a nonempty Node when initially resident, otherwise it is pending.
// EligibleNodes is an explicit placement allowlist for pending tasks; empty
// means no eligible node. Evictable is a supplied policy decision, not derived.
type Task struct {
	ID            string
	Group         string
	Node          string
	Demand        Resources
	EligibleNodes []string
	Evictable     bool
}

type Problem struct {
	Nodes        []Node
	Groups       []Group
	Tasks        []Task
	PendingGroup string
	// RequiredTasks is the exact selected admission batch, not all pending tasks.
	RequiredTasks []string
	// AtomicVictimBatches may span nodes and groups; each is removed all or none.
	AtomicVictimBatches [][]string
}

type Placement struct {
	Task string
	Node string
}

// Candidate describes only the current proposal, not attempted or logged victims.
// Solved=false is checked for absence of effects, never as proof of infeasibility.
type Candidate struct {
	Solved     bool
	Placements []Placement
	Victims    []string
}

// Check validates the input and a certificate's identities, eligibility, scalar
// capacity, progress, and flat gang minima. It does not check search completeness,
// optimality, scheduler state rollback, or policies not represented by Problem.
func Check(problem Problem, candidate Candidate) error {
	nodes := map[string]Node{}
	for _, node := range problem.Nodes {
		if node.ID == "" {
			return fmt.Errorf("empty node ID")
		}
		if _, found := nodes[node.ID]; found {
			return fmt.Errorf("duplicate node %q", node.ID)
		}
		if err := validResources(node.Capacity); err != nil {
			return fmt.Errorf("node %q: %w", node.ID, err)
		}
		nodes[node.ID] = node
	}
	groups := map[string]Group{}
	for _, group := range problem.Groups {
		if group.ID == "" || group.MinActive < 0 {
			return fmt.Errorf("invalid group %q", group.ID)
		}
		if _, found := groups[group.ID]; found {
			return fmt.Errorf("duplicate group %q", group.ID)
		}
		groups[group.ID] = group
	}
	if _, found := groups[problem.PendingGroup]; !found {
		return fmt.Errorf("unknown pending group %q", problem.PendingGroup)
	}
	tasks := map[string]Task{}
	initial := map[string]string{}
	for _, task := range problem.Tasks {
		if task.ID == "" {
			return fmt.Errorf("empty task ID")
		}
		if _, found := tasks[task.ID]; found {
			return fmt.Errorf("duplicate task %q", task.ID)
		}
		if _, found := groups[task.Group]; !found {
			return fmt.Errorf("task %q has unknown group %q", task.ID, task.Group)
		}
		if err := validResources(task.Demand); err != nil {
			return fmt.Errorf("task %q: %w", task.ID, err)
		}
		for _, nodeID := range task.EligibleNodes {
			if _, found := nodes[nodeID]; !found {
				return fmt.Errorf("task %q has unknown eligible node %q", task.ID, nodeID)
			}
		}
		if task.Node != "" {
			if _, found := nodes[task.Node]; !found {
				return fmt.Errorf("task %q has unknown initial node %q", task.ID, task.Node)
			}
			initial[task.ID] = task.Node
		}
		tasks[task.ID] = task
	}
	required := map[string]bool{}
	for _, taskID := range problem.RequiredTasks {
		task, found := tasks[taskID]
		if !found || task.Node != "" || task.Group != problem.PendingGroup || required[taskID] {
			return fmt.Errorf("invalid required task %q", taskID)
		}
		required[taskID] = true
	}
	for _, batch := range problem.AtomicVictimBatches {
		if len(batch) == 0 {
			return fmt.Errorf("empty atomic victim batch")
		}
		seen := map[string]bool{}
		for _, taskID := range batch {
			task, found := tasks[taskID]
			if !found || task.Node == "" || task.Group == problem.PendingGroup || seen[taskID] {
				return fmt.Errorf("invalid atomic victim batch task %q", taskID)
			}
			seen[taskID] = true
		}
	}
	if err := checkCapacity(nodes, tasks, initial); err != nil {
		return fmt.Errorf("invalid initial occupancy: %w", err)
	}
	if !candidate.Solved {
		if len(candidate.Placements) != 0 || len(candidate.Victims) != 0 {
			return fmt.Errorf("unsolved candidate has effects")
		}
		return nil
	}
	final := map[string]string{}
	for taskID, nodeID := range initial {
		final[taskID] = nodeID
	}
	seenVictims := map[string]bool{}
	for _, taskID := range candidate.Victims {
		task, found := tasks[taskID]
		if !found || task.Node == "" || !task.Evictable || task.Group == problem.PendingGroup {
			return fmt.Errorf("ineligible victim %q", taskID)
		}
		if seenVictims[taskID] {
			return fmt.Errorf("duplicate victim %q", taskID)
		}
		seenVictims[taskID] = true
		delete(final, taskID)
	}
	for _, batch := range problem.AtomicVictimBatches {
		selected := 0
		for _, taskID := range batch {
			if seenVictims[taskID] {
				selected++
			}
		}
		if selected != 0 && selected != len(batch) {
			return fmt.Errorf("partial atomic victim batch: selected %d of %d", selected, len(batch))
		}
	}
	seenPlacements := map[string]bool{}
	for _, placement := range candidate.Placements {
		task, found := tasks[placement.Task]
		if !found || task.Node != "" || task.Group != problem.PendingGroup || !required[placement.Task] {
			return fmt.Errorf("ineligible placement task %q", placement.Task)
		}
		if seenPlacements[placement.Task] {
			return fmt.Errorf("duplicate placement %q", placement.Task)
		}
		seenPlacements[placement.Task] = true
		eligible := false
		for _, nodeID := range task.EligibleNodes {
			eligible = eligible || nodeID == placement.Node
		}
		if !eligible {
			return fmt.Errorf("task %q cannot use node %q", task.ID, placement.Node)
		}
		final[task.ID] = placement.Node
	}
	if len(candidate.Placements) == 0 {
		return fmt.Errorf("solved candidate makes no progress")
	}
	if len(seenPlacements) != len(required) {
		return fmt.Errorf("missing required task placement: placed %d of %d", len(seenPlacements), len(required))
	}
	counts := map[string]int{}
	for taskID := range final {
		counts[tasks[taskID].Group]++
	}
	for groupID, group := range groups {
		if (groupID == problem.PendingGroup || counts[groupID] > 0) && counts[groupID] < group.MinActive {
			return fmt.Errorf("group %q has %d active tasks, needs %d", groupID, counts[groupID], group.MinActive)
		}
	}
	return checkCapacity(nodes, tasks, final)
}

func validResources(resources Resources) error {
	for name, amount := range resources {
		if name == "" || amount < 0 {
			return fmt.Errorf("invalid resource %q amount %d", name, amount)
		}
	}
	return nil
}

func checkCapacity(nodes map[string]Node, tasks map[string]Task, assignment map[string]string) error {
	remaining := map[string]Resources{}
	for nodeID, node := range nodes {
		remaining[nodeID] = Resources{}
		for resource, amount := range node.Capacity {
			remaining[nodeID][resource] = amount
		}
	}
	for taskID, nodeID := range assignment {
		for resource, demand := range tasks[taskID].Demand {
			// Subtraction after comparison avoids overflow even near MaxInt64.
			if demand > remaining[nodeID][resource] {
				return fmt.Errorf("node %q exceeds capacity for %q", nodeID, resource)
			}
			remaining[nodeID][resource] -= demand
		}
	}
	return nil
}
