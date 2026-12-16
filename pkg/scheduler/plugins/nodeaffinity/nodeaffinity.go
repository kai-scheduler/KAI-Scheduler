// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Package nodeaffinity scores nodes by the pod's preferredDuringSchedulingIgnoredDuringExecution
// node-affinity terms. Required terms are filtered by the predicates plugin.
package nodeaffinity

import (
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/cluster_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/predicates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/scores"
)

type nodeAffinityPlugin struct{}

func New(_ framework.PluginArguments) framework.Plugin {
	return &nodeAffinityPlugin{}
}

func (np *nodeAffinityPlugin) Name() string {
	return "nodeaffinity"
}

func (np *nodeAffinityPlugin) OnSessionOpen(ssn *framework.Session) {
	k8sPluginScorers := predicates.NewSessionScorePredicates(ssn)

	ssn.AddNodePreOrderFn(nodePreOrderFn(k8sPluginScorers))
	ssn.AddNodeOrderFn(nodeOrderFn(k8sPluginScorers))
}

// Upstream PreScore parses the preferred terms into the session state. It returns Skip for a pod
// without preferred terms, which is not an error here: nodeOrderFn returns 0 for such pods.
func nodePreOrderFn(k8sPlugins *k8s_internal.SessionScoreFns) api.NodePreOrderFn {
	return func(task *pod_info.PodInfo, _ []*node_info.NodeInfo) error {
		status := k8sPlugins.PreNodeAffinity(task.Pod, nil)
		if status.IsSkip() {
			return nil
		}
		return status.AsError()
	}
}

// Upstream Score sums the weights of the matching preferred terms and relies on NormalizeScore to
// scale it across nodes. KAI sums raw scores, so the sum is scaled by the pod's total preferred
// weight into [0, scores.NodeAffinity]. A node matching every term gets the whole tier.
func nodeOrderFn(k8sPlugins *k8s_internal.SessionScoreFns) api.NodeOrderFn {
	return func(task *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
		totalWeight := preferredWeight(task.Pod)
		if totalWeight == 0 {
			return 0, nil
		}
		k8sNodeInfo := node.PodAffinityInfo.(*cluster_info.K8sNodePodAffinityInfo).NodeInfo
		matchedWeight, reasons, err := k8sPlugins.NodeAffinity(task.Pod, k8sNodeInfo)
		if err != nil {
			log.InfraLogger.V(6).Do(func() {
				log.InfraLogger.Infof(
					"Node affinity plugin failed to score Task <%s/%s> on Node <%s>: reasons %v, err %v",
					task.Namespace, task.Name, node.Name, reasons, err)
			})
			return 0, err
		}
		return affinityScore(matchedWeight, totalWeight), nil
	}
}

func affinityScore(matchedWeight, totalWeight int64) float64 {
	if totalWeight <= 0 || matchedWeight <= 0 {
		return 0
	}
	return scores.NodeAffinity * float64(min(matchedWeight, totalWeight)) / float64(totalWeight)
}

func preferredWeight(pod *v1.Pod) int64 {
	if pod.Spec.Affinity == nil || pod.Spec.Affinity.NodeAffinity == nil {
		return 0
	}
	var total int64
	for _, term := range pod.Spec.Affinity.NodeAffinity.PreferredDuringSchedulingIgnoredDuringExecution {
		if term.Weight > 0 {
			total += int64(term.Weight)
		}
	}
	return total
}

func (np *nodeAffinityPlugin) OnSessionClose(_ *framework.Session) {}
