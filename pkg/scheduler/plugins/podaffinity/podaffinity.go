// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package podaffinity

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/cluster_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/predicates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/scores"
)

type skipOrderFn map[common_info.PodID]bool

func (sp skipOrderFn) set(podID common_info.PodID, skip bool) {
	if skip {
		sp[podID] = true
	} else {
		delete(sp, podID)
	}
}

func (sp skipOrderFn) shouldSkip(podID common_info.PodID) bool {
	return sp[podID]
}

type podAffinityPlugin struct {
	skipOrderFn     skipOrderFn
	candidateScorer *candidateScorer
}

func New(_ framework.PluginArguments) framework.Plugin {
	return &podAffinityPlugin{}
}

func (pp *podAffinityPlugin) Name() string {
	return "podaffinity"
}

func (pp *podAffinityPlugin) OnSessionOpen(ssn *framework.Session) {
	k8sPluginScoreres := predicates.NewSessionScorePredicates(ssn)

	ssn.AddNodePreOrderFn(pp.nodePreOrderFn(k8sPluginScoreres))
	ssn.AddNodeOrderFn(pp.nodeOrderFn(k8sPluginScoreres))
	pp.skipOrderFn = make(skipOrderFn)
	pp.candidateScorer = newCandidateScorer(ssn)
}

func (pp *podAffinityPlugin) nodePreOrderFn(k8sPlugins *k8s_internal.SessionScoreFns) api.NodePreOrderFn {
	return func(task *pod_info.PodInfo, nodes []*node_info.NodeInfo) error {
		status, ok := pp.candidateScorer.tryPreScore(task.Pod, nodes)
		if !ok {
			status = k8sPlugins.PrePodAffinity(task.Pod, nil)
		}
		// A skipped PreScore leaves the previous call's state behind, and a later call may not skip.
		pp.skipOrderFn.set(task.UID, status.IsSkip())

		return status.AsError()
	}
}

func (pp *podAffinityPlugin) nodeOrderFn(k8sPlugins *k8s_internal.SessionScoreFns) api.NodeOrderFn {
	return func(task *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
		if pp.skipOrderFn.shouldSkip(task.UID) {
			return 0, nil
		}

		k8sNodeInfo := node.PodAffinityInfo.(*cluster_info.K8sNodePodAffinityInfo).NodeInfo
		score, reasons, err := k8sPlugins.PodAffinity(task.Pod, k8sNodeInfo)
		if err != nil {
			log.InfraLogger.V(6).Do(func() {
				log.InfraLogger.Infof(
					"Pod Affinity plugin failed to score on Task <%s/%s> on Node <%s>: reasons %v, err %v",
					task.Namespace, task.Name, node.Name, reasons, err)
			})
			return 0, err
		}
		return scores.K8sPlugins * float64(score), nil
	}
}

func (pp *podAffinityPlugin) OnSessionClose(_ *framework.Session) {}
