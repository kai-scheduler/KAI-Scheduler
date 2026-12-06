// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package contractcheck

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sort"
)

// Location records placement identity, including same-node device/NUMA changes.
// Devices and NUMA are sets; their order has no placement significance.
type Location struct {
	Node          string
	Devices, NUMA []string
}

type TaskState struct {
	UID, JobUID string
	// Status preserves the adapter's complete raw scheduler status for rollback.
	Status   string
	Location Location
	// Running marks a real allocated pod (including Bound/Binding/Allocated),
	// as opposed to a speculative Pipelined reservation; it is not a raw status.
	Running, Active bool
}

// Snapshot is a detached projection. Payload can carry fixture/configuration data
// for a runner; retained policy and specialized feasibility remain in Validator.
type Snapshot struct {
	Tasks   []TaskState
	Payload []byte
	// Policy contains detached immutable policy inputs, such as subgroup minima.
	// Accounting and other legitimately mutable state belong in Payload.
	Policy []byte
}

type Mode string

const (
	Admission Mode = "admission"
	Resize    Mode = "resize"
)

type ComparisonCase struct {
	Initial       Snapshot
	PendingJobUID string
	Mode          Mode
	RequiredTasks []string
	ResizeTask    string
	// VictimOrder is drained using retained policy BEFORE either search. Repeated
	// elastic batches use the job UID's first appearance, not a fresh batch rank.
	VictimOrder []string
	// VictimBatches preserves separate elastic surplus and core removals in
	// retained policy order. Older cases may omit this list.
	VictimBatches []VictimBatch
}

type Outcome struct {
	Solved, LiveStatement, PolicyAccepted bool
	// RawAdmissionSolved and SearchReason retain the production interface when
	// a mode-specific adapter (notably resize) normalizes success.
	RawAdmissionSolved *bool
	SearchReason       string
	Final              Snapshot
	// Evicted contains actual retained pod termination effects after cancellation.
	// Attempted victims and diagnostic victim names must never populate it.
	Evicted []string
	// GrowthReady is supplied by the retained resize feasibility validator.
	GrowthReady bool
}

type Score struct {
	// DirectRanks contains unique affected batch indices, sorted descending.
	// The remaining fields count only affected tasks outside root source nodes.
	DirectRanks                              []int
	DisruptedJobs, PodEvictions, Relocations int
	DescendingRanks                          []int
}

// Compare returns -1 if a is better, +1 if b is better, and 0 on an allowed tie.
func (a Score) Compare(b Score) int {
	if order := slices.Compare(a.DirectRanks, b.DirectRanks); order != 0 {
		return order
	}
	for _, pair := range [][2]int{{a.DisruptedJobs, b.DisruptedJobs}, {a.PodEvictions, b.PodEvictions}, {a.Relocations, b.Relocations}} {
		if pair[0] < pair[1] {
			return -1
		}
		if pair[0] > pair[1] {
			return 1
		}
	}
	return slices.Compare(a.DescendingRanks, b.DescendingRanks)
}

type Reference struct {
	problem ComparisonCase
	ranks   map[string]int
}

// Freeze detaches the common pre-search state and freezes job-level policy ranks.
func Freeze(problem ComparisonCase) (*Reference, error) {
	problem = clone(problem)
	if problem.Mode != Admission && problem.Mode != Resize {
		return nil, fmt.Errorf("unknown mode %q", problem.Mode)
	}
	tasks, err := indexTasks(problem.Initial)
	if err != nil {
		return nil, err
	}
	if problem.PendingJobUID == "" {
		return nil, fmt.Errorf("empty pending job UID")
	}
	if err := validateVictimBatches(problem, tasks); err != nil {
		return nil, err
	}
	if problem.Mode == Admission {
		if len(problem.RequiredTasks) == 0 {
			return nil, fmt.Errorf("empty selected admission batch")
		}
		seen := map[string]bool{}
		for _, id := range problem.RequiredTasks {
			task, ok := tasks[id]
			if !ok || seen[id] || task.JobUID != problem.PendingJobUID || task.Active || task.Location.Node != "" {
				return nil, fmt.Errorf("invalid selected task %q", id)
			}
			seen[id] = true
		}
	} else {
		task, ok := tasks[problem.ResizeTask]
		if !ok || task.JobUID != problem.PendingJobUID || task.Location.Node == "" {
			return nil, fmt.Errorf("invalid resize task")
		}
	}
	ranks := map[string]int{}
	for index, uid := range problem.VictimOrder {
		if uid == "" || uid == problem.PendingJobUID {
			return nil, fmt.Errorf("invalid victim job UID %q", uid)
		}
		if _, ok := ranks[uid]; !ok {
			ranks[uid] = index
		}
	}
	return &Reference{problem: problem, ranks: ranks}, nil
}

func (r *Reference) Case() ComparisonCase { return clone(r.problem) }

// Validate gates scoring on result ownership, task identities and explicit final
// effects. The required Validator below independently checks retained policies,
// gang hierarchy, capacity, atomic victim batches and specialized simulation.
func (r *Reference) Validate(out Outcome) (Score, error) {
	if !slices.Equal(r.problem.Initial.Policy, out.Final.Policy) {
		return Score{}, fmt.Errorf("immutable policy inputs changed during search")
	}
	before, _ := indexTasks(r.problem.Initial)
	after, err := indexTasks(out.Final)
	if err != nil {
		return Score{}, err
	}
	if len(before) != len(after) {
		return Score{}, fmt.Errorf("task identity set changed")
	}
	for id, task := range before {
		final, ok := after[id]
		if !ok || final.JobUID != task.JobUID {
			return Score{}, fmt.Errorf("task identity changed: %q", id)
		}
	}
	if !out.Solved {
		if out.LiveStatement || len(out.Evicted) > 0 || out.GrowthReady || !reflect.DeepEqual(canonicalSnapshot(out.Final), canonicalSnapshot(r.problem.Initial)) {
			return Score{}, fmt.Errorf("unsuccessful return has effects or live ownership")
		}
		return Score{}, nil
	}
	if !out.LiveStatement || !out.PolicyAccepted {
		return Score{}, fmt.Errorf("solution lacks live ownership or retained policy acceptance")
	}
	if r.problem.Mode == Admission {
		activeBefore, activeAfter := 0, 0
		for id, task := range before {
			if task.JobUID == r.problem.PendingJobUID {
				if task.Active {
					activeBefore++
				}
				if after[id].Active {
					activeAfter++
				}
			}
		}
		for _, id := range r.problem.RequiredTasks {
			if !after[id].Active || after[id].Location.Node == "" {
				return Score{}, fmt.Errorf("incomplete admission batch")
			}
		}
		if activeAfter <= activeBefore {
			return Score{}, fmt.Errorf("admission makes no active-used progress")
		}
	} else if !out.GrowthReady || after[r.problem.ResizeTask].Location.Node != before[r.problem.ResizeTask].Location.Node {
		return Score{}, fmt.Errorf("resize lacks room on existing node")
	}
	evicted := map[string]bool{}
	for _, id := range out.Evicted {
		task, ok := before[id]
		if !ok || evicted[id] || !task.Running || task.Location.Node == "" || task.JobUID == r.problem.PendingJobUID {
			return Score{}, fmt.Errorf("invalid actual eviction %q", id)
		}
		// Restoring the same placement fully cancels a speculative eviction.
		if sameLocation(task.Location, after[id].Location) && task.Running == after[id].Running && task.Active == after[id].Active && task.Status == after[id].Status {
			return Score{}, fmt.Errorf("eviction %q was fully undone", id)
		}
		evicted[id] = true
	}
	disrupted := map[string]bool{}
	rootNodes := map[string]bool{}
	if r.problem.Mode == Resize {
		rootNodes[before[r.problem.ResizeTask].Location.Node] = true
	} else {
		for _, id := range r.problem.RequiredTasks {
			rootNodes[after[id].Location.Node] = true
		}
	}
	batchRanks := map[string]int{}
	for rank, batch := range r.problem.VictimBatches {
		for _, id := range batch.TaskUIDs {
			batchRanks[id] = rank
		}
	}
	direct := map[int]bool{}
	score := Score{}
	for id, task := range before {
		final := after[id]
		if task.JobUID == r.problem.PendingJobUID {
			selected := r.problem.Mode == Admission && slices.Contains(r.problem.RequiredTasks, id)
			if !selected && (!sameLocation(task.Location, final.Location) || task.Running != final.Running || task.Active != final.Active || task.Status != final.Status) {
				return Score{}, fmt.Errorf("changed task outside selected batch %q", id)
			}
			continue
		}
		moved := !sameLocation(task.Location, final.Location)
		if !moved && !evicted[id] {
			if task.Running != final.Running || task.Active != final.Active || task.Status != final.Status {
				return Score{}, fmt.Errorf("unexplained victim state change %q", id)
			}
			continue
		}
		if task.Location.Node == "" {
			return Score{}, fmt.Errorf("unexpected victim admission %q", id)
		}
		if task.Running && !evicted[id] {
			return Score{}, fmt.Errorf("running victim moved without actual eviction %q", id)
		}
		if rootNodes[task.Location.Node] {
			rank, exists := batchRanks[id]
			if !exists {
				return Score{}, fmt.Errorf("direct victim %q has no frozen batch rank", id)
			}
			direct[rank] = true
			continue
		}
		disrupted[task.JobUID] = true
		if evicted[id] {
			score.PodEvictions++
		}
		if moved && final.Location.Node != "" {
			score.Relocations++
		}
	}
	for rank := range direct {
		score.DirectRanks = append(score.DirectRanks, rank)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(score.DirectRanks)))
	score.DisruptedJobs = len(disrupted)
	for uid := range disrupted {
		rank, ok := r.ranks[uid]
		if !ok {
			return Score{}, fmt.Errorf("disrupted job %q has no frozen policy rank", uid)
		}
		score.DescendingRanks = append(score.DescendingRanks, rank)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(score.DescendingRanks)))
	return score, nil
}

type Runner func(Snapshot) (Outcome, error)
type Validator func(Snapshot, Outcome) error

type Comparison struct {
	Baseline, Candidate           Outcome
	BaselineScore, CandidateScore Score
	// CoverageRequired is false when the baseline did not find a solution. That
	// result is unknown, never evidence that the instance was infeasible.
	CoverageRequired bool
}

// RunPaired runs injectable implementations on equivalent detached snapshots.
// Each validator is invoked on its own result before any quality comparison.
func RunPaired(problem ComparisonCase, baseline, candidate Runner, validate Validator) (Comparison, error) {
	ref, err := Freeze(problem)
	if err != nil {
		return Comparison{}, err
	}
	if baseline == nil || candidate == nil || validate == nil {
		return Comparison{}, fmt.Errorf("both runners and retained validator are required")
	}
	var result Comparison
	for i, run := range []Runner{baseline, candidate} {
		input := clone(ref.problem.Initial)
		out, err := run(input)
		if err != nil {
			return result, fmt.Errorf("runner %d: %w", i, err)
		}
		if !reflect.DeepEqual(input, ref.problem.Initial) {
			return result, fmt.Errorf("runner %d mutated starting snapshot", i)
		}
		out = clone(out)
		score, structuralErr := ref.Validate(out)
		// Both gates run even if the structural gate rejects the result.
		policyErr := validate(clone(ref.problem.Initial), clone(out))
		if structuralErr != nil {
			return result, fmt.Errorf("runner %d: %w", i, structuralErr)
		}
		if policyErr != nil {
			return result, fmt.Errorf("runner %d retained validation: %w", i, policyErr)
		}
		if i == 0 {
			result.Baseline = out
			result.BaselineScore = score
		} else {
			result.Candidate = out
			result.CandidateScore = score
		}
	}
	result.CoverageRequired = result.Baseline.Solved
	if result.CoverageRequired && (!result.Candidate.Solved || result.CandidateScore.Compare(result.BaselineScore) > 0) {
		return result, fmt.Errorf("candidate lost successful baseline coverage or quality")
	}
	return result, nil
}

func indexTasks(snapshot Snapshot) (map[string]TaskState, error) {
	tasks := map[string]TaskState{}
	for _, task := range snapshot.Tasks {
		if task.UID == "" || task.JobUID == "" {
			return nil, fmt.Errorf("empty task/job UID")
		}
		if _, ok := tasks[task.UID]; ok {
			return nil, fmt.Errorf("duplicate task %q", task.UID)
		}
		if task.Location.Node == "" && (len(task.Location.Devices) > 0 || len(task.Location.NUMA) > 0 || task.Running || task.Active) {
			return nil, fmt.Errorf("unplaced task %q has placement state", task.UID)
		}
		for _, identities := range [][]string{task.Location.Devices, task.Location.NUMA} {
			seen := map[string]bool{}
			for _, identity := range identities {
				if identity == "" || seen[identity] {
					return nil, fmt.Errorf("invalid duplicate/empty placement identity for %q", task.UID)
				}
				seen[identity] = true
			}
		}
		tasks[task.UID] = task
	}
	return tasks, nil
}
func sameLocation(a, b Location) bool {
	return reflect.DeepEqual(canonicalLocation(a), canonicalLocation(b))
}
func canonicalLocation(location Location) Location {
	location = clone(location)
	sort.Strings(location.Devices)
	sort.Strings(location.NUMA)
	if len(location.Devices) == 0 {
		location.Devices = nil
	}
	if len(location.NUMA) == 0 {
		location.NUMA = nil
	}
	return location
}
func canonicalSnapshot(snapshot Snapshot) Snapshot {
	snapshot = clone(snapshot)
	for i := range snapshot.Tasks {
		snapshot.Tasks[i].Location = canonicalLocation(snapshot.Tasks[i].Location)
	}
	sort.Slice(snapshot.Tasks, func(i, j int) bool { return snapshot.Tasks[i].UID < snapshot.Tasks[j].UID })
	return snapshot
}
func clone[T any](value T) T {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	var copied T
	if err = json.Unmarshal(data, &copied); err != nil {
		panic(err)
	}
	return copied
}
