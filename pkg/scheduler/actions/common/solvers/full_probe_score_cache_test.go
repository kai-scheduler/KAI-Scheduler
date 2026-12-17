// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
)

func TestFullProbeResumesCachingAfterRejectedAttempt(t *testing.T) {
	ssn := newGeneratorTestSession(t, map[string]int{"a": 1, "b": 1, "c": 1, "d": 1})
	require.NoError(t, ssn.InitNodeScoringPool())
	job := addGeneratorTestPendingJob(t, ssn, 2, 10, "pending")
	setGeneratorTestMinAvailable(job, 2)
	var victims []*pod_info.PodInfo
	for i, name := range []string{"a", "b", "c", "d"} {
		_, tasks := addGeneratorTestJob(t, ssn, 1, 20+i, "victims", name)
		victims = append(victims, tasks[0])
	}
	ssn.AddPrePredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo) error {
		if task.Job != job.UID {
			return errors.New("victim cannot relocate")
		}
		return nil
	})
	var calls atomic.Int32
	ssn.AddCacheableNodeOrderFn(func(_ *pod_info.PodInfo, n *node_info.NodeInfo) (float64, error) {
		if n.Name == "a" {
			calls.Add(1)
		}
		return 0, nil
	}, nil)
	ssn.AddScenarioGenerator("grow", func(ctx framework.ScenarioGeneratorContext) framework.ScenarioGenerator {
		probe := ctx.(*SolveContext)
		pending := probe.PartialPendingJob.GetPendingTasks()
		g := &portfolioTestGenerator{name: "grow"}
		for count := probe.ProbeK; count <= len(victims); count++ {
			g.scenarios = append(g.scenarios, scenario.NewByNodeScenario(ssn, probe.PartialPendingJob,
				pending, victims[len(probe.RecordedVictimsTasks):count], probe.RecordedVictimsJobs))
		}
		return g
	})
	var totals []int32
	solver := NewJobsSolver(jobSolverResultTestFeasibleNodes(ssn), func(api.ScenarioInfo) bool {
		totals = append(totals, calls.Load())
		return len(totals) == 1 || len(totals) == 4
	}, generatorTestVictimsQueueFactory(ssn), framework.Reclaim, nil)
	solved, stmt, _ := solver.Solve(ssn, job)
	require.True(t, solved)
	defer stmt.Discard()

	// The first pod reuses a throughout. The second pod first reads without
	// storing, then populates the cache on retry and hits on the next retry.
	require.Equal(t, []int32{1, 2, 3, 3}, totals)
}
