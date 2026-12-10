// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package podaffinity

import (
	"fmt"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/sets"
	ksf "k8s.io/kube-scheduler/framework"
	"k8s.io/kubernetes/pkg/scheduler/framework/plugins/interpodaffinity"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/cluster_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal"
	k8splugins "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/plugins"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
)

// candidateScorer runs the k8s pod-affinity PreScore over the candidate nodes only. The k8s
// PreScore scans every node and pod in the snapshot, but when all preferred terms use the
// hostname topology, a node's score depends only on the pods on that node.
type candidateScorer struct {
	preScore        k8s_internal.PreScoreFn
	lister          *candidateNodeLister
	totalNodes      int
	sharedHostnames sets.Set[string]
}

// newCandidateScorer returns nil when some pod in the session has a preferred pod
// (anti-)affinity term with a topology other than the hostname.
func newCandidateScorer(ssn *framework.Session) *candidateScorer {
	internalPlugins := ssn.InternalK8sPlugins()
	if internalPlugins == nil || internalPlugins.FrameworkHandle == nil {
		return nil
	}

	nodes := ssn.GetNodes()
	hostnames := make(sets.Set[string], len(nodes))
	sharedHostnames := sets.New[string]()
	for _, nodeInfo := range nodes {
		for _, podInfo := range nodeInfo.GetPodsWithAffinity() {
			if !preferredTermsUseHostname(podInfo.GetPod()) {
				return nil
			}
		}
		hostname, found := nodeInfo.Node().Labels[v1.LabelHostname]
		if !found {
			continue
		}
		if hostnames.Has(hostname) {
			sharedHostnames.Insert(hostname)
		}
		hostnames.Insert(hostname)
	}
	// Pending tasks may be placed on any node during the session.
	for _, job := range ssn.ClusterInfo.PodGroupInfos {
		for _, task := range job.GetAllPodsMap() {
			if !preferredTermsUseHostname(task.Pod) {
				return nil
			}
		}
	}

	lister := &candidateNodeLister{
		storage: internalPlugins.FrameworkHandle.SnapshotSharedLister().StorageInfos(),
	}
	plugin, err := k8splugins.NewPodAffinity(
		&candidateHandle{Handle: internalPlugins.FrameworkHandle, lister: lister}, internalPlugins.Features)
	if err != nil {
		log.InfraLogger.Errorf("Failed to create candidate nodes pod affinity plugin: %v", err)
		return nil
	}

	return &candidateScorer{
		preScore:        k8s_internal.PreScorePluginConverter(ssn, plugin.(*interpodaffinity.InterPodAffinity)),
		lister:          lister,
		totalNodes:      len(nodes),
		sharedHostnames: sharedHostnames,
	}
}

// tryPreScore reports false when scoring only the candidates could change their scores.
func (cs *candidateScorer) tryPreScore(pod *v1.Pod, nodes []*node_info.NodeInfo) (*ksf.Status, bool) {
	if cs == nil || len(nodes) >= cs.totalNodes || !preferredTermsUseHostname(pod) {
		return nil, false
	}

	cs.lister.reset()
	for _, node := range nodes {
		if cs.sharedHostnames.Has(node.Node.Labels[v1.LabelHostname]) {
			return nil, false
		}
		affinityInfo, ok := node.PodAffinityInfo.(*cluster_info.K8sNodePodAffinityInfo)
		if !ok {
			return nil, false
		}
		cs.lister.add(affinityInfo.NodeInfo)
	}

	status := cs.preScore(pod, cs.lister.nodes)
	cs.lister.reset()
	return status, true
}

func preferredTermsUseHostname(pod *v1.Pod) bool {
	affinity := pod.Spec.Affinity
	if affinity == nil {
		return true
	}
	if affinity.PodAffinity != nil {
		for _, term := range affinity.PodAffinity.PreferredDuringSchedulingIgnoredDuringExecution {
			if term.PodAffinityTerm.TopologyKey != v1.LabelHostname {
				return false
			}
		}
	}
	if affinity.PodAntiAffinity != nil {
		for _, term := range affinity.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution {
			if term.PodAffinityTerm.TopologyKey != v1.LabelHostname {
				return false
			}
		}
	}
	return true
}

type candidateHandle struct {
	ksf.Handle
	lister *candidateNodeLister
}

func (h *candidateHandle) SnapshotSharedLister() ksf.SharedLister {
	return h.lister
}

// candidateNodeLister reuses its slices between calls; it is only read while PreScore runs.
type candidateNodeLister struct {
	nodes        []ksf.NodeInfo
	withAffinity []ksf.NodeInfo
	storage      ksf.StorageInfoLister
}

func (l *candidateNodeLister) reset() {
	clear(l.nodes)
	clear(l.withAffinity)
	l.nodes = l.nodes[:0]
	l.withAffinity = l.withAffinity[:0]
}

func (l *candidateNodeLister) add(nodeInfo ksf.NodeInfo) {
	l.nodes = append(l.nodes, nodeInfo)
	if len(nodeInfo.GetPodsWithAffinity()) > 0 {
		l.withAffinity = append(l.withAffinity, nodeInfo)
	}
}

func (l *candidateNodeLister) NodeInfos() ksf.NodeInfoLister {
	return l
}

func (l *candidateNodeLister) StorageInfos() ksf.StorageInfoLister {
	return l.storage
}

func (l *candidateNodeLister) List() ([]ksf.NodeInfo, error) {
	return l.nodes, nil
}

func (l *candidateNodeLister) HavePodsWithAffinityList() ([]ksf.NodeInfo, error) {
	return l.withAffinity, nil
}

func (l *candidateNodeLister) HavePodsWithRequiredAntiAffinityList() ([]ksf.NodeInfo, error) {
	var result []ksf.NodeInfo
	for _, nodeInfo := range l.nodes {
		if len(nodeInfo.GetPodsWithRequiredAntiAffinity()) > 0 {
			result = append(result, nodeInfo)
		}
	}
	return result, nil
}

func (l *candidateNodeLister) Get(nodeName string) (ksf.NodeInfo, error) {
	for _, nodeInfo := range l.nodes {
		if nodeInfo.Node().Name == nodeName {
			return nodeInfo, nil
		}
	}
	return nil, fmt.Errorf("node %q is not a candidate", nodeName)
}
