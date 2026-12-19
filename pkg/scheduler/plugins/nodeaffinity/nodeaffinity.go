// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Package nodeaffinity scores nodes by a pod's preferred node affinity.
// Required node affinity stays a predicate filter.
package nodeaffinity

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/allocprobe"

	"math"

	v1 "k8s.io/api/core/v1"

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

func (sp skipOrderFn) add(podID common_info.PodID) {
	sp[podID] = true
}

func (sp skipOrderFn) shouldSkip(podID common_info.PodID) bool {
	return sp[podID]
}

type nodeAffinityPlugin struct {
	skipOrderFn skipOrderFn
}

func New(_ framework.PluginArguments) framework.Plugin {
	return &nodeAffinityPlugin{}
}

func (pp *nodeAffinityPlugin) Name() string {
	return "nodeaffinity"
}

func (pp *nodeAffinityPlugin) OnSessionOpen(ssn *framework.Session) {
	k8sPluginScorers := predicates.NewSessionScorePredicates(ssn)

	ssn.AddNodePreOrderFn(pp.nodePreOrderFn(k8sPluginScorers))
	ssn.AddNodeOrderFn(pp.nodeOrderFn(k8sPluginScorers))
	pp.skipOrderFn = make(skipOrderFn)
}

func (pp *nodeAffinityPlugin) nodePreOrderFn(k8sPlugins *k8s_internal.SessionScoreFns) api.NodePreOrderFn {
	return func(task *pod_info.PodInfo, _ []*node_info.NodeInfo) error {
		// PreScore only parses the pod's preferred terms, so the node list is unused.
		status := k8sPlugins.PreNodeAffinity(task.Pod, nil)
		if status.IsSkip() {
			pp.skipOrderFn.add(task.UID)
		}

		return status.AsError()
	}
}

func (pp *nodeAffinityPlugin) nodeOrderFn(k8sPlugins *k8s_internal.SessionScoreFns) api.NodeOrderFn {
	return func(task *pod_info.PodInfo, node *node_info.NodeInfo) (float64, error) {
		if pp.skipOrderFn.shouldSkip(task.UID) {
			return 0, nil
		}

		k8sNodeInfo := node.PodAffinityInfo.(*cluster_info.K8sNodePodAffinityInfo).NodeInfo
		allocprobe.Scores.Add(1)
		raw, reasons, err := k8sPlugins.NodeAffinity(task.Pod, k8sNodeInfo)
		if err != nil {
			log.InfraLogger.V(6).Do(func() {
				log.InfraLogger.Infof(
					"Node affinity plugin failed to score Task <%s/%s> on Node <%s>: reasons %v, err %v",
					task.Namespace, task.Name, node.Name, reasons, err)
			})
			return 0, err
		}
		return scalePreferredScore(raw, preferredWeightTotal(task.Pod)), nil
	}
}

// preferredWeightTotal is the raw score of a node that matches every term upstream will score.
// NewPreferredSchedulingTerms skips a term whose weight is 0 or whose preference is empty.
func preferredWeightTotal(pod *v1.Pod) int64 {
	if pod.Spec.Affinity == nil || pod.Spec.Affinity.NodeAffinity == nil {
		return 0
	}
	var total int64
	for _, term := range pod.Spec.Affinity.NodeAffinity.PreferredDuringSchedulingIgnoredDuringExecution {
		if term.Weight == 0 || (len(term.Preference.MatchExpressions) == 0 && len(term.Preference.MatchFields) == 0) {
			continue
		}
		total += int64(term.Weight)
	}
	return total
}

// scalePreferredScore maps a match onto an integer tier in 0..MaxHighDensity, then multiplies by K8sPlugins.
// Ceil keeps any match on at least tier 1, so a weak preference stays above Topology.
// The top tier is MaxHighDensity because 10 * K8sPlugins equals NominatedNode.
func scalePreferredScore(raw, total int64) float64 {
	if total <= 0 || raw <= 0 {
		return 0
	}
	tiers := math.Ceil(float64(scores.MaxHighDensity) * float64(raw) / float64(total))
	if tiers > float64(scores.MaxHighDensity) {
		tiers = float64(scores.MaxHighDensity)
	}
	return tiers * scores.K8sPlugins
}

func (pp *nodeAffinityPlugin) OnSessionClose(_ *framework.Session) {}
