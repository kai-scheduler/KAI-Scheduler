// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"container/heap"
	"math/bits"
	"sort"
	"strconv"
	"strings"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

// Prerequisite masks below use one bit per pool entry.
const victimSearchPool = 16
const victimSearchExpansions = 24
const victimSearchFrontier = 128

// VictimBundleGenerator searches atomic eviction batches rather than accumulating
// every earlier queue entry. A bounded best-first frontier prefers fewer disrupted
// jobs and pods, then protects later victim ranks. Retained simulation and policy
// validation decide whether a bundle is usable; this ordering is only a heuristic
// for final effects, which can include cancellation and relocation.
type VictimBundleGenerator struct {
	ctx                          *SolveContext
	name                         string
	local                        bool
	fallbackFactory              func() framework.ScenarioGenerator
	fallback                     framework.ScenarioGenerator
	initialized, fallbackStarted bool
	base                         *scenario.ByNodeScenario
	pending                      []*pod_info.PodInfo
	recordedTasks                []*pod_info.PodInfo
	batches                      []searchVictimBatch
	frontier                     bundleHeap
	queued                       map[string]bool
	emitted                      map[string]bool
	expansions                   int
	baselineGPU, baselineCPU     float64
	queue                        *utils.JobsOrderByQueues
	recorded                     map[common_info.PodID]bool
	ranks                        map[common_info.PodGroupID]int
	requiredByJob                map[common_info.PodGroupID]uint64
	pops                         int
	poolBuilt                    bool
	scalarReady                  bool
	fastCandidate                *scenario.ByNodeScenario
	peeked                       bool
}

type searchVictimBatch struct {
	materialized   bool
	tasks          []*pod_info.PodInfo
	representative *podgroup_info.PodGroupInfo
	rank           int
	nodes          map[string]bool
	// Includes this batch and every earlier removal on which its residual job depends.
	required uint64
	gpu, cpu float64
}

type victimBundle struct {
	indexes    []int
	jobs, pods int
	ranks      []int
	gpu, cpu   float64
}
type bundleHeap []victimBundle

func (h bundleHeap) Len() int { return len(h) }
func (h bundleHeap) Less(i, j int) bool {
	a, b := h[i], h[j]
	if a.jobs != b.jobs {
		return a.jobs < b.jobs
	}
	if a.pods != b.pods {
		return a.pods < b.pods
	}
	for k := 0; k < len(a.ranks) && k < len(b.ranks); k++ {
		if a.ranks[k] != b.ranks[k] {
			return a.ranks[k] < b.ranks[k]
		}
	}
	for k := 0; k < len(a.indexes) && k < len(b.indexes); k++ {
		if a.indexes[k] != b.indexes[k] {
			return a.indexes[k] < b.indexes[k]
		}
	}
	return len(a.indexes) < len(b.indexes)
}
func (h bundleHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *bundleHeap) Push(x interface{}) { *h = append(*h, x.(victimBundle)) }
func (h *bundleHeap) Pop() interface{} {
	old := *h
	n := len(old)
	x := old[n-1]
	*h = old[:n-1]
	return x
}

func NewVictimBundleGenerator(ctx *SolveContext, name string, local bool,
	fallback func() framework.ScenarioGenerator) framework.ScenarioGenerator {
	return &VictimBundleGenerator{ctx: ctx, name: name, local: local, fallbackFactory: fallback}
}
func (g *VictimBundleGenerator) Name() string { return g.name }

// ImprovementPending distinguishes bounded alternative search from retained
// prefix coverage, whose first valid result does not need further refinement.
func (g *VictimBundleGenerator) ImprovementPending() bool { return !g.fallbackStarted }

func (g *VictimBundleGenerator) Next() api.ScenarioInfo {
	if g.stopped() {
		return nil
	}
	if !g.initialized {
		g.initialized = true
		g.initialize()
	} else if g.peeked {
		// The inspected first plan failed. Resume the ordinary mutable stream
		// from its original heap, retaining the emitted key for deduplication.
		g.peeked = false
		g.initialize()
	}
	if g.fastCandidate != nil {
		candidate := g.fastCandidate
		g.fastCandidate = nil
		key := searchScenarioKey(candidate)
		if !g.emitted[key] {
			g.emitted[key] = true
			return candidate
		}
	}
	if !g.poolBuilt && !g.fallbackStarted {
		g.buildPool()
	}
	for g.frontier.Len() > 0 && g.expansions < victimSearchExpansions {
		if g.stopped() {
			return nil
		}
		bundle := heap.Pop(&g.frontier).(victimBundle)
		g.expansions++
		g.expand(bundle)
		if !g.hasCapacity(bundle.gpu, bundle.cpu) {
			continue
		}
		candidate := g.baseScenario().NewSubScenario()
		for _, bi := range bundle.indexes {
			batch := g.batches[bi]
			candidate.AddPotentialVictimsTasksWithRepresentative(batch.tasks, g.materialize(bi))
		}
		if g.stopped() {
			return nil
		}
		if !g.valid(candidate) {
			continue
		}
		key := searchScenarioKey(candidate)
		if g.emitted[key] {
			continue
		}
		g.emitted[key] = true
		return candidate
	}
	// Prefix coverage is deliberately deferred until independent bundles have been
	// tried. It covers domains omitted by the bounded pool and specialized devices.
	if !g.fallbackStarted {
		if g.stopped() {
			return nil
		}
		g.fallbackStarted = true
		g.frontier = nil
		g.queued = nil
		if g.fallbackFactory != nil {
			g.fallback = g.fallbackFactory()
		}
	}
	for g.fallback != nil {
		if g.stopped() {
			return nil
		}
		candidate := g.fallback.Next()
		if candidate == nil {
			g.fallback = nil
			return nil
		}
		sn := candidate.(*scenario.ByNodeScenario)
		if !g.fallbackGPUCapacity(sn) {
			continue
		}
		key := searchScenarioKey(sn)
		if g.emitted[key] {
			continue
		}
		g.emitted[key] = true
		return candidate
	}
	return nil
}

func (g *VictimBundleGenerator) initialize() {
	g.queued = map[string]bool{}
	if g.emitted == nil {
		g.emitted = map[string]bool{}
	}
	if g.peekUnitVictim() {
		g.peeked = true
		return
	}
	queue := g.ctx.GenerateVictimsQueue()
	if queue == nil {
		g.fallbackStarted = true
		return
	}
	pending := podgroup_info.GetTasksToAllocate(g.ctx.PartialPendingJob, g.ctx.Session.SubGroupOrderFn,
		g.ctx.Session.TaskOrderFn, podgroup_info.PartialTaskAllocation)
	if len(pending) == 0 {
		g.fallbackStarted = true
		return
	}
	g.pending = pending
	for _, job := range g.ctx.RecordedVictimsJobs {
		for _, task := range job.GetAllPodsMap() {
			g.recordedTasks = append(g.recordedTasks, task)
		}
	}

	g.queue = queue
	g.recorded = map[common_info.PodID]bool{}
	recorded := g.recorded
	for _, task := range g.recordedTasks {
		recorded[task.UID] = true
	}
	g.ranks = map[common_info.PodGroupID]int{}
	g.requiredByJob = map[common_info.PodGroupID]uint64{}
	// A single-task, first-rank batch already has minimum nonempty raw cost.
	// Preserve the residual queue so unsuccessful simulation can resume the full
	// bounded alternative search on the next request.
	if len(pending) == 1 && len(recorded) == 0 && g.fillPool(true) {
		batch := g.batches[0]
		if g.unitCapacity(batch) {
			candidate := g.baseScenario().NewSubScenario()
			candidate.AddPotentialVictimsTasksWithRepresentative(batch.tasks, g.materialize(0))
			if !g.stopped() && g.valid(candidate) {
				g.fastCandidate = candidate
				return
			}
		}
	}
	g.buildPool()
}

func (g *VictimBundleGenerator) fillPool(stopAfterFirst bool) bool {
	queue, recorded, ranks, requiredByJob := g.queue, g.recorded, g.ranks, g.requiredByJob
	// Bound queue pops as well as batches: empty and recorded-only jobs cannot
	// consume unbounded work before the caller's next cooperative budget check.
	for g.pops < victimSearchPool && !queue.IsEmpty() {
		if g.stopped() {
			return false
		}
		g.pops++
		job := queue.PopNextJob()
		rank, ok := ranks[job.UID]
		if !ok {
			rank = len(ranks)
			ranks[job.UID] = rank
		}
		// Remove recorded tasks before asking for the next elastic batch. A mixed
		// batch must never silently drop its unrecorded half or requeue itself.
		remaining := make([]*pod_info.PodInfo, 0, len(job.GetAllPodsMap()))
		for _, task := range job.GetAllPodsMap() {
			if !recorded[task.UID] {
				remaining = append(remaining, task)
			}
		}
		if len(remaining) == 0 {
			continue
		}
		if len(remaining) != len(job.GetAllPodsMap()) {
			job = job.CloneWithTasks(remaining)
		}
		tasks, more := podgroup_info.GetTasksToEvict(job, g.ctx.Session.SubGroupOrderFn, g.ctx.Session.TaskOrderFn)
		if len(tasks) == 0 {
			continue
		}
		selected := map[common_info.PodID]bool{}
		nodes := map[string]bool{}
		for _, task := range tasks {
			selected[task.UID] = true
			if task.NodeName != "" {
				nodes[task.NodeName] = true
			}
		}
		if more {
			rest := make([]*pod_info.PodInfo, 0, len(remaining))
			for _, task := range remaining {
				if !selected[task.UID] {
					rest = append(rest, task)
				}
			}
			if len(rest) > 0 {
				queue.PushJob(job.CloneWithTasks(rest))
			}
		}
		required := uint64(1) << len(g.batches)
		previous := requiredByJob[job.UID]
		requiredByJob[job.UID] = previous | required
		// Surplus batches leave the residual gang intact and can be chosen
		// independently. Removing its final core also requires earlier surplus.
		if !more {
			required |= previous
		}
		batch := searchVictimBatch{tasks: tasks, representative: job, rank: rank, nodes: nodes, required: required}
		for _, task := range tasks {
			batch.gpu += task.AcceptedGpuRequirement.GetGpusQuota()
			batch.cpu += task.ResReqVector.Get(resource_info.CPUIndex)
		}
		g.batches = append(g.batches, batch)
		if stopAfterFirst {
			return len(tasks) == 1
		}
	}
	return false
}

func (g *VictimBundleGenerator) buildPool() {
	g.initializeCapacity()
	g.poolBuilt = true
	g.fillPool(false)
	// No subset of this bounded pool can overcome a total scalar deficit. Leave
	// larger prefixes and specialized fallback domains to the coverage generator.
	gpu, cpu := 0.0, 0.0
	for _, batch := range g.batches {
		gpu += batch.gpu
		cpu += batch.cpu
	}
	if !g.hasCapacity(gpu, cpu) {
		return
	}
	if len(g.recordedTasks) > 0 || !g.local {
		g.enqueue(nil)
	}
	byJob := map[common_info.PodGroupID][]int{}
	byNode := map[string][]int{}
	for i, batch := range g.batches {
		g.enqueue([]int{i})
		byJob[batch.representative.UID] = append(byJob[batch.representative.UID], i)
		for node := range batch.nodes {
			byNode[node] = append(byNode[node], i)
		}
	}
	// Whole-job and node bundles keep useful deeper elastic/gang combinations
	// reachable even when the best-first expansion bound cuts off pair enumeration.
	for _, indexes := range byJob {
		g.enqueue(indexes)
	}
	nodeNames := make([]string, 0, len(byNode))
	for node := range byNode {
		nodeNames = append(nodeNames, node)
	}
	sort.Strings(nodeNames)
	for _, node := range nodeNames {
		g.enqueue(byNode[node])
	}
	if !g.local {
		all := make([]int, len(g.batches))
		for i := range all {
			all[i] = i
		}
		if len(all) > 0 {
			g.enqueue(all)
		}
	}
}

func (g *VictimBundleGenerator) expand(bundle victimBundle) {
	if len(bundle.indexes) == 0 {
		return
	}
	last := bundle.indexes[len(bundle.indexes)-1]
	for next := last + 1; next < len(g.batches) && g.frontier.Len() < victimSearchFrontier; next++ {
		if g.local {
			intersects := false
			for node := range g.batches[next].nodes {
				common := true
				for _, bi := range bundle.indexes {
					if !g.batches[bi].nodes[node] {
						common = false
						break
					}
				}
				if common {
					intersects = true
					break
				}
			}
			if !intersects {
				continue
			}
		}
		indexes := append(append([]int(nil), bundle.indexes...), next)
		g.enqueue(indexes)
	}
}
func (g *VictimBundleGenerator) enqueue(indexes []int) {
	if g.frontier.Len() >= victimSearchFrontier {
		return
	}
	if g.local && len(indexes) > 1 {
		commonNode := false
		for node := range g.batches[indexes[0]].nodes {
			common := true
			for _, bi := range indexes[1:] {
				if !g.batches[bi].nodes[node] {
					common = false
					break
				}
			}
			if common {
				commonNode = true
				break
			}
		}
		if !commonNode {
			return
		}
	}
	// Queue peeling evaluates each batch against the residual job left by all
	// preceding batches. Close every seed and expansion before deduplication and
	// scoring; selecting a residual core alone could otherwise break its gang.
	var required uint64
	for _, bi := range indexes {
		required |= g.batches[bi].required
	}
	indexes = make([]int, 0, bits.OnesCount64(required))
	for required != 0 {
		bi := bits.TrailingZeros64(required)
		indexes = append(indexes, bi)
		required &= required - 1
	}
	key := bundleKey(indexes)
	if g.queued[key] {
		return
	}
	g.queued[key] = true
	jobs := map[common_info.PodGroupID]int{}
	bundle := victimBundle{indexes: indexes}
	for _, bi := range indexes {
		batch := g.batches[bi]
		bundle.pods += len(batch.tasks)
		bundle.gpu += batch.gpu
		bundle.cpu += batch.cpu
		jobs[batch.representative.UID] = batch.rank
	}
	bundle.jobs = len(jobs)
	for _, rank := range jobs {
		bundle.ranks = append(bundle.ranks, rank)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(bundle.ranks)))
	heap.Push(&g.frontier, bundle)
}
func bundleKey(indexes []int) string {
	var key strings.Builder
	for _, i := range indexes {
		key.WriteString(strconv.Itoa(i))
		key.WriteByte(',')
	}
	return key.String()
}
func searchScenarioKey(sn *scenario.ByNodeScenario) string {
	partitions := map[*podgroup_info.PodGroupInfo][]*pod_info.PodInfo{}
	for _, task := range sn.PotentialVictimsTasks() {
		rep := sn.GetVictimJobRepresentativeById(task)
		partitions[rep] = append(partitions[rep], task)
	}
	keys := make([]string, 0, len(partitions))
	for _, tasks := range partitions {
		keys = append(keys, searchTasksKey(tasks))
	}
	sort.Strings(keys)
	return strings.Join(keys, "|")
}

func searchTasksKey(tasks []*pod_info.PodInfo) string {
	ids := make([]string, 0, len(tasks))
	for _, task := range tasks {
		ids = append(ids, string(task.UID))
	}
	sort.Strings(ids)
	return strings.Join(ids, "\x00")
}

// Global scalar capacity deliberately includes every cluster node. It is an
// optimistic necessary condition, never a device/topology feasibility claim.
func (g *VictimBundleGenerator) hasCapacity(gpu, cpu float64) bool {
	return g.baselineGPU+gpu >= -1e-9 && g.baselineCPU+cpu >= -1e-9
}

func (g *VictimBundleGenerator) valid(sn *scenario.ByNodeScenario) bool {
	// Accumulating filters cache monotonically growing victim sets. Independent
	// bundles require independent filter instances; sharing them would retain
	// capacity and affinity witnesses from a previous alternative.
	builder := NewPodAccumulatedScenarioBuilder(g.ctx.Session, g.ctx.PartialPendingJob, g.ctx.RecordedVictimsJobs, nil, g.ctx.FeasibleNodes)
	builder.lastScenario = sn
	valid, _ := builder.isScenarioValid()
	return valid
}
func (g *VictimBundleGenerator) stopped() bool {
	return g.ctx.SearchStopped != nil && g.ctx.SearchStopped()
}

// Indexing does not need a cloned job tree. Freeze a representative only for a
// capacity-qualified plan that will actually be offered to retained simulation.
func (g *VictimBundleGenerator) materialize(index int) *podgroup_info.PodGroupInfo {
	batch := &g.batches[index]
	if !batch.materialized {
		batch.representative = batch.representative.CloneWithTasks(batch.tasks)
		batch.materialized = true
	}
	return batch.representative
}

// Capacity indexing needs task identities and scalar amounts, not cloned job
// trees. Build recorded representatives only if an improvement plan is emitted;
// otherwise the retained fallback constructs its own representatives once.
func (g *VictimBundleGenerator) baseScenario() *scenario.ByNodeScenario {
	if g.base == nil {
		g.base = scenario.NewByNodeScenario(g.ctx.Session, g.ctx.PartialPendingJob, g.pending, nil, g.ctx.RecordedVictimsJobs)
	}
	return g.base
}
