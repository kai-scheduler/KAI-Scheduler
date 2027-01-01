// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package reclaim_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	utilfeature "k8s.io/apiserver/pkg/util/feature"
	featuregatetesting "k8s.io/component-base/featuregate/testing"
	"k8s.io/kubernetes/pkg/features"
	k8sframework "k8s.io/kubernetes/pkg/scheduler/framework"
	"k8s.io/kubernetes/pkg/scheduler/framework/plugins/nodedeclaredfeatures"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/k8s_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
)

func TestReclaimAfterMissingNodeDeclaredFeature(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	featuregatetesting.SetFeatureGateDuringTest(t, utilfeature.DefaultFeatureGate, features.NodeDeclaredFeatures, true)

	pending := func(name string) *jobs_fake.TestJobBasic {
		return &jobs_fake.TestJobBasic{
			Name:                name,
			Namespace:           "test",
			QueueName:           "waiting",
			Priority:            constants.PriorityBuildNumber,
			RequiredGPUsPerTask: 1,
			Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Pending}},
		}
	}
	topo := test_utils.TestTopologyBasic{
		Nodes:  map[string]nodes_fake.TestNodeBasic{"node": {GPUs: 1}},
		Queues: []test_utils.TestQueueBasic{{Name: "waiting", DeservedGPUs: 1}, {Name: "borrower", DeservedGPUs: 0}},
		Jobs: []*jobs_fake.TestJobBasic{
			pending("requires-feature"),
			pending("ordinary"),
			{
				Name:                "victim",
				Namespace:           "test",
				QueueName:           "borrower",
				Priority:            constants.PriorityTrainNumber,
				RequiredGPUsPerTask: 1,
				Tasks:               []*tasks_fake.TestTaskBasic{{State: pod_status.Running, NodeName: "node"}},
			},
		},
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
			NumberOfCacheEvictions:  1,
			NumberOfPipelineActions: 1,
		}},
	}
	ssn := test_utils.BuildSession(topo, gomock.NewController(t))
	ssn.SchedulerParams.UseSchedulingSignatures = true

	first := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("test", "requires-feature")]
	next := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("test", "ordinary")]
	require.Len(t, first.GetPendingTasks(), 1)
	container := &first.GetPendingTasks()[0].Pod.Spec.Containers[0]
	container.RestartPolicy = ptr.To(v1.ContainerRestartPolicyNever)
	container.RestartPolicyRules = []v1.ContainerRestartRule{{
		Action:    v1.ContainerRestartRuleActionRestartAllContainers,
		ExitCodes: &v1.ContainerRestartRuleOnExitCodes{Operator: v1.ContainerRestartRuleOnExitCodesOpIn, Values: []int32{1}},
	}}

	// Exercise the upstream filter independently of KAI's plugin registration.
	plugin, err := nodedeclaredfeatures.New(t.Context(), nil, nil, k8s_utils.GetK8sFeatures())
	require.NoError(t, err)
	filter := plugin.(*nodedeclaredfeatures.NodeDeclaredFeatures)
	ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
		state := k8sframework.NewCycleState()
		_, status := filter.PreFilter(t.Context(), state, task.Pod, nil)
		if status.IsSkip() {
			return nil
		}
		if !status.IsSuccess() {
			return status.AsError()
		}
		info := k8sframework.NewNodeInfo()
		info.SetNode(node.Node)
		return filter.Filter(t.Context(), state, task.Pod, info).AsError()
	})

	// The first job still cannot run after eviction. Its failure must not suppress the second.
	attempts := 0
	ssn.AddOnJobSolutionStartFn(func() { attempts++ })
	reclaim.New().Execute(ssn)
	require.Equal(t, 2, attempts)
	require.Equal(t, 1, first.GetNumPendingTasks())
	require.Len(t, next.PodStatusIndex[pod_status.Pipelined], 1)
}
