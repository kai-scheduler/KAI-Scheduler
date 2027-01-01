// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package restore

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/topology_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	kaiv1alpha1 "github.com/kai-scheduler/api/kai/v1alpha1"
)

// isRequiredTopologyKept checks that the pods of every subgroup with a required topology level share one domain. The
// topology plugin only offers domains to choose from; it cannot check nodes that were already chosen.
func isRequiredTopologyKept(ssn *framework.Session, job *podgroup_info.PodGroupInfo) bool {
	return isSetInRequiredDomain(ssn, job.RootSubGroupSet)
}

func isSetInRequiredDomain(ssn *framework.Session, set *subgroup_info.SubGroupSet) bool {
	if !arePodsInRequiredDomain(ssn, set.GetTopologyConstraint(), set.GetDescendantPodSets()) {
		return false
	}
	for _, podSet := range set.GetDirectPodSets() {
		podSets := map[string]*subgroup_info.PodSet{podSet.GetName(): podSet}
		if !arePodsInRequiredDomain(ssn, podSet.GetTopologyConstraint(), podSets) {
			return false
		}
	}
	for _, child := range set.GetDirectSubgroupsSets() {
		if !isSetInRequiredDomain(ssn, child) {
			return false
		}
	}
	return true
}

func arePodsInRequiredDomain(
	ssn *framework.Session, constraint *topology_info.TopologyConstraintInfo, podSets map[string]*subgroup_info.PodSet,
) bool {
	if constraint == nil || constraint.Topology == "" || constraint.RequiredLevel == "" {
		return true
	}
	levels := levelsUpTo(ssn.ClusterInfo.Topologies, constraint)
	if levels == nil {
		return false
	}
	var domain []string
	for _, podSet := range podSets {
		for _, task := range podSet.GetPodInfos() {
			if !pod_status.IsActiveAllocatedStatus(task.Status) {
				continue
			}
			node, found := ssn.ClusterInfo.Nodes[task.NodeName]
			if !found {
				continue
			}
			for i, level := range levels {
				value, labeled := node.Node.Labels[level]
				if !labeled {
					return false
				}
				if len(domain) <= i {
					domain = append(domain, value)
				} else if domain[i] != value {
					return false
				}
			}
		}
	}
	return true
}

// levelsUpTo returns the node labels from the top of the topology down to the required level.
func levelsUpTo(topologies []*kaiv1alpha1.Topology, constraint *topology_info.TopologyConstraintInfo) []string {
	for _, topology := range topologies {
		if topology.Name != constraint.Topology {
			continue
		}
		var levels []string
		for _, level := range topology.Spec.Levels {
			levels = append(levels, level.NodeLabel)
			if level.NodeLabel == constraint.RequiredLevel {
				return levels
			}
		}
	}
	return nil
}
