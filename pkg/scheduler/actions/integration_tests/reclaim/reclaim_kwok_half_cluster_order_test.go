// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gopkg.in/h2non/gock.v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/solver_comparison"
)

func TestReclaimKWOKHalfClusterPreservesVictimOrder(t *testing.T) {
	const nodes = 8
	for _, fixture := range kwokHalfClusterCases {
		t.Run(fixture.name, func(t *testing.T) {
			defer gock.Off()
			topology := kwokHalfClusterReclaimTopology(nodes, fixture)
			stats := solver_comparison.CompareFixture(t, topology, solver_comparison.Options{
				Prepare: func(ssn *framework.Session) { applyKWOKHalfClusterConstraints(ssn, fixture.affinity) },
			})
			require.Equal(t, 1, stats.Solved, "the independent effects checker must score this case")

			controller := gomock.NewController(t)
			defer controller.Finish()
			ssn := test_utils.BuildSession(topology, controller)
			applyKWOKHalfClusterConstraints(ssn, fixture.affinity)
			pending := ssn.ClusterInfo.PodGroupInfos[common_info.PodGroupID("kwok-half-cluster-gang")]
			require.NotNil(t, pending)
			batches := solver_comparison.ReclaimQueue(ssn, pending, "")().DrainVictimBatches()
			allowed := map[string]bool{}
			credits := map[string]int{}
			for _, batch := range batches {
				for _, uid := range batch.TaskUIDs {
					task := ssn.ClusterInfo.PodGroupInfos[batch.JobUID].GetAllPodsMap()[uid]
					credits[task.NodeName]++
					if credits[task.NodeName] == 8 {
						allowed[task.NodeName] = true
					}
				}
				if len(allowed) == nodes/2 {
					break
				}
			}
			require.Len(t, allowed, nodes/2)
			reclaim.New().Execute(ssn)
			assertKWOKHalfClusterReclaimed(t, ssn, nodes)
			for _, job := range ssn.ClusterInfo.PodGroupInfos {
				for _, task := range job.GetAllPodsMap() {
					if task.Status == pod_status.Releasing {
						require.True(t, allowed[task.NodeName], "a later protected victim node must not replace an earlier one")
					}
				}
			}
		})
	}
}
