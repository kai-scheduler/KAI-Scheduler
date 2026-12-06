// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package nodelocalgreedy

import (
	"sort"
	"strings"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/api/constants"
)

// nodeLocalGreedyGenerator drains the nodes of one accumulated state before
// advancing the victim queue. At most one candidate is materialized per Next.
type nodeLocalGreedyGenerator struct {
	solveCtx  *solvers.SolveContext
	builder   *solvers.PodAccumulatedScenarioBuilder
	advance   func() *scenario.ByNodeScenario
	base      *scenario.ByNodeScenario
	nodes     []string
	seen      map[string]struct{}
	exhausted bool
}

func NewNodeLocalGreedyGenerator(ctx framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
	solveCtx, _, ok := solvers.ValidateScenarioGeneratorContext(ctx)
	if !ok {
		return nil
	}
	return &nodeLocalGreedyGenerator{solveCtx: solveCtx}
}

func (g *nodeLocalGreedyGenerator) Name() string {
	return constants.GeneratorNodeLocalGreedy
}

func (g *nodeLocalGreedyGenerator) Next() api.ScenarioInfo {
	if g.exhausted {
		return nil
	}
	if g.advance == nil {
		queue := g.solveCtx.GenerateVictimsQueue()
		if queue == nil {
			g.exhausted = true
			return nil
		}
		g.builder = solvers.NewPodAccumulatedScenarioBuilder(
			g.solveCtx.Session, g.solveCtx.PartialPendingJob,
			g.solveCtx.RecordedVictimsJobs, queue, g.solveCtx.FeasibleNodes,
		)
		g.advance = g.builder.GetValidAccumulatedScenario
	}
	for {
		for len(g.nodes) > 0 {
			node := g.nodes[0]
			g.nodes = g.nodes[1:]
			// Selecting a node selects entire victim jobs, including their other nodes.
			tasks := g.base.VictimsTasksFromNodes([]string{node})
			if len(tasks) == 0 {
				continue
			}
			key := victimUIDSetKey(tasks)
			if _, duplicate := g.seen[key]; duplicate {
				continue
			}
			g.seen[key] = struct{}{}
			candidate := g.base.NewSubScenario()
			addPotentialVictimsGroupedByJob(candidate, tasks)
			return candidate
		}
		g.base = g.advance()
		g.advance = g.builder.GetNextAccumulatedScenario
		if g.base == nil {
			g.exhausted = true
			g.seen = nil
			return nil
		}
		if len(g.base.PotentialVictimsTasks()) == 0 {
			if len(g.base.RecordedVictimsTasks()) > 0 {
				return g.base
			}
			continue
		}
		g.nodes = nodeNamesOfJob(g.base.LatestPotentialVictim())
		g.seen = make(map[string]struct{}, len(g.nodes))
	}
}

func nodeNamesOfJob(job *podgroup_info.PodGroupInfo) []string {
	if job == nil {
		return nil
	}
	seen := map[string]struct{}{}
	for _, task := range job.GetAllPodsMap() {
		if task.NodeName == "" {
			continue
		}
		seen[task.NodeName] = struct{}{}
	}
	nodeNames := make([]string, 0, len(seen))
	for nodeName := range seen {
		nodeNames = append(nodeNames, nodeName)
	}
	sort.Strings(nodeNames)
	return nodeNames
}

func victimUIDSetKey(tasks []*pod_info.PodInfo) string {
	uids := make([]string, 0, len(tasks))
	for _, task := range tasks {
		uids = append(uids, string(task.UID))
	}
	sort.Strings(uids)
	return strings.Join(uids, "\x00")
}

func addPotentialVictimsGroupedByJob(sn *scenario.ByNodeScenario, tasks []*pod_info.PodInfo) {
	groupedTasks := map[common_info.PodGroupID][]*pod_info.PodInfo{}
	var jobOrder []common_info.PodGroupID
	for _, task := range tasks {
		if _, found := groupedTasks[task.Job]; !found {
			jobOrder = append(jobOrder, task.Job)
		}
		groupedTasks[task.Job] = append(groupedTasks[task.Job], task)
	}
	for _, jobID := range jobOrder {
		sn.AddPotentialVictimsTasks(groupedTasks[jobID])
	}
}
