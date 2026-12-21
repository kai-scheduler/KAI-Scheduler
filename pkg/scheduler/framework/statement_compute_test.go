// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	commonconstants "github.com/kai-scheduler/api/constants"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

func computeLedgerOf(ssn *Session) (used, releasing, allocated map[string]int64) {
	node := ssn.ClusterInfo.Nodes["node0"]
	return node.UsedSharedGPUsCompute, node.ReleasingSharedGPUsCompute, node.AllocatedSharedGPUsCompute
}

// Evict, pipeline onto the releasing compute and roll back, in chunks and in shares.
func TestStatementComputeLedgerEvictPipelineRollback(t *testing.T) {
	tests := []struct {
		name                   string
		labels                 map[string]string
		mode                   schedulingv1alpha2.GPUComputeSharingMode
		victimRequest          string
		otherRequest           string
		pendingRequest         string
		afterEvict, afterPipe  [3]map[string]int64
		originalLedgerExpected [3]map[string]int64
	}{
		{
			name:           "chunks",
			labels:         map[string]string{commonconstants.NvidiaGpuComputeChunks: "8"},
			mode:           schedulingv1alpha2.GPUComputeSharingModeSMSharing,
			victimRequest:  "6",
			otherRequest:   "2",
			pendingRequest: "4",
			originalLedgerExpected: [3]map[string]int64{
				{"0": 8}, {}, {"0": 8},
			},
			afterEvict: [3]map[string]int64{{"0": 8}, {"0": 6}, {"0": 8}},
			afterPipe:  [3]map[string]int64{{"0": 12}, {"0": 2}, {"0": 8}},
		},
		{
			name:           "shares",
			mode:           schedulingv1alpha2.GPUComputeSharingModeTimeSlicing,
			victimRequest:  "0.6",
			otherRequest:   "0.29",
			pendingRequest: "0.4",
			originalLedgerExpected: [3]map[string]int64{
				{"0": 89}, {}, {"0": 89},
			},
			afterEvict: [3]map[string]int64{{"0": 89}, {"0": 60}, {"0": 89}},
			afterPipe:  [3]map[string]int64{{"0": 129}, {"0": 20}, {"0": 89}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			job := func(name string, state pod_status.PodStatus, nodeName, request string) *jobs_fake.TestJobBasic {
				task := &tasks_fake.TestTaskBasic{
					State: state, NodeName: nodeName, Annotations: tasks_fake.ComputeAnnotations(tt.mode, request, ""),
				}
				if nodeName != "" {
					task.GPUGroups = []string{"0"}
				}
				return &jobs_fake.TestJobBasic{
					Name: name, RequiredGpuMemory: 10, QueueName: "queue0",
					Priority: constants.PriorityTrainNumber, Tasks: []*tasks_fake.TestTaskBasic{task},
				}
			}
			jobs := []*jobs_fake.TestJobBasic{
				job("victim", pod_status.Running, "node0", tt.victimRequest),
				job("other", pod_status.Running, "node0", tt.otherRequest),
				job("pending", pod_status.Pending, "", tt.pendingRequest),
			}
			vectorMap := resource_info.NewResourceVectorMap()
			jobsInfoMap, tasksToNodeMap, _ := jobs_fake.BuildJobsAndTasksMaps(jobs, vectorMap)
			nodesInfoMap := nodes_fake.BuildNodesInfoMap(
				map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 1, Labels: tt.labels}}, tasksToNodeMap, nil, vectorMap)
			ssn := &Session{ClusterInfo: &api.ClusterInfo{PodGroupInfos: jobsInfoMap, Nodes: nodesInfoMap}}
			stmt := &Statement{ssn: ssn, sessionID: "1234"}

			assertLedger := func(step string, expected [3]map[string]int64) {
				used, releasing, allocated := computeLedgerOf(ssn)
				assert.Equal(t, expected[0], used, step+": used")
				assert.Equal(t, expected[1], releasing, step+": releasing")
				assert.Equal(t, expected[2], allocated, step+": allocated")
			}
			assertLedger("original", [3]map[string]int64{
				tt.originalLedgerExpected[0], {}, tt.originalLedgerExpected[2],
			})
			original := extractNodeAssertedInfo(ssn.ClusterInfo.Nodes["node0"])

			cp := stmt.Checkpoint()
			victim := jobsInfoMap["victim"].GetAllPodsMap()["victim-0"]
			require.NoError(t, stmt.Evict(victim, "evict", eviction_info.EvictionMetadata{Action: "action", EvictionGangSize: 1}))
			assertLedger("evicted", tt.afterEvict)

			pending := jobsInfoMap["pending"].GetAllPodsMap()["pending-0"]
			pending.SetFractionalGpuGroups([]schedulingv1alpha2.FractionalGpuGroup{{ID: "0", ComputeSharingMode: tt.mode}})
			require.NoError(t, stmt.Pipeline(pending, "node0", false))
			assertLedger("pipelined", tt.afterPipe)

			require.NoError(t, stmt.Rollback(cp))
			original.assertEqual(t, extractNodeAssertedInfo(ssn.ClusterInfo.Nodes["node0"]))
			assertLedger("rolled back", [3]map[string]int64{
				tt.originalLedgerExpected[0], {}, tt.originalLedgerExpected[2],
			})
		})
	}
}
